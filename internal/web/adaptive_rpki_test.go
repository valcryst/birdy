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
	if !strings.Contains(row, `>-</a>`) {
		t.Errorf("an unnamed block without a live reading should show a neutral dash: %s", row)
	}
	for _, gone := range []string{"Declared at", "the files and BIRD see nothing"} {
		if strings.Contains(page, gone) {
			t.Errorf("the list still carries %q", gone)
		}
	}

	form := env.do(t, "GET", "/rpki/unnamed/edit", nil).Body.String()
	for _, gone := range []string{"Declared at", "Saving stages", "A save rewrites the values"} {
		if strings.Contains(form, gone) {
			t.Errorf("the form still carries %q", gone)
		}
	}
	for _, want := range []string{`id="name" name="name"`} {
		if !strings.Contains(form, want) {
			t.Errorf("the form should contain %q", want)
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
const rpkiPolicyConf = `router id 10.99.0.1;
roa4 table r4;
protocol rpki {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
}

function is_v4_rpki_invalid() -> bool {
  case roa_check(r4, net, bgp_path.last_nonaggregated) {
    ROA_INVALID: return true;
    else: return false;
  }
}

filter rpki_import {
  if is_v4_rpki_invalid() then reject;
  accept;
}

include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

const rpkiPolicyPeers = `filter plain_import { accept; }

template bgp verizon {
  local as 197269;
  ipv4 {
    import filter rpki_import;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
}

protocol bgp AS8881_SR3_V4 {
  neighbor 10.77.1.2 as 8881;
  ipv4 {
    import filter plain_import;
    export none;
  };
}
`

func rpkiPolicyEnv(t *testing.T, conf, peers string) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, conf)
	writeAdaptiveFile(t, peerFile(env), peers)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// BIRD's generated name is shown only when the live protocol table proves it; the
// form then adds an explicit name without changing any other byte of the block.
func TestAdaptiveRPKIShowsBirdiesNameAndNamesTheBlock(t *testing.T) {
	env := rpkiEnv(t, adaptiveRPKIConf)
	env.fc.protocols = append(env.fc.protocols, birdc.ProtocolSummary{
		Name: "rpki1", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-05", Info: "Established",
	})
	env.srv.poller.Run(cancelledCtx())

	page := env.do(t, "GET", "/rpki", nil).Body.String()
	row := tableRowNaming(t, page, "/rpki/unnamed/edit")
	if !strings.Contains(row, ">rpki1</a>") {
		t.Errorf("the row should show the observed name: %s", row)
	}

	form := env.do(t, "GET", "/rpki/unnamed/edit", nil).Body.String()
	if !strings.Contains(form, `placeholder="rpki1"`) {
		t.Error("the name field should show the observed name as its placeholder")
	}

	rec := postAdaptiveForm(t, env, "/rpki/unnamed/edit", url.Values{
		"name": {"RTR_LAB"}, "host": {"192.0.2.10"}, "port": {"3323"},
		"retry": {"90"}, "refresh": {"900"}, "expire": {"172800"},
	})
	assertSeeOther(t, rec, "RTR_LAB")
	name := "RTR_LAB"
	assertStagedRPKIServer(t, storedDraft(t, env), configmap.RPKIServerDraft{
		Kind: configmap.ChangeUpdate, NewName: &name,
	})
	assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bird.conf",
		"protocol rpki RTR_LAB {", "remote 192.0.2.10 port 3323;")
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 1: rpki server unnamed named RTR_LAB" {
		t.Errorf("event = %q", event.Message)
	}
	stagedForm := env.do(t, "GET", "/rpki/unnamed/edit", nil).Body.String()
	for _, want := range []string{`value="RTR_LAB"`, "Staged in the pending draft"} {
		if !strings.Contains(stagedForm, want) {
			t.Errorf("the form does not show the staged name: %q", want)
		}
	}
}

// The card reads the code, not a name: the filter reaches roa_check through a
// function it actually calls, and its peers come from the effective channels.
func TestAdaptiveRPKIPolicyCardFollowsCallsAndPeers(t *testing.T) {
	env := rpkiPolicyEnv(t, rpkiPolicyConf, rpkiPolicyPeers)
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	if strings.Contains(page, "Declared at") {
		t.Error("the page still shows a Declared at column")
	}

	importRow := tableRowNaming(t, page, "/policies/rpki_import/edit")
	for _, want := range []string{"roa_check r4", `via <span class="mono">is_v4_rpki_invalid</span>`, "AS702_SR3_V4", "Assign on a peer"} {
		if !strings.Contains(importRow, want) {
			t.Errorf("the import filter row should contain %q: %s", want, importRow)
		}
	}
	functionRow := tableRowNaming(t, page, "is_v4_rpki_invalid")
	for _, want := range []string{"roa_check r4", `called by <span class="mono">rpki_import</span>`, "AS702_SR3_V4", "Create filter"} {
		if !strings.Contains(functionRow, want) {
			t.Errorf("the function row should contain %q: %s", want, functionRow)
		}
	}
	if strings.Contains(functionRow, `href="/policies/is_v4_rpki_invalid/edit"`) {
		t.Error("a function must not link to the filter editor")
	}
	plainRow := tableRowNaming(t, page, "plain_import")
	for _, want := range []string{"no roa_check", "AS8881_SR3_V4"} {
		if !strings.Contains(plainRow, want) {
			t.Errorf("the non-validating import filter row should contain %q: %s", want, plainRow)
		}
	}
}

// A pending peer edit is what an apply would write, so the card counts it, not
// only the import statement the files still carry.
func TestAdaptiveRPKIPolicyCardShowsAPendingAssignment(t *testing.T) {
	env := rpkiPolicyEnv(t, rpkiPolicyConf, rpkiPolicyPeers)
	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS8881_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.1.2"}, "remoteAS": {"8881"}, "ipv4_import": {"filter rpki_import"},
	}), "peer filter edit")

	page := env.do(t, "GET", "/rpki", nil).Body.String()
	importRow := tableRowNaming(t, page, "rpki_import")
	for _, want := range []string{"AS702_SR3_V4", "AS8881_SR3_V4", "pending"} {
		if !strings.Contains(importRow, want) {
			t.Errorf("the staged assignment should show %q: %s", want, importRow)
		}
	}
	if strings.Contains(page, "plain_import") {
		t.Error("a filter no peer imports and without a roa_check should leave the card")
	}
}

// Two unnamed blocks leave no draft target. The page says so instead of inventing
// names or an index the updater cannot address.
func TestAdaptiveRPKIMultipleUnnamedBlocksStayUnaddressable(t *testing.T) {
	const twoUnnamed = `router id 10.99.0.1;
roa4 table r4;
protocol rpki {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
}
protocol rpki {
  roa4 { table r4; };
  remote 192.0.2.20 port 3323;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	env := rpkiEnv(t, twoUnnamed)
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	if !strings.Contains(page, "more than one protocol rpki") {
		t.Error("the list should name the multi-block blocker")
	}
	form := env.do(t, "GET", "/rpki/unnamed/edit", nil).Body.String()
	if !strings.Contains(form, "more than one protocol rpki") {
		t.Error("the unaddressable form should name the blocker")
	}
	if strings.Contains(form, `name="name"`) {
		t.Error("the unaddressable form must not pretend it can name one block")
	}
}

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
