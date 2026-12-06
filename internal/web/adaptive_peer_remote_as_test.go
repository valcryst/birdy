package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestAdaptivePeerRemoteASSaveStagesOnlyAChangedNumber(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `id="remoteAS" name="remoteAS" class="mono" value="702" autocomplete="off">`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "remoteAS": {"0702"}})
	assertNothingSaved(t, env, rec, "the unchanged remote AS")

	rec = postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "remoteAS": {"7020"}})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if change.RemoteAS == nil || *change.RemoteAS != 7020 || change.Neighbor != nil {
		t.Errorf("change = %+v, want only remote AS 7020", change)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", "neighbor 10.77.3.3 as 7020;")
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4 remote as 7020" {
		t.Errorf("audit message = %q, want the peer, revision and the staged AS", event.Message)
	}
}

func TestAdaptivePeerRemoteASRefusesWhatItCannotRewrite(t *testing.T) {
	rec := func(env *testEnv, remoteAS string) string {
		return postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "remoteAS": {remoteAS}}).Body.String()
	}
	for _, typed := range []string{"0", "4294967296", "AS702"} {
		env := localPeerEnv(t)
		if body := rec(env, typed); !strings.Contains(body, remoteASRangeProblem) {
			t.Errorf("remote AS %q: the form should show %q", typed, remoteASRangeProblem)
		}
		assertNoPeerDraft(t, env, "the remote AS "+typed)
	}
}

func TestAdaptivePeerRemoteASReplacesOnlyThePeerReference(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), "define OWNAS = 702;\n"+strings.Replace(adaptivePeerConf, "as 702;", "as OWNAS;", 1))
	const path = "/peers/AS702_SR3_V4/edit"
	page := env.do(t, "GET", path, nil).Body.String()
	if !strings.Contains(page, `value="OWNAS" autocomplete="off">`) {
		t.Fatal("the symbolic AS should be visible and editable")
	}
	form := url.Values{"neighbor": {"10.77.3.3"}, "remoteAS": {"OWNAS"}}
	assertNothingSaved(t, env, postAdaptiveForm(t, env, path, form), "the unchanged symbolic AS")
	form.Set("remoteAS", "64496")
	assertSeeOther(t, postAdaptiveForm(t, env, path, form), "save")
	assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf",
		"define OWNAS = 702;", "neighbor 10.77.3.3 as 64496;")
}

func TestAdaptivePeerCreateTakesExactlyThe32BitASRange(t *testing.T) {
	const problem = "Enter a remote AS number between 1 and 4294967295."
	for _, tt := range []struct {
		remoteAS string
		staged   bool
	}{
		{"1", true}, {"4294967295", true}, {"0", false}, {"4294967296", false}, {"AS64500", false},
	} {
		t.Run(tt.remoteAS, func(t *testing.T) {
			env := localPeerEnv(t)
			rec := postNewPeerFilters(t, env, url.Values{"remoteAS": {tt.remoteAS}})
			if tt.staged {
				assertSeeOther(t, rec, "create")
				return
			}
			if !strings.Contains(rec.Body.String(), problem) {
				t.Errorf("the form should show %q", problem)
			}
			assertNoPeerDraft(t, env, "the remote AS "+tt.remoteAS)
		})
	}
}
