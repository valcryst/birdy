package configdraft_test

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// The hashes are distinct logical config hashes: a draft is written against one,
// and an apply leaves the files on another.
const (
	configHashBefore = "1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a"
	configHashAfter  = "2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1b"
	configHashOther  = "3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c"
)

// Both contracts the rest of birdy wires against: the store implements the draft
// source's persistence port, and the source keeps the signature an adaptive apply
// reads (web.ConfigDraftSource, which is not imported here so that web may import
// this package without a cycle).
var (
	_ configdraft.AdaptiveDraftStore = (*store.Store)(nil)
	_ interface {
		PendingConfigDraft() (configmap.Draft, bool, error)
	} = (*configdraft.InstanceDrafts)(nil)
)

// draftEnv is one SQLite file and the store open on it, so a test can close and
// reopen it the way a restart does.
type draftEnv struct {
	path  string
	store *store.Store
}

func openDraftEnv(t *testing.T) *draftEnv {
	t.Helper()
	env := &draftEnv{path: filepath.Join(t.TempDir(), "birdy.db")}
	env.store = openDraftStore(t, env.path)
	t.Cleanup(func() {
		if err := env.store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return env
}

func (e *draftEnv) restart(t *testing.T) {
	t.Helper()
	if err := e.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	e.store = openDraftStore(t, e.path)
}

func openDraftStore(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return s
}

func newDrafts(t *testing.T, env *draftEnv) *configdraft.InstanceDrafts {
	t.Helper()
	drafts, err := configdraft.NewInstanceDrafts(env.store, "rtr1")
	if err != nil {
		t.Fatalf("NewInstanceDrafts: %v", err)
	}
	return drafts
}

// officePrefixes is a draft change that needs no pointer fields, so a round trip
// through the payload shows every field it carries.
func officePrefixes() configmap.Draft {
	return configmap.Draft{PrefixSets: []configmap.SetDraft{{
		Name:    "OFFICE",
		Kind:    configmap.ChangeCreate,
		Entries: []string{"192.0.2.0/24", "2001:db8:1::/48+"},
	}}}
}

func TestDraftApplySurvivesRestartAndConfirmConsumesIt(t *testing.T) {
	env := openDraftEnv(t)
	drafts := newDrafts(t, env)

	saved, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if saved.Revision != 1 || saved.BaseHash != configHashBefore || !saved.Pending() {
		t.Fatalf("saved draft = %+v, want revision 1 pending on the config hash it was written against", saved)
	}

	applied, err := drafts.MarkApplied(saved, configHashAfter)
	if err != nil {
		t.Fatalf("MarkApplied: %v", err)
	}
	if !applied {
		t.Fatal("MarkApplied reported a stale draft, want the revision it was given")
	}

	env.restart(t)
	drafts = newDrafts(t, env)

	if changes, ok, err := drafts.PendingConfigDraft(); err != nil || ok || len(changes.PrefixSets) != 0 {
		t.Fatalf("pending draft after an apply = (%+v, %v, %v), want nothing to write", changes, ok, err)
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft after a restart = (_, %v, %v), want the applied draft", ok, err)
	}
	if current.State != store.AdaptiveDraftApplied || current.TargetHash != configHashAfter || current.Revision != 1 {
		t.Fatalf("applied draft = %+v, want revision 1 applied on %s", current, configHashAfter)
	}
	if !reflect.DeepEqual(current.Changes, officePrefixes()) {
		t.Fatalf("applied draft changes = %+v, want them unchanged by the restart", current.Changes)
	}

	confirmed, err := drafts.Confirm(current)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if !confirmed {
		t.Fatal("Confirm reported a stale draft, want the revision the apply wrote")
	}
	if _, ok, err := drafts.CurrentDraft(); err != nil || ok {
		t.Fatalf("CurrentDraft after a confirm = (_, %v, %v), want the draft consumed", ok, err)
	}
}

func TestDraftApplyRefusesARevisionThatMovedOn(t *testing.T) {
	env := openDraftEnv(t)
	drafts := newDrafts(t, env)

	shown, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if _, err := drafts.SaveDraft(officePrefixes(), configHashBefore); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	applied, err := drafts.MarkApplied(shown, configHashAfter)
	if err != nil {
		t.Fatalf("MarkApplied: %v", err)
	}
	if applied {
		t.Fatal("MarkApplied applied a revision a newer draft had replaced")
	}

	// The same revision number from a page that names another config: the guard is
	// the pair, not the counter alone.
	otherBase := configdraft.Draft{Revision: 2, BaseHash: configHashOther, State: store.AdaptiveDraftPending}
	if applied, err := drafts.MarkApplied(otherBase, configHashAfter); err != nil || applied {
		t.Fatalf("MarkApplied onto another base config = (%v, %v), want it refused", applied, err)
	}

	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the newer draft untouched", ok, err)
	}
	if current.Revision != 2 || current.State != store.AdaptiveDraftPending || current.TargetHash != "" {
		t.Fatalf("stored draft = %+v, want revision 2 still pending after the refused applies", current)
	}
}

func TestDraftConfirmRefusesAnApplyThatMovedOn(t *testing.T) {
	env := openDraftEnv(t)
	drafts := newDrafts(t, env)

	saved, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if applied, err := drafts.MarkApplied(saved, configHashAfter); err != nil || !applied {
		t.Fatalf("MarkApplied = (%v, %v), want the draft applied", applied, err)
	}

	otherApply := configdraft.Draft{Revision: 1, TargetHash: configHashOther, State: store.AdaptiveDraftApplied}
	if confirmed, err := drafts.Confirm(otherApply); err != nil || confirmed {
		t.Fatalf("Confirm onto another applied hash = (%v, %v), want it refused", confirmed, err)
	}

	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the applied draft to survive the refused confirm", ok, err)
	}
	if current.TargetHash != configHashAfter || current.State != store.AdaptiveDraftApplied {
		t.Fatalf("stored draft = %+v, want it still applied on %s", current, configHashAfter)
	}
}

