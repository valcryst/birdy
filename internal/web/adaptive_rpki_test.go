package web

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptiveRPKIConf is the RTR setup the lab routers run: one unnamed protocol rpki that
// fills the two ROA tables.
const adaptiveRPKIConf = `router id 10.99.0.1;
roa4 table r4;
roa6 table r6;

protocol rpki {
  roa4 { table r4; };
  roa6 { table r6; };
  remote 192.0.2.10 port 3323;
  retry keep 90;
  refresh keep 900;
  expire keep 172800;
}

include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func rpkiEnv(t *testing.T, conf string) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, conf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

func TestAdaptiveRPKIEditStagesTheEndpointAndTimersInPlace(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	row := tableRowNaming(t, page, "unnamed")
	for _, want := range []string{"192.0.2.10:3323", "90s", "900s", "172800s", "roa4, roa6"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row should contain %q: %s", want, row)
		}
	}

	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.9"}, "remoteAS": {"702"},
	}), "peer edit")
	// The port and expire fields post what the block already states: an unchanged field
	// stages nothing, so only host, retry and refresh belong in the draft.
	assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"host": {"192.0.2.11"}, "port": {"3323"}, "retry": {"120"}, "refresh": {"1800"}, "expire": {"172800"},
	}), "RTR server edit")

	draft := storedDraft(t, env)
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("the pending peer edit was lost: %+v", draft.Changes)
	}
	host, retry, refresh := "192.0.2.11", int64(120), int64(1800)
	assertStagedRPKIServer(t, draft, configmap.RPKIServerDraft{
		Kind: configmap.ChangeUpdate, Host: &host, Retry: &retry, Refresh: &refresh,
	})
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveRPKIConf {
		t.Errorf("a save wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bird.conf",
		"remote 192.0.2.11 port 3323;", "retry keep 120;", "refresh keep 1800;", "expire keep 172800;", "roa4 { table r4; };")
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 2: rpki server unnamed remote 192.0.2.11 retry 120 refresh 1800" {
		t.Errorf("event = %q", event.Message)
	}

	assertRPKIFormShowsTheStagedChange(t, env, "unnamed")
}

// assertStagedRPKIServer compares the one staged block with the change the form should have
// built; an unset field in want means the save staged nothing for it.
func assertStagedRPKIServer(t *testing.T, draft configdraft.Draft, want configmap.RPKIServerDraft) {
	t.Helper()
	if len(draft.Changes.RPKIServers) != 1 || !reflect.DeepEqual(draft.Changes.RPKIServers[0], want) {
		t.Fatalf("staged servers = %+v, want %+v", draft.Changes.RPKIServers, want)
	}
}

// assertRPKIFormShowsTheStagedChange reads one block's page after a save: the staged number
// shows in its field, and the ROA channels stay without an input of their own.
func assertRPKIFormShowsTheStagedChange(t *testing.T, env *testEnv, segment string) {
	t.Helper()
	form := env.do(t, "GET", "/rpki/"+segment+"/edit", nil).Body.String()
	if !strings.Contains(form, `name="refresh" class="mono" value="1800"`) {
		t.Error("the form does not show the staged refresh")
	}
	if !strings.Contains(form, "ROA channels (read-only)") || strings.Contains(form, `name="roa4"`) {
		t.Error("the form must show the ROA channels without offering an input for them")
	}
}

// A second save of the same block keeps what the first one staged: the form saves one
// field, and the draft still carries the others.
func TestAdaptiveRPKIPartialSaveKeepsTheStagedFields(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"host": {"192.0.2.11"}, "port": {"3323"}, "retry": {"120"}, "refresh": {"1800"}, "expire": {"172800"},
	}), "first RTR server edit")
	assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"host": {"192.0.2.11"}, "port": {"3324"}, "retry": {"120"}, "refresh": {"1800"}, "expire": {"172800"},
	}), "second RTR server edit")

	host, port, retry, refresh := "192.0.2.11", int64(3324), int64(120), int64(1800)
	assertStagedRPKIServer(t, storedDraft(t, env), configmap.RPKIServerDraft{
		Kind: configmap.ChangeUpdate, Host: &host, Port: &port, Retry: &retry, Refresh: &refresh,
	})
}

// birdy cannot see which ROA table a filter checks, so adaptive mode stages no removal
// for any configured block, not even one of two feeds.
func TestAdaptiveRPKIRemovalIsNeverStaged(t *testing.T) {
	const twoServers = `router id 10.99.0.1;
