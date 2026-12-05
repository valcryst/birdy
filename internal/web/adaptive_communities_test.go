package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptiveCommunityConf = `router id 10.99.0.1;
define TRANSIT_ONLY = (65000, 666);
define OLD_TAG = (65000, 7);
define TAG_LIST = [ (65000, 1), (65000, 2) ];
filter community_tag { if TRANSIT_ONLY ~ bgp_community then reject; accept; }
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

func communityEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveCommunityConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// deleteCommunityFromList posts a removal with the draft view the list page renders for it.
func deleteCommunityFromList(t *testing.T, env *testEnv, name string) *httptest.ResponseRecorder {
	t.Helper()
	return env.do(t, "POST", "/library/communities/"+name+"/delete",
		url.Values{"draftView": {shownDraftView(t, env, "/library/communities")}})
}

func TestAdaptiveCommunityEditStagesTheTupleAndKeepsOtherPendingChanges(t *testing.T) {
	env := communityEnv(t)
	page := env.do(t, "GET", "/library/communities", nil).Body.String()
	if row := tableRowNaming(t, page, "TRANSIT_ONLY"); !strings.Contains(row, "(65000, 666)") {
		t.Errorf("the row does not show the tuple: %s", row)
	}
	// The native library and a define that lists several communities must not appear.
	for _, unwanted := range []string{"TAG_LIST", "GRACEFUL_SHUTDOWN", "BLACKHOLE"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the adaptive list should not contain %q", unwanted)
		}
	}
	if rec := env.do(t, "GET", "/library/communities/TAG_LIST/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a define holding a community list: code=%d, want 404", rec.Code)
	}

	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.9"}, "remoteAS": {"702"},
	}), "peer edit")
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/communities/TRANSIT_ONLY/edit", url.Values{
		"value": {"(65000, 667)"},
	}), "community edit")

	draft := storedDraft(t, env)
	if len(draft.Changes.Peers) != 1 || draft.Changes.Peers[0].Neighbor == nil || *draft.Changes.Peers[0].Neighbor != "10.77.3.9" {
		t.Fatalf("the pending peer edit was lost: %+v", draft.Changes.Peers)
	}
	if len(draft.Changes.Communities) != 1 {
		t.Fatalf("staged communities = %+v, want one change", draft.Changes.Communities)
	}
	change := draft.Changes.Communities[0]
	if change.Name != "TRANSIT_ONLY" || change.Kind != configmap.ChangeUpdate || change.Value != "(65000, 667)" {
		t.Fatalf("staged community = %+v, want the update of TRANSIT_ONLY", change)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveCommunityConf {
		t.Errorf("a save wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(adaptiveCommunityConf,
		"define TRANSIT_ONLY = (65000, 666);", "define TRANSIT_ONLY = (65000, 667);", 1))
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: community TRANSIT_ONLY (65000, 667)" {
		t.Errorf("event = %q", event.Message)
	}

	form := env.do(t, "GET", "/library/communities/TRANSIT_ONLY/edit", nil).Body.String()
	if !strings.Contains(form, "(65000, 667)") {
		t.Error("the form does not show the staged value")
	}
	if rec := postAdaptiveForm(t, env, "/library/communities/TRANSIT_ONLY/edit", url.Values{
		"value": {"(65000, 667)"},
	}); !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
}

func TestAdaptiveCommunityCreateAndDeleteStageAgainstTheFiles(t *testing.T) {
	env := communityEnv(t)
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/communities/new", url.Values{
		"name": {"NEW_TAG"}, "value": {"(65000, 100, 200)"},
	}), "create")
	rec := postAdaptiveForm(t, env, "/library/communities/new", url.Values{
		"name": {"NEW_LIST"}, "value": {"[ (65000, 1), (65000, 2) ]"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not a single community tuple") {
		t.Errorf("a list of communities: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = postAdaptiveForm(t, env, "/library/communities/new", url.Values{"name": {"NEW_TAG"}, "value": {"(65000, 9)"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "already changes a community") {
		t.Errorf("a second create of a staged name: code=%d", rec.Code)
	}
	rec = postAdaptiveForm(t, env, "/library/communities/new", url.Values{"name": {"configure"}, "value": {"(65000, 9)"}})
	if !strings.Contains(rec.Body.String(), "is a BIRD keyword") {
		t.Error("a control keyword was accepted as a name")
	}

	assertSeeOther(t, deleteCommunityFromList(t, env, "OLD_TAG"), "delete unused")
	if rec := deleteCommunityFromList(t, env, "TRANSIT_ONLY"); !strings.Contains(flashOf(rec), "another statement of the config uses this name") {
		t.Errorf("flash = %q, want the in-use blocker", flashOf(rec))
	}

	draft := storedDraft(t, env)
	if len(draft.Changes.Communities) != 2 || draft.Changes.Communities[0].Kind != configmap.ChangeCreate ||
		draft.Changes.Communities[1].Kind != configmap.ChangeDelete || draft.Changes.Communities[1].Name != "OLD_TAG" {
		t.Fatalf("staged communities = %+v, want the create and the removal", draft.Changes.Communities)
	}
	if form := env.do(t, "GET", "/library/communities/OLD_TAG/edit", nil).Body.String(); !strings.Contains(form, "removes this community") ||
		strings.Contains(form, "Stage change") {
		t.Error("a community staged for removal still offers a save")
	}
}

func TestAdaptiveCommunitySaveRefusesWhatTheViewOrTargetDoNotMatch(t *testing.T) {
	env := communityEnv(t)
	const path = "/library/communities/TRANSIT_ONLY/edit"
	form := url.Values{"value": {"(65000, 1)"}}
	if rec := env.do(t, "POST", path, form); rec.Code != http.StatusBadRequest {
		t.Errorf("a form without a draft view: code=%d, want 400", rec.Code)
	}
	form.Set("draftView", "7.0000000000000000")
	if rec := env.do(t, "POST", path, form); !strings.Contains(rec.Body.String(), staleDraftViewRefusal[:40]) {
		t.Errorf("a foreign draft view was not refused: code=%d", rec.Code)
	}
	form = url.Values{"value": {"(65000, 1)"}, "instance": {"3"}, "draftView": {shownDraftView(t, env, path)}}
	if rec := env.do(t, "POST", path, form); !strings.Contains(flashOf(rec), "selected router changed") {
		t.Errorf("a form pinned to a remote target: flash=%q", flashOf(rec))
	}
	if rec := env.do(t, "GET", "/library/communities/MISSING/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a name the files do not declare: code=%d, want 404", rec.Code)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused save left a draft: ok=%v err=%v", ok, err)
	}
}