func TestDraftRefusesAPayloadOfAnotherFormat(t *testing.T) {
	env := openDraftEnv(t)
	drafts := newDrafts(t, env)

	// A row another version wrote: the store keeps the payload opaque, so only the
	// draft source can tell that it cannot read it.
	if _, err := env.store.SaveAdaptiveDraft(store.AdaptiveDraft{
		Instance: "rtr1",
		BaseHash: configHashBefore,
		Payload:  `{"format":"birdy-config-draft/2","changes":{"PrefixSets":[]}}`,
	}); err != nil {
		t.Fatalf("SaveAdaptiveDraft: %v", err)
	}

	changes, ok, err := drafts.PendingConfigDraft()
	if err == nil {
		t.Fatalf("PendingConfigDraft of a foreign payload = (%+v, %v, nil), want an error", changes, ok)
	}
	if ok {
		t.Fatal("PendingConfigDraft offered a payload it could not read")
	}
}

func TestDraftSaveWaitsForAPendingApplyToResolve(t *testing.T) {
	env := openDraftEnv(t)
	drafts := newDrafts(t, env)

	if _, err := env.store.CreateConfigVersion(store.ConfigVersion{
		SHA256: configHashBefore,
		Status: store.ConfigPending,
		Mode:   store.ConfigModeAdaptive,
	}); err != nil {
		t.Fatalf("CreateConfigVersion: %v", err)
	}

	_, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
	if !errors.Is(err, store.ErrConfigApplyPending) {
		t.Fatalf("SaveDraft while an apply waits for confirm = %v, want %v", err, store.ErrConfigApplyPending)
	}
	if _, ok, err := drafts.CurrentDraft(); err != nil || ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want no draft stored", ok, err)
	}
}

// Discarding deletes exactly the pending revision a page showed. A newer draft or
// an applied one must survive: the guarded delete is what keeps a stale page from
// clearing work it never saw.
func TestDraftDiscardLeavesANewerOrAppliedDraftAlone(t *testing.T) {
	tests := []struct {
		name         string
		prepare      func(t *testing.T, drafts *configdraft.InstanceDrafts) configdraft.Draft
		wantRevision int64
		wantState    store.AdaptiveDraftState
	}{
		{
			name: "a revision a newer draft replaced",
			prepare: func(t *testing.T, drafts *configdraft.InstanceDrafts) configdraft.Draft {
				t.Helper()
				shown, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
				if err != nil {
					t.Fatalf("SaveDraft: %v", err)
				}
				if _, err := drafts.SaveDraft(officePrefixes(), configHashBefore); err != nil {
					t.Fatalf("SaveDraft: %v", err)
				}
				return shown
			},
			wantRevision: 2,
			wantState:    store.AdaptiveDraftPending,
		},
		{
			name: "an applied draft",
			prepare: func(t *testing.T, drafts *configdraft.InstanceDrafts) configdraft.Draft {
				t.Helper()
				saved, err := drafts.SaveDraft(officePrefixes(), configHashBefore)
				if err != nil {
					t.Fatalf("SaveDraft: %v", err)
				}
				if applied, err := drafts.MarkApplied(saved, configHashAfter); err != nil || !applied {
					t.Fatalf("MarkApplied = (%v, %v), want the draft applied", applied, err)
				}
				current, ok, err := drafts.CurrentDraft()
				if err != nil || !ok {
					t.Fatalf("CurrentDraft = (_, %v, %v), want the applied draft", ok, err)
				}
				return current
			},
			wantRevision: 1,
			wantState:    store.AdaptiveDraftApplied,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := openDraftEnv(t)
			drafts := newDrafts(t, env)
			target := tt.prepare(t, drafts)

			discarded, err := drafts.Discard(target)
			if err != nil {
				t.Fatalf("Discard: %v", err)
			}
			if discarded {
				t.Fatal("Discard deleted a draft that was not the pending current row")
			}
			current, ok, err := drafts.CurrentDraft()
			if err != nil || !ok {
				t.Fatalf("CurrentDraft = (_, %v, %v), want the draft kept", ok, err)
			}
			if current.Revision != tt.wantRevision || current.State != tt.wantState {
				t.Fatalf("stored draft = revision %d state %q, want revision %d state %q",
					current.Revision, current.State, tt.wantRevision, tt.wantState)
			}
		})
	}
}
