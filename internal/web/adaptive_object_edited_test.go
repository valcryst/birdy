package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// A hand edit outside birdy leaves the files edited, not foreign: the object pages
// still offer their editors and stage against the files as they stand. The draft
// belongs to the edited digest, so it stays pending and nothing is written.
func TestAdaptiveObjectStagesAgainstFilesEditedOutsideBirdy(t *testing.T) {
	env := prefixSetEnv(t)
	edited := adaptivePrefixSetConf + "\n# hand edit\n"
	writeAdaptiveFile(t, env.confPath, edited)

	list := env.do(t, "GET", "/library/prefix-sets", nil).Body.String()
	if !strings.Contains(list, `href="/library/prefix-sets/new"`) {
		t.Error("the edited files should still offer a new prefix set")
	}
	if !strings.Contains(list, `title="Edit ANNOUNCE_V4"`) {
		t.Error("the edited files should still offer the editor for ANNOUNCE_V4")
	}

	rec := postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"},
	})
	assertSeeOther(t, rec, "create against the edited files")

	draft := storedDraft(t, env)
	if want := adoptedLogicalHash(t, env); draft.BaseHash != want {
		t.Errorf("base hash = %q, want the digest of the edited files %q", draft.BaseHash, want)
	}
	if len(draft.Changes.PrefixSets) != 1 || draft.Changes.PrefixSets[0].Name != "NEW_V4" ||
		draft.Changes.PrefixSets[0].Kind != configmap.ChangeCreate {
		t.Fatalf("staged sets = %+v, want the new define only", draft.Changes.PrefixSets)
	}
	if got := readAdaptiveFile(t, env.confPath); got != edited {
		t.Errorf("staging wrote the entry file:\n%s", got)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("staging the draft should not reach BIRD, calls=%v", env.fc.calls)
	}
}

// A draft authored against the files from before the hand edit describes neither
// them nor the ones that stand now. A save is refused instead of folded into it, and
// the stored draft keeps the revision and the changes it had.
func TestAdaptiveObjectSaveRefusesAStaleDraftAndKeepsIt(t *testing.T) {
	env := prefixSetEnv(t)
	routerID := "10.99.0.2"
	stale := saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{RouterID: &routerID})
	edited := adaptivePrefixSetConf + "\n# hand edit\n"
	writeAdaptiveFile(t, env.confPath, edited)

	rec := postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "written against other config files") {
		t.Fatalf("code=%d body=%s, want the stale-draft refusal on the form", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Discard it under Changes") {
		t.Error("the refusal should name the action that clears the draft")
	}

	draft := storedDraft(t, env)
	if draft.Revision != stale.Revision || draft.BaseHash != stale.BaseHash {
		t.Errorf("stored draft = revision %d base %q, want the untouched revision %d base %q",
			draft.Revision, draft.BaseHash, stale.Revision, stale.BaseHash)
	}
	if draft.Changes.RouterID == nil || *draft.Changes.RouterID != routerID || len(draft.Changes.PrefixSets) != 0 {
		t.Errorf("draft changes = %+v, want only the router id and no merged prefix set", draft.Changes)
	}
	if got := readAdaptiveFile(t, env.confPath); got != edited {
		t.Errorf("a refused save wrote the entry file:\n%s", got)
	}
}

// Files birdy has no baseline for are still the state these pages edit: the editor
// opens, and a save binds the draft to the files it just read. Adoption is a native
// step and decides nothing about an Adaptive save.
func TestAdaptiveObjectStagesWithNoAdoptedBaseline(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePrefixSetConf)
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("read the config files: %v", err)
	}

	list := env.do(t, "GET", "/library/prefix-sets", nil).Body.String()
	if !strings.Contains(list, `href="/library/prefix-sets/new"`) {
		t.Error("the files without a baseline should still offer a new prefix set")
	}
	if !strings.Contains(list, `title="Edit ANNOUNCE_V4"`) {
		t.Error("the files without a baseline should still offer the editor for ANNOUNCE_V4")
	}

	form := env.do(t, "GET", "/library/prefix-sets/ANNOUNCE_V4/edit", nil).Body.String()
	if !strings.Contains(form, "Stage change") {
		t.Error("the edit form should offer the save")
	}
	if strings.Contains(form, "Adopt the config files") {
		t.Error("the edit form should not ask for an adoption")
	}

	rec := postAdaptiveForm(t, env, "/library/prefix-sets/new", url.Values{
		"name": {"NEW_V4"}, "entries": {"10.0.0.0/8"},
	})
	assertSeeOther(t, rec, "create without a recorded baseline")
	if flash := flashOf(rec); strings.Contains(flash, "Adopt the config files") {
		t.Errorf("the save answer should not ask for an adoption: %q", flash)
	}

	draft := storedDraft(t, env)
	if draft.BaseHash != source.current.LogicalHash {
		t.Errorf("base hash = %q, want the digest of the files as they stand %q",
			draft.BaseHash, source.current.LogicalHash)
	}
	if len(draft.Changes.PrefixSets) != 1 || draft.Changes.PrefixSets[0].Name != "NEW_V4" ||
		draft.Changes.PrefixSets[0].Kind != configmap.ChangeCreate {
		t.Fatalf("staged sets = %+v, want the new define only", draft.Changes.PrefixSets)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptivePrefixSetConf {
		t.Errorf("staging wrote the entry file:\n%s", got)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("staging the draft should not reach BIRD, calls=%v", env.fc.calls)
	}
}
