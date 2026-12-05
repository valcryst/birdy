package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptiveASSetConf = `router id 10.99.0.1;
define CUSTOMER_AS = [ 64500, 64501..64510 ];
define OLD_AS = [ 64590 ];
filter customer_in { if bgp_path.last ~ CUSTOMER_AS then accept; reject; }
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func asSetEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveASSetConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// deleteASSetFromList posts a removal with the draft view the list page renders.
func deleteASSetFromList(t *testing.T, env *testEnv, name string) *httptest.ResponseRecorder {
	t.Helper()
	return env.do(t, "POST", "/library/as-sets/"+name+"/delete",
		url.Values{"draftView": {shownDraftView(t, env, "/library/as-sets")}})
}

func TestAdaptiveASSetEditStagesTheListAndKeepsOtherPendingChanges(t *testing.T) {
	env := asSetEnv(t)
	page := env.do(t, "GET", "/library/as-sets", nil).Body.String()
	if row := tableRowNaming(t, page, "CUSTOMER_AS"); !strings.Contains(row, `<td class="num mono">2</td>`) {
		t.Fatalf("the row does not count the two members: %s", row)
	}

	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.9"}, "remoteAS": {"702"},
	}), "peer edit")
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/as-sets/CUSTOMER_AS/edit", url.Values{
		"entries": {"# pasted note\n64500\n\n64502..64510\n"},
	}), "AS set edit")

	draft := storedDraft(t, env)
	if len(draft.Changes.Peers) != 1 || *draft.Changes.Peers[0].Neighbor != "10.77.3.9" {
		t.Fatalf("the pending peer edit was lost: %+v", draft.Changes.Peers)
	}
	if len(draft.Changes.ASSets) != 1 || draft.Changes.ASSets[0].Name != "CUSTOMER_AS" ||
		draft.Changes.ASSets[0].Kind != configmap.ChangeUpdate ||
		strings.Join(draft.Changes.ASSets[0].Entries, ",") != "64500,64502..64510" {
		t.Fatalf("staged sets = %+v, want the rewritten CUSTOMER_AS", draft.Changes.ASSets)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveASSetConf {
		t.Errorf("a save wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(adaptiveASSetConf,
		"[ 64500, 64501..64510 ]", "[ 64500, 64502..64510 ]", 1))
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: AS set CUSTOMER_AS (2 members)" {
		t.Errorf("event = %q", event.Message)
	}

	form := env.do(t, "GET", "/library/as-sets/CUSTOMER_AS/edit", nil).Body.String()
	if !strings.Contains(form, "64502..64510") {
		t.Error("the form does not show the staged members")
	}
	if rec := postAdaptiveForm(t, env, "/library/as-sets/CUSTOMER_AS/edit", url.Values{
		"entries": {"64500\n64502..64510"},
	}); !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
}

func TestAdaptiveASSetCreateAndDeleteStageAgainstTheFiles(t *testing.T) {
	env := asSetEnv(t)
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/as-sets/new", url.Values{
		"name": {"NEW_CUSTOMER_AS"}, "entries": {"64600..64610\n"},
	}), "create")
	if rec := postAdaptiveForm(t, env, "/library/as-sets/new", url.Values{
		"name": {"NEW_CUSTOMER_AS"}, "entries": {"64600"},
	}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "already changes an AS set") {
		t.Errorf("a second create of a staged name: code=%d", rec.Code)
	}
	if rec := postAdaptiveForm(t, env, "/library/as-sets/new", url.Values{
		"name": {"configure"}, "entries": {"64600"},
	}); !strings.Contains(rec.Body.String(), "is a BIRD keyword") {
		t.Error("a control keyword was accepted as a name")
	}

	assertSeeOther(t, deleteASSetFromList(t, env, "OLD_AS"), "delete unused")
	if rec := deleteASSetFromList(t, env, "CUSTOMER_AS"); !strings.Contains(flashOf(rec), "another statement of the config uses this name") {
		t.Errorf("flash = %q, want the in-use blocker", flashOf(rec))
	}

	draft := storedDraft(t, env)
	if len(draft.Changes.ASSets) != 2 || draft.Changes.ASSets[0].Kind != configmap.ChangeCreate ||
		draft.Changes.ASSets[0].Name != "NEW_CUSTOMER_AS" ||
		draft.Changes.ASSets[1].Kind != configmap.ChangeDelete || draft.Changes.ASSets[1].Name != "OLD_AS" {
		t.Fatalf("staged sets = %+v, want the create and the removal", draft.Changes.ASSets)
	}
	// A create goes in front of the entry file's first statement, so every include
	// that may use it comes after it.
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", "define NEW_CUSTOMER_AS = [ 64600..64610 ];\n"+
		strings.Replace(adaptiveASSetConf, "define OLD_AS = [ 64590 ];\n", "", 1))
	if _, err := env.store.GetASSetByName("NEW_CUSTOMER_AS"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a staged create left a model row behind: err=%v", err)
	}
	if form := env.do(t, "GET", "/library/as-sets/OLD_AS/edit", nil).Body.String(); !strings.Contains(form, "removes this AS set") ||
		strings.Contains(form, "Stage change") {
		t.Error("a set staged for removal still offers a save")
	}
}

func TestAdaptiveASSetSaveRefusesWhatTheViewOrTargetDoNotMatch(t *testing.T) {
	env := asSetEnv(t)
	const path = "/library/as-sets/CUSTOMER_AS/edit"
	form := url.Values{"entries": {"64500"}}
	if rec := env.do(t, "POST", path, form); rec.Code != http.StatusBadRequest {
		t.Errorf("a form without a draft view: code=%d, want 400", rec.Code)
	}
	form.Set("draftView", "7.0000000000000000")
	if rec := env.do(t, "POST", path, form); !strings.Contains(rec.Body.String(), staleDraftViewRefusal[:40]) {
		t.Errorf("a foreign draft view was not refused: code=%d", rec.Code)
	}
	form = url.Values{"entries": {"64500"}, "instance": {"3"}, "draftView": {shownDraftView(t, env, path)}}
	if rec := env.do(t, "POST", path, form); !strings.Contains(flashOf(rec), "selected router changed") {
		t.Errorf("a form pinned to a remote target: flash=%q", flashOf(rec))
	}
	for _, entry := range []string{"AS64500", "64500 # customer"} {
		if rec := postAdaptiveForm(t, env, path, url.Values{"entries": {entry}}); !strings.Contains(rec.Body.String(),
			"the value is not an element of a prefix set or an AS set") {
			t.Errorf("entry %q the writer cannot write: code=%d", entry, rec.Code)
		}
	}
	if rec := env.do(t, "GET", "/library/as-sets/MISSING/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a name the files do not declare: code=%d, want 404", rec.Code)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused save left a draft: ok=%v err=%v", ok, err)
	}
}
