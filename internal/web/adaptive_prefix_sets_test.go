package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptivePrefixSetConf = `router id 10.99.0.1;
define ANNOUNCE_V4 = [ 192.0.2.0/24, 198.51.100.0/24+ ];
define OLD_V4 = [ 203.0.113.0/24 ];
filter announce { if net ~ ANNOUNCE_V4 then accept; reject; }
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func prefixSetEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePrefixSetConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// deleteFromList posts a removal with the draft view the list page renders for it.
func deleteFromList(t *testing.T, env *testEnv, name string) *httptest.ResponseRecorder {
	t.Helper()
	return env.do(t, "POST", "/library/prefix-sets/"+name+"/delete",
		url.Values{"draftView": {shownDraftView(t, env, "/library/prefix-sets")}})
}

func TestAdaptivePrefixSetEditStagesTheListAndKeepsOtherPendingChanges(t *testing.T) {
	env := prefixSetEnv(t)
	page := env.do(t, "GET", "/library/prefix-sets", nil).Body.String()
	if row := tableRowNaming(t, page, "ANNOUNCE_V4"); !strings.Contains(row, `<td class="num mono">2</td>`) {
		t.Fatalf("the row does not count the two entries: %s", row)
	}

	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.9"}, "remoteAS": {"702"},
	}), "peer edit")
	rec := postAdaptiveForm(t, env, "/library/prefix-sets/ANNOUNCE_V4/edit", url.Values{
		"entries": {"# pasted note\n192.0.2.0/24\n\n203.0.113.0/24+\n"},
	})
	assertSeeOther(t, rec, "prefix set edit")

	draft := storedDraft(t, env)
	if len(draft.Changes.Peers) != 1 || *draft.Changes.Peers[0].Neighbor != "10.77.3.9" {
		t.Fatalf("the pending peer edit was lost: %+v", draft.Changes.Peers)
	}
	want := configmap.SetDraft{Name: "ANNOUNCE_V4", Kind: configmap.ChangeUpdate, Entries: []string{"192.0.2.0/24", "203.0.113.0/24+"}}
	if len(draft.Changes.PrefixSets) != 1 || draft.Changes.PrefixSets[0].Name != want.Name ||
		draft.Changes.PrefixSets[0].Kind != want.Kind || strings.Join(draft.Changes.PrefixSets[0].Entries, ",") != "192.0.2.0/24,203.0.113.0/24+" {
		t.Fatalf("staged sets = %+v, want %+v", draft.Changes.PrefixSets, want)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptivePrefixSetConf {
		t.Errorf("a save wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(adaptivePrefixSetConf,
		"[ 192.0.2.0/24, 198.51.100.0/24+ ]", "[ 192.0.2.0/24, 203.0.113.0/24+ ]", 1))
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: prefix set ANNOUNCE_V4 (2 entries)" {
		t.Errorf("event = %q", event.Message)
	}

	form := env.do(t, "GET", "/library/prefix-sets/ANNOUNCE_V4/edit", nil).Body.String()
	if !strings.Contains(form, "203.0.113.0/24&#43;") {
		t.Error("the form does not show the staged entries")
	}
	if rec := postAdaptiveForm(t, env, "/library/prefix-sets/ANNOUNCE_V4/edit", url.Values{
		"entries": {"192.0.2.0/24\n203.0.113.0/24+"},
	}); !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
}

func TestAdaptivePrefixSetCreateAndDeleteStageAgainstTheFiles(t *testing.T) {
	env := prefixSetEnv(t)
	rec := postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8{16,24}\n"},
	})
	assertSeeOther(t, rec, "create")
	rec = postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "already changes a prefix set") {
		t.Errorf("a second create of a staged name: code=%d", rec.Code)
	}
	rec = postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{"name": {"configure"}, "entries": {"10.0.0.0/8"}})
	if !strings.Contains(rec.Body.String(), "is a BIRD keyword") {
		t.Error("a control keyword was accepted as a name")
	}

	assertSeeOther(t, deleteFromList(t, env, "OLD_V4"), "delete unused")
	if rec := deleteFromList(t, env, "ANNOUNCE_V4"); !strings.Contains(flashOf(rec), "another statement of the config uses this name") {
		t.Errorf("flash = %q, want the in-use blocker", flashOf(rec))
	}

	draft := storedDraft(t, env)
	if len(draft.Changes.PrefixSets) != 2 || draft.Changes.PrefixSets[0].Kind != configmap.ChangeCreate ||
		draft.Changes.PrefixSets[1].Kind != configmap.ChangeDelete || draft.Changes.PrefixSets[1].Name != "OLD_V4" {
		t.Fatalf("staged sets = %+v, want the create and the removal", draft.Changes.PrefixSets)
	}
	if form := env.do(t, "GET", "/library/prefix-sets/OLD_V4/edit", nil).Body.String(); !strings.Contains(form, "removes this prefix set") ||
		strings.Contains(form, "Stage change") {
		t.Error("a set staged for removal still offers a save")
	}
}

func TestAdaptivePrefixSetSaveRefusesWhatTheViewOrTargetDoNotMatch(t *testing.T) {
	env := prefixSetEnv(t)
	const path = "/library/prefix-sets/ANNOUNCE_V4/edit"
	form := url.Values{"entries": {"192.0.2.0/24"}}
	if rec := env.do(t, "POST", path, form); rec.Code != http.StatusBadRequest {
		t.Errorf("a form without a draft view: code=%d, want 400", rec.Code)
	}
	form.Set("draftView", "7.0000000000000000")
	if rec := env.do(t, "POST", path, form); !strings.Contains(rec.Body.String(), staleDraftViewRefusal[:40]) {
		t.Errorf("a foreign draft view was not refused: code=%d", rec.Code)
	}
	form = url.Values{"entries": {"192.0.2.0/24"}, "instance": {"3"}, "draftView": {shownDraftView(t, env, path)}}
	if rec := env.do(t, "POST", path, form); !strings.Contains(flashOf(rec), "selected router changed") {
		t.Errorf("a form pinned to a remote target: flash=%q", flashOf(rec))
	}
	if rec := env.do(t, "POST", "/library/prefix-sets/ANNOUNCE_V4/toggle", url.Values{}); !strings.Contains(flashOf(rec), "no disabled state") {
		t.Errorf("toggle flash = %q", flashOf(rec))
	}
	if rec := env.do(t, "GET", "/library/prefix-sets/MISSING/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a name the files do not declare: code=%d, want 404", rec.Code)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused save left a draft: ok=%v err=%v", ok, err)
	}
}