roa4 table r4;
protocol rpki RTR_A {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
}
protocol rpki RTR_B {
  roa4 { table r4; };
  remote 192.0.2.20 port 3323;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	env := rpkiEnv(t, twoServers)
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	for _, segment := range []string{"RTR_A", "RTR_B"} {
		if strings.Contains(page, "/rpki/"+segment+"/delete") {
			t.Errorf("the list offers a removal for %s: %s", segment, page)
		}
	}
	rec := env.do(t, "POST", "/rpki/RTR_A/delete", url.Values{
		"draftView": {shownDraftView(t, env, "/rpki/RTR_A/edit")},
	})
	if flash := flashOf(rec); !strings.Contains(flash, "does not stage the removal") {
		t.Fatalf("flash = %q, want the removal refusal", flash)
	}
	if draft, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Fatalf("the refused removal left a draft (ok=%v, err=%v, %+v)", ok, err, draft.Changes)
	}
}

// BIRD runs 3600 seconds of refresh when the block states none, so an expire save has to
// clear that default instead of skipping the check on the half the file omits.
func TestAdaptiveRPKIExpireIsCheckedAgainstBirdiesRefreshDefault(t *testing.T) {
	const conf = `router id 10.99.0.1;
roa4 table r4;
protocol rpki RTR_A {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
  expire keep 172800;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	env := rpkiEnv(t, conf)
	form := env.do(t, "GET", "/rpki/RTR_A/edit", nil).Body.String()
	if !strings.Contains(form, "The block states no refresh; BIRD uses its default") {
		t.Error("the form does not explain that the refresh field stays read-only")
	}
	rec := postAdaptiveForm(t, env, "/rpki/RTR_A/edit", url.Values{
		"host": {"192.0.2.10"}, "port": {"3323"}, "expire": {"1800"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), adaptiveExpireOutlastsRefresh) {
		t.Fatalf("code=%d, want the pair refusal for an expire below the refresh default", rec.Code)
	}
	assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/RTR_A/edit", url.Values{
		"host": {"192.0.2.10"}, "port": {"3323"}, "expire": {"5400"},
	}), "expire above the refresh default")
	expire := int64(5400)
	assertStagedRPKIServer(t, storedDraft(t, env), configmap.RPKIServerDraft{
		Name: "RTR_A", Kind: configmap.ChangeUpdate, Expire: &expire,
	})
}

// The check reads the pair the draft would leave in the block, not the one the file
// states: a refresh staged earlier counts against a later expire.
func TestAdaptiveRPKIExpireIsCheckedAgainstTheStagedRefresh(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"host": {"192.0.2.10"}, "port": {"3323"}, "retry": {"90"}, "refresh": {"6000"}, "expire": {"172800"},
	}), "refresh staged")
	rec := postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"host": {"192.0.2.10"}, "port": {"3323"}, "retry": {"90"}, "refresh": {"6000"}, "expire": {"3000"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), adaptiveExpireOutlastsRefresh) {
		t.Fatalf("code=%d, want the pair refusal against the staged refresh", rec.Code)
	}
	refresh := int64(6000)
	assertStagedRPKIServer(t, storedDraft(t, env), configmap.RPKIServerDraft{
		Kind: configmap.ChangeUpdate, Refresh: &refresh,
	})
}

// An interval birdy cannot read keeps only the timer fields read-only: the endpoint edit
// beside it still stages, because it needs no pair proof.
func TestAdaptiveRPKIUnreadableIntervalKeepsOnlyTheTimerFieldsReadOnly(t *testing.T) {
	const symbolConf = `define REFRESH_SECONDS = 900;
router id 10.99.0.1;
roa4 table r4;
protocol rpki RTR_A {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
  refresh REFRESH_SECONDS;
  expire keep 172800;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	const templateConf = `router id 10.99.0.1;
roa4 table r4;
template rpki upstream {
  refresh 900;
}
protocol rpki RTR_A from upstream {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
  expire keep 172800;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	for _, tc := range []struct{ name, conf string }{
		{name: "symbol", conf: symbolConf},
		{name: "declares from a template", conf: templateConf},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := rpkiEnv(t, tc.conf)
			form := env.do(t, "GET", "/rpki/RTR_A/edit", nil).Body.String()
			assertRPKIInputsReadOnly(t, form, map[string]bool{"host": false, "port": false, "refresh": true, "expire": true})
			if !strings.Contains(form, "is not readable") {
				t.Error("the form does not say why a timer field stays read-only")
			}
			assertSeeOther(t, postAdaptiveForm(t, env, "/rpki/RTR_A/edit", url.Values{
				"host": {"192.0.2.11"}, "port": {"3323"}, "refresh": {"900"}, "expire": {"6000"},
			}), "endpoint edit beside an unreadable interval")
			host := "192.0.2.11"
			assertStagedRPKIServer(t, storedDraft(t, env), configmap.RPKIServerDraft{
				Name: "RTR_A", Kind: configmap.ChangeUpdate, Host: &host,
			})
		})
	}
}

// assertRPKIInputsReadOnly checks the disabled state of the named inputs: a posted field is
// not the same as an offered one, so the page itself has to say read-only.
func assertRPKIInputsReadOnly(t *testing.T, form string, want map[string]bool) {
	t.Helper()
	for name, readOnly := range want {
		input := rpkiInputLine(t, form, name)
		if disabled := strings.Contains(input, "disabled"); disabled != readOnly {
			t.Errorf("input %s disabled = %v, want %v: %s", name, disabled, readOnly, input)
		}
	}
}

func rpkiInputLine(t *testing.T, form, name string) string {
	t.Helper()
	for _, line := range strings.Split(form, "\n") {
		if strings.Contains(line, `name="`+name+`"`) {
			return line
		}
	}
	t.Fatalf("the form has no input named %s", name)
	return ""
}

// The RTR seed writes birdy's model database. Adaptive mode reads the config files
// instead, so a seeded row would describe a session BIRD never gets.
func TestAdaptiveRPKISeedWritesNoModelRow(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	env.fc.protocols = append(env.fc.protocols, birdc.ProtocolSummary{
		Name: "rtr_live", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-04", Info: "Established",
	})
	env.fc.details["rtr_live"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{Status: "Established", Version: 2, VersionReported: true, SessionID: 1, Serial: 1,
			CacheServer: "192.0.2.30", CachePort: 3323, Transport: "Unprotected over TCP"},
	}
	env.srv.poller.Run(cancelledCtx())

	page := env.do(t, "GET", "/rpki/seed", nil)
	if page.Code != http.StatusSeeOther || !strings.Contains(flashOf(page), "never read that database") {
		t.Fatalf("seed page: code=%d flash=%q, want the adaptive refusal", page.Code, flashOf(page))
	}
	rec := env.do(t, "POST", "/rpki/seed", url.Values{"include": {"rtr_live"}})
	if flash := flashOf(rec); !strings.Contains(flash, "never read that database") {
		t.Fatalf("seed save: flash=%q, want the adaptive refusal", flash)
	}
	if srv, err := env.store.GetRPKIServerByName("rtr_live"); err == nil {
		t.Errorf("an adaptive seed wrote the model row %+v", srv)
	}
}

func TestAdaptiveRPKICreateWritesNoModelRowAndSaysWhy(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	rec := env.do(t, "POST", "/rpki/new", url.Values{
		"name": {"RTR_NEW"}, "host": {"192.0.2.30"}, "port": {"3323"},
		"retry": {"90"}, "refresh": {"900"}, "expire": {"172800"}, "enabled": {"on"},
	})
	if flash := flashOf(rec); !strings.Contains(flash, "does not add a protocol rpki block") {
		t.Fatalf("flash = %q, want the create refusal", flash)
	}
	if srv, err := env.store.GetRPKIServerByName("RTR_NEW"); err == nil {
		t.Errorf("an adaptive create wrote the model row %+v", srv)
	}
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	if strings.Contains(page, "Add RTR server") {
		t.Error("the adaptive list must not offer a create the updater refuses")
	}
}
