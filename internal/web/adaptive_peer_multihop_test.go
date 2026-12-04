package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptivePeerConfBareMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop;
}
`

const adaptivePeerConfDirect = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  direct;
}
`

const adaptivePeerConfHexMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop 0x2;
}
`

func TestAdaptivePeerMultihopSaveOfTheInheritedValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="2" autocomplete="off">`,
		"Comes from template verizon",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"2"},
	})
	assertNothingSaved(t, env, rec, "an unchanged inherited multihop")
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
}

func TestAdaptivePeerMultihopOverrideKeepsTheStagedPassword(t *testing.T) {
	env := localPeerEnv(t)
	staged := "staged-secret"
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: &staged,
	}}})

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"3"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	assertDraftRevision(t, draft, 2)
	change := onlyPeerChange(t, draft)
	if change.Multihop == nil || *change.Multihop != 3 {
		t.Errorf("multihop = %v, want the saved 3", change.Multihop)
	}
	assertStagedPassword(t, change, staged)
	if change.Neighbor != nil {
		t.Errorf("neighbor = %q, want the unchanged address left out", *change.Neighbor)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", "multihop 2;", "multihop 3;")
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: peer AS702_SR3_V4 multihop 3" {
		t.Errorf("audit message = %q, want the peer, revision and the staged number", event.Message)
	}
}

func TestAdaptivePeerMultihopShowsThePendingDraftValue(t *testing.T) {
	env := localPeerEnv(t)
	staged := int64(5)
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Multihop: &staged,
	}}})

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="5" autocomplete="off">`,
		"Staged in the pending draft",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"5"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	assertDraftRevision(t, draft, 1)
	if got := onlyPeerChange(t, draft).Multihop; got == nil || *got != 5 {
		t.Errorf("multihop = %v, want the staged 5", got)
	}
}

func TestAdaptivePeerMultihopSaveOfTheHexValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfHexMultihop)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `id="multihop" name="multihop" class="mono" value="0x2" autocomplete="off">`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"2"},
	})
	assertNothingSaved(t, env, rec, "an unchanged hex multihop")
	assertPeerFileUnchanged(t, env, adaptivePeerConfHexMultihop)
}

func TestAdaptivePeerMultihopStaysReadOnlyWhenUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		config string
		hint   string
	}{
		{name: "bare multihop", config: adaptivePeerConfBareMultihop, hint: "The multihop statement is one birdy cannot rewrite"},
		{name: "direct", config: adaptivePeerConfDirect, hint: "The session is direct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			adoptValidAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
			for _, want := range []string{
				tc.hint,
				`id="multihop" name="multihop" class="mono" value="" autocomplete="off" disabled>`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("the form should contain %q", want)
				}
			}

			rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
				"neighbor": {"10.77.3.3"},
				"multihop": {"4"},
			})
			assertSeeOther(t, rec, "save")
			assertNoPeerDraft(t, env, "an unsupported multihop")
			assertPeerFileUnchanged(t, env, tc.config)
		})
	}
}

func assertNothingSaved(t *testing.T, env *testEnv, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	assertSeeOther(t, rec, "save")
	if flash := flashOf(rec); !strings.Contains(flash, "changed nothing") {
		t.Errorf("flash = %q, want the nothing-saved message", flash)
	}
	assertNoPeerDraft(t, env, what)
}
