package web

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// Adaptive reads the files on disk as it works, so a draft against files birdy
// never recorded a baseline for still reaches the apply form.
func TestAdaptiveChangesOffersApplyForFirstTimeFilesWithCurrentDraft(t *testing.T) {
	env, _ := newAdaptiveEnv(t)
	assertSeeOther(t, postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.4"},
	}), "stage a peer change without a recorded baseline")

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, `action="/apply"`) {
		t.Fatal("the first-time adaptive draft should offer the apply form")
	}
	for _, forbidden := range []string{
		`data-post="/apply/adopt"`, "Adopt these files", "has no current baseline", "has not adopted",
	} {
		if strings.Contains(page, forbidden) {
			t.Errorf("the adaptive changes page still carries the adoption affordance %q", forbidden)
		}
	}
	if api := env.do(t, "GET", "/api/changes", nil).Body.String(); !strings.Contains(api, `"ownership":"owned"`) {
		t.Errorf("the change state should treat the files on disk as the reference, body=%s", api)
	}
}

// A hand edit outside birdy leaves the draft current, because it is authored
// against the files as they stand, and must not hide the apply form.
func TestAdaptiveChangesOffersApplyForEditedFilesWithCurrentDraft(t *testing.T) {
	env := prefixSetEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePrefixSetConf+"\n# hand edit\n")
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"},
	}), "stage a prefix set against the edited files")

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, `action="/apply"`) {
		t.Fatal("an edited adaptive config with a current draft should offer the apply form")
	}
	if strings.Contains(page, `data-post="/apply/adopt"`) {
		t.Error("the adaptive changes page must not offer adoption")
	}
}

// The Native adoption route stays reachable by URL in Adaptive mode, so it has to
// refuse without recording a baseline or touching the applied hash.
func TestAdaptiveAdoptEndpointRefusesWithoutMutating(t *testing.T) {
	env := prefixSetEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePrefixSetConf+"\n# hand edit\n")
	before, ok, err := env.store.GetSettings()
	if err != nil || !ok {
		t.Fatalf("GetSettings = (_, %v, %v), want the stored settings", ok, err)
	}

	rec := env.do(t, "POST", "/apply/adopt", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("adopt in adaptive: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if flash := flashOf(rec); !strings.Contains(flash, "Native-mode action") {
		t.Errorf("the refusal should name the mode adoption belongs to, flash=%q", flash)
	}

	after, ok, err := env.store.GetSettings()
	if err != nil || !ok {
		t.Fatalf("GetSettings after adopt = (_, %v, %v), want the stored settings", ok, err)
	}
	if !reflect.DeepEqual(before.ConfigBaseline, after.ConfigBaseline) {
		t.Errorf("the adaptive adopt changed the baseline from %+v to %+v", before.ConfigBaseline, after.ConfigBaseline)
	}
	if after.AppliedConfigHash != before.AppliedConfigHash {
		t.Errorf("the adaptive adopt changed the applied hash from %q to %q",
			before.AppliedConfigHash, after.AppliedConfigHash)
	}
}

// A stale draft blocks the apply, and the page names the one action that clears
// it instead of leaving the operator with a refused form.
func TestAdaptiveChangesStaleDraftOffersDiscardButNoApply(t *testing.T) {
	env := prefixSetEnv(t)
	assertSeeOther(t, postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"},
	}), "stage a prefix set")
	writeAdaptiveFile(t, env.confPath, adaptivePrefixSetConf+"\n# later hand edit\n")

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if strings.Contains(page, `action="/apply"`) {
		t.Error("a stale draft must not offer the apply form")
	}
	if !strings.Contains(page, "written against other config files") {
		t.Error("the page should say why the draft cannot be applied")
	}
	if !strings.Contains(page, `form="discard-draft"`) {
		t.Error("the stale draft should offer the discard action")
	}
}
