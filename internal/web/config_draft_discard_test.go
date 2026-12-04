package web

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// A pending draft stays discardable while its candidate is in sync and after an
// out-of-band edit made it stale. Discarding deletes the row only: the bytes on
// disk and BIRD stay exactly as they were.
func TestChangesShowsAndDiscardsAPendingDraft(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")
	before := readAdaptiveFile(t, peerPath)
	// The same neighbor the file already declares: the draft changes nothing, so
	// the page reads in sync and still has a draft to clear.
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.3"))

	page := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "In sync") {
		t.Fatal("a draft that writes the running config should read in sync")
	}
	if !strings.Contains(page, `action="/changes/draft/discard"`) {
		t.Fatal("an in-sync draft should still offer the discard control")
	}

	writeAdaptiveFile(t, peerPath, before+"\n# edited out of band\n")
	page = env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "written against other config files") {
		t.Fatal("the edited files should make the draft stale")
	}
	if !strings.Contains(page, `action="/changes/draft/discard"`) {
		t.Fatal("a stale draft should still offer the discard control")
	}

	// A config birdy cannot parse blocks the candidate, not the reset: the draft
	// has to stay removable so the operator can start over.
	broken := "protocol bgp {\n"
	writeAdaptiveFile(t, peerPath, broken)
	page = env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(page, "Cannot read the config files") {
		t.Fatal("the broken files should block the candidate")
	}
	if !strings.Contains(page, `action="/changes/draft/discard"`) {
		t.Fatal("an invalid candidate should still offer the discard control")
	}

	view := shownDraftView(t, env, "/changes")
	rec := env.do(t, "POST", "/changes/draft/discard", url.Values{"draftView": {view}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("discard: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if flash := flashOf(rec); !strings.Contains(flash, "Discarded pending config draft revision 1") {
		t.Errorf("discard flash = %q, want the discarded revision", flash)
	}
	if _, ok, err := drafts.CurrentDraft(); err != nil || ok {
		t.Fatalf("CurrentDraft after discard = (_, %v, %v), want the draft gone", ok, err)
	}
	if got := readAdaptiveFile(t, peerPath); got != broken {
		t.Error("discarding a draft must not write the config files")
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("discarding a draft must not talk to BIRD, calls=%v", env.fc.calls)
	}
	newest := newestEvent(t, env)
	if newest.Kind != store.EventModelChange || newest.Actor != "admin" ||
		!strings.Contains(newest.Message, "discarded pending config draft revision 1") {
		t.Errorf("audit event = %+v, want a model change naming the discarded revision", newest)
	}
}

// The view token binds the POST to the draft and files the page was rendered
// from: a newer save cannot be deleted by the older page.
func TestChangesDiscardRefusesAStaleViewToken(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	view := shownDraftView(t, env, "/changes")
	newer := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.5"))

	rec := env.do(t, "POST", "/changes/draft/discard", url.Values{"draftView": {view}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("discard with a stale view: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if flash := flashOf(rec); !strings.Contains(flash, "changed since this page was loaded") {
		t.Errorf("discard with a stale view flash = %q, want the stale refusal", flash)
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the newer draft kept", ok, err)
	}
	if current.Revision != newer.Revision || !current.Pending() {
		t.Errorf("stored draft = revision %d pending %v, want revision %d pending",
			current.Revision, current.Pending(), newer.Revision)
	}
}

// Read-only is the hard boundary: the route refuses before it reads the draft.
func TestChangesDiscardIsRefusedInReadOnlyMode(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, configmap.Draft{PrefixSets: []configmap.SetDraft{{
		Name: "zz_discard", Kind: configmap.ChangeCreate, Entries: []string{"192.0.2.0/24"},
	}}})
	view := shownDraftView(t, env, "/changes")
	env.srv.readOnly = true

	rec := env.do(t, "POST", "/changes/draft/discard", url.Values{"draftView": {view}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("discard in read-only mode: code=%d, want %d", rec.Code, http.StatusForbidden)
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || current.Revision != saved.Revision {
		t.Errorf("draft after the refused discard = (%+v, %v, %v), want revision %d kept",
			current, ok, err, saved.Revision)
	}
}
