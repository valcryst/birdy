package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

var draftViewField = regexp.MustCompile(`name="draftView" value="(\d+\.[0-9a-f]{16})"`)

// shownDraftView is what a browser would send back for the page at path.
func shownDraftView(t *testing.T, env *testEnv, path string) string {
	t.Helper()
	match := draftViewField.FindStringSubmatch(env.do(t, "GET", path, nil).Body.String())
	if match == nil {
		t.Fatalf("GET %s renders no draftView field", path)
	}
	return match[1]
}

// postAdaptiveForm submits a peer form from a page opened just now. Tests that need
// an older view build the POST themselves.
func postAdaptiveForm(t *testing.T, env *testEnv, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form.Set("draftView", shownDraftView(t, env, path))
	return env.do(t, "POST", path, form)
}

func TestAdaptivePeerSaveRefusesASecondSubmitOfTheSameView(t *testing.T) {
	const path = "/peers/AS702_SR3_V4/edit"
	for _, staged := range []bool{false, true} {
		name := "no draft"
		if staged {
			name = "pending draft"
		}
		t.Run(name, func(t *testing.T) {
			env := localPeerEnv(t)
			if staged {
				routerID := "10.99.0.2"
				saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{RouterID: &routerID})
			}
			view := shownDraftView(t, env, path)
			first := env.do(t, "POST", path, url.Values{"draftView": {view}, "neighbor": {"10.77.3.4"}})
			assertSeeOther(t, first, "first submit")
			saved := storedDraft(t, env)

			second := env.do(t, "POST", path, url.Values{"draftView": {view}, "neighbor": {"10.77.3.9"}})
			if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "changed since this page was loaded") {
				t.Fatalf("second submit: code=%d, want the stale-view refusal", second.Code)
			}
			after := storedDraft(t, env)
			assertDraftRevision(t, after, saved.Revision)
			if neighbor := onlyPeerChange(t, after).Neighbor; neighbor == nil || *neighbor != "10.77.3.4" {
				t.Errorf("neighbor = %v, want the first submit's address kept", neighbor)
			}
		})
	}
}

func TestAdaptivePeerCreateRefusesAViewOlderThanTheDraft(t *testing.T) {
	env := localPeerEnv(t)
	view := shownDraftView(t, env, "/peers/new")
	routerID := "10.99.0.2"
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{RouterID: &routerID})

	rec := env.do(t, "POST", "/peers/new", url.Values{
		"draftView": {view}, "name": {"AS64500_LAB"}, "template": {"verizon"},
		"neighbor": {"10.77.9.2"}, "remoteAS": {"64500"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "changed since this page was loaded") {
		t.Fatalf("create: code=%d, want the stale-view refusal", rec.Code)
	}
	if got := storedDraft(t, env); len(got.Changes.Peers) != 0 {
		t.Errorf("peer changes = %+v, want the pending draft untouched", got.Changes.Peers)
	}
}

func TestAdaptivePeerSaveRejectsAFormWithoutADraftRevision(t *testing.T) {
	for _, revision := range []url.Values{{}, {"draftView": {"x"}}, {"draftView": {"1"}}} {
		env := localPeerEnv(t)
		form := url.Values{"neighbor": {"10.77.3.4"}}
		for key, values := range revision {
			form[key] = values
		}
		if rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", form); rec.Code != http.StatusBadRequest {
			t.Errorf("form %v: code=%d, want 400", revision, rec.Code)
		}
		assertNoPeerDraft(t, env, "a form without a draft revision")
	}
}

func TestAdaptivePeerSaveRefusesAViewOfAnEarlierDraftThatHadTheSameRevision(t *testing.T) {
	const path = "/peers/AS702_SR3_V4/edit"
	env := localPeerEnv(t)
	drafts := localDrafts(t, env)
	oldID := "10.99.0.2"
	first := saveTestDraft(t, env, drafts, configmap.Draft{RouterID: &oldID})
	view := shownDraftView(t, env, path)
	if ok, err := drafts.MarkApplied(first, strings.Repeat("b", 64)); err != nil || !ok {
		t.Fatalf("MarkApplied = %v, %v", ok, err)
	}
	if ok, err := drafts.Confirm(storedDraft(t, env)); err != nil || !ok {
		t.Fatalf("Confirm = %v, %v", ok, err)
	}
	newID := "10.99.0.3"
	second := saveTestDraft(t, env, drafts, configmap.Draft{RouterID: &newID})
	if second.Revision != first.Revision {
		t.Fatalf("revisions %d and %d: the store should reuse the freed revision", first.Revision, second.Revision)
	}

	rec := env.do(t, "POST", path, url.Values{"draftView": {view}, "neighbor": {"10.77.3.4"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "changed since this page was loaded") {
		t.Fatalf("submit: code=%d, want the stale-view refusal", rec.Code)
	}
	after := storedDraft(t, env)
	if len(after.Changes.Peers) != 0 || after.Changes.RouterID == nil || *after.Changes.RouterID != "10.99.0.3" {
		t.Errorf("draft changes = %+v, want the second draft untouched", after.Changes)
	}
}

func TestAdaptivePeerFormFoldsItsSectionsIntoOneAccordion(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if got := strings.Count(page, `<details class="card collapse-card" name="peer-setup"`); got != 4 {
		t.Errorf("the page has %d collapsible sections, want 4", got)
	}
	if got := strings.Count(page, `<details class="card collapse-card" name="peer-setup" open>`); got != 1 {
		t.Errorf("the page opens %d sections, want 1", got)
	}
	if want := `<script src="/static/peer-form-accordion.js?v=dev-ui1"></script>`; !strings.Contains(page, want) {
		t.Errorf("the page should load %q", want)
	}
}

func TestAdaptivePeerFormCarriesTheRevisionOfAStaleDraft(t *testing.T) {
	env := localPeerEnv(t)
	routerID := "10.99.0.2"
	if _, err := localDrafts(t, env).SaveDraft(configmap.Draft{RouterID: &routerID}, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	for _, path := range []string{"/peers/AS702_SR3_V4/edit", "/peers/new"} {
		if got := shownDraftView(t, env, path); !strings.HasPrefix(got, "1.") {
			t.Errorf("%s shows draft view %s, want the stale draft's revision 1 first", path, got)
		}
	}
}
