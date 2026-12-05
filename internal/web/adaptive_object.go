package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// configDraftEditor is what an adaptive save needs of a draft store: the row it
// would replace and the save that replaces it. A source that only reads leaves
// saving unavailable rather than writing a row the apply path does not read.
type configDraftEditor interface {
	CurrentDraft() (configdraft.Draft, bool, error)
	SaveDraft(changes configmap.Draft, baseHash string) (configdraft.Draft, error)
}

// adaptiveDraftSource resolves the store every adaptive save reads and writes. A
// wired source that cannot store is an error rather than a reason to fall back: a
// save into another row would be invisible to the apply the operator runs next.
func (s *Server) adaptiveDraftSource() (configDraftEditor, error) {
	if s.drafts == nil {
		return configdraft.NewInstanceDrafts(s.store, localDraftInstance)
	}
	drafts, ok := s.drafts.(configDraftEditor)
	if !ok {
		return nil, errors.New("the wired config draft source cannot store a draft")
	}
	return drafts, nil
}

// adaptiveDraftMerge folds a change into the pending draft and returns the draft to
// store. It must leave every entry it does not own as it found it: that is what
// keeps another page's staged change alive when this one saves.
type adaptiveDraftMerge func(pending configmap.Draft) configmap.Draft

// adaptiveObjectDraft is the stored draft as an object page reads it. Pending holds
// the staged changes only while an apply could still write them; a stale or applied
// draft stages nothing a page may show as its own.
type adaptiveObjectDraft struct {
	Status  adaptiveDraftStatus
	Present bool
	Pending configmap.Draft
}

// beginAdaptiveObjectWrite opens the write path every adaptive object save shares:
// the apply and config-operation locks, the mode re-check and the draft view the
// form was rendered with. It answers the refusal itself and returns ok=false;
// otherwise finish releases both locks and shown is the view token to stage against.
func (s *Server) beginAdaptiveObjectWrite(w http.ResponseWriter, r *http.Request, reload string) (finish func(), shown string, ok bool) {
	s.applyMu.Lock()
	release, locked := s.lockConfigOperation(w, r)
	if !locked {
		s.applyMu.Unlock()
		return nil, "", false
	}
	finish = func() {
		release()
		s.applyMu.Unlock()
	}
	if adaptive, modeRead := s.adaptiveConfigMode(w); !modeRead {
		finish()
		return nil, "", false
	} else if !adaptive {
		finish()
		http.Error(w, "The config mode changed. Reload "+reload+".", http.StatusConflict)
		return nil, "", false
	}
	if err := r.ParseForm(); err != nil {
		finish()
		http.Error(w, "bad form", http.StatusBadRequest)
		return nil, "", false
	}
	shown, valid := adaptiveShownView(r)
	if !valid {
		finish()
		http.Error(w, "The form does not name the draft view it was loaded with. Reload "+reload+".", http.StatusBadRequest)
		return nil, "", false
	}
	return finish, shown, true
}

// staleAdaptiveFormRefusal answers a form the Adaptive pages rendered once the
// request no longer edits the local adaptive files.
const staleAdaptiveFormRefusal = "The form was loaded in adaptive mode; this page no longer edits the local config files." +
	" Nothing was saved. Reload the page."

// refuseRemotePinOnLocalSelection answers a form whose page still names a remote
// target while the switcher moved to Local: the local file must not take the change.
// It writes the refusal and reports true when the handler must stop.
func (s *Server) refuseRemotePinOnLocalSelection(w http.ResponseWriter, r *http.Request, reload string) bool {
	if !remotePinnedFormOnLocalSelection(r) {
		return false
	}
	s.flashRedirect(w, r, reload, remoteModelPeerPinChanged, true)
	return true
}

// guardAdaptiveObjectPost refuses a stale Adaptive object form before dispatch and
// marks a live one for dispatch. The hidden draftView field, present even when empty,
// marks such a form: the native handler would write a model row from fields the form
// posted for the config files, and a selected remote router would take the write to
// its own target. The mark is what dispatch trusts instead of the mode read here,
// because a switch can overtake the request between the two.
func (s *Server) guardAdaptiveObjectPost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if !r.PostForm.Has("draftView") {
			next(w, r)
			return
		}
		if selectedInstanceID(r) != 0 {
			http.Error(w, staleAdaptiveFormRefusal, http.StatusConflict)
			return
		}
		if adaptive, ok := s.adaptiveConfigMode(w); !ok {
			return
		} else if !adaptive {
			http.Error(w, staleAdaptiveFormRefusal, http.StatusConflict)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), adaptiveObjectFormKey{}, true)))
	}
}

// adaptiveObjectFormKey carries the guard's admission of a draftView form through to
// dispatch.
type adaptiveObjectFormKey struct{}

// localAdaptiveObjectMode decides who serves one Adaptive object request on this
// instance. A selected remote router keeps the native path: its page is read from the
// target, and the local config mode says nothing about that router. A form the guard
// admitted stays Adaptive even if the mode changed since: dispatching it native would
// write a model row from the fields the form posted for the config files.
func (s *Server) localAdaptiveObjectMode(w http.ResponseWriter, r *http.Request) (adaptive, ok bool) {
	if selectedInstanceID(r) != 0 {
		return false, true
	}
	adaptive, ok = s.adaptiveConfigMode(w)
	if !ok || adaptive {
		return adaptive, ok
	}
	if adaptiveObjectFormMarked(r) {
		http.Error(w, staleAdaptiveFormRefusal, http.StatusConflict)
		return false, false
	}
	return false, true
}

// adaptiveObjectFormMarked reports whether the guard admitted this form as one the
// Adaptive pages rendered.
func adaptiveObjectFormMarked(r *http.Request) bool {
	marked, _ := r.Context().Value(adaptiveObjectFormKey{}).(bool)
	return marked
}

const staleDraftViewRefusal = "The pending draft changed since this page was loaded; nothing was saved." +
	" Reload the page to work from the current draft."

// readAdaptiveDraftStatus reads the draft row once with the status the Adaptive
// pages show. A missing row is not an error: ViewToken is still set, so a form
// posted from the page names "no draft" instead of an absent view.
func (s *Server) readAdaptiveDraftStatus(source adaptiveConfig) (adaptiveDraftStatus, configdraft.Draft, bool, error) {
	drafts, err := s.adaptiveDraftSource()
	if err != nil {
		return adaptiveDraftStatus{}, configdraft.Draft{}, false, err
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil {
		return adaptiveDraftStatus{}, configdraft.Draft{}, false, err
	}
	view, err := adaptiveDraftViewToken(draft, ok, source.current.LogicalHash)
	if err != nil || !ok {
		return adaptiveDraftStatus{ViewToken: view}, configdraft.Draft{}, false, err
	}
	status := adaptiveDraftStatus{
		Revision:  draft.Revision,
		Pending:   draft.Pending(),
		Stale:     draft.Pending() && draft.BaseHash != source.current.LogicalHash,
		ViewToken: view,
	}
	return status, draft, true, nil
}

// readAdaptiveObjectDraft reads the draft row once for an object page.
func (s *Server) readAdaptiveObjectDraft(source adaptiveConfig) (adaptiveObjectDraft, error) {
	status, draft, ok, err := s.readAdaptiveDraftStatus(source)
	held := adaptiveObjectDraft{Status: status}
	if err != nil || !ok {
		return held, err
	}
	held.Present = true
	if status.Pending && !status.Stale {
		held.Pending = draft.Changes
	}
	return held, nil
}

// adaptiveStoredDraft reads the draft the peer pages show and, when it is still
// pending, the peers it already changes, keyed by name. ok is false when the
// instance has no draft.
func (s *Server) adaptiveStoredDraft(source adaptiveConfig) (adaptiveDraftStatus, map[string]configmap.PeerDraft, bool, error) {
	status, draft, ok, err := s.readAdaptiveDraftStatus(source)
	if err != nil || !ok {
		return status, nil, ok, err
	}
	staged := make(map[string]configmap.PeerDraft, len(draft.Changes.Peers))
	if status.Pending {
		for _, peer := range draft.Changes.Peers {
			staged[peer.Name] = peer
		}
	}
	return status, staged, true, nil
}

// adaptiveObjectRefusal is the sentence that stops an object edit before it is
// offered: files birdy did not adopt, or a draft an apply already wrote. noun names
// what the page edits.
func adaptiveObjectRefusal(state authorship, draft *adaptiveDraftStatus, noun string) string {
	switch {
	case state != authOwned:
		return "The config files are not the ones birdy adopted (" + state.String() +
			"); " + noun + " editing stays read-only until they are adopted again."
	case draft != nil && !draft.Pending:
		return fmt.Sprintf("Draft revision %d waits for a confirm or a rollback; nothing is saved until it is resolved.",
			draft.Revision)
	}
	return ""
}

// adaptivePeerRefusal is adaptiveObjectRefusal for the peer pages.
func adaptivePeerRefusal(state authorship, draft *adaptiveDraftStatus) string {
	return adaptiveObjectRefusal(state, draft, "peer")
}

// adaptiveSaveOutcome is what a save reports back: either a reason it did not
// happen or the revision it stored.
type adaptiveSaveOutcome struct {
	Err      string
	Why      string
	Blockers []string
	Revision int64
}

// adaptiveStagedChange is a save that has not happened: one change checked against
// the files, with the draft source that would store it and the candidate the change
// set builds. Reading the block out of such a candidate is what the live preview
// does instead of storing it.
type adaptiveStagedChange struct {
	source    adaptiveConfig
	drafts    configDraftEditor
	changes   configmap.Draft
	candidate adaptiveCandidate
}

// stagedConfigChange checks one change against the files as they stand now and
// builds the candidate an apply would write. fresh is the draft a store with no
// pending draft gets; merge folds the change into a pending one. shown is the draft
// view the submitting page rendered, compared under the caller's locks so a stale tab
// cannot overwrite a newer draft; nil skips the check, for a caller whose body carries
// no view of the draft. A refusal is an outcome, never an error.
func (s *Server) stagedConfigChange(fresh configmap.Draft, merge adaptiveDraftMerge, shown *string) (adaptiveStagedChange, adaptiveSaveOutcome, error) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Err: err.Error()}, nil
	}
	if state := adaptiveAuthorship(source); state != authOwned {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Why: "The config files changed while this page was open (" + state.String() +
			"); nothing was saved. Reload the page to work from the files as they stand."}, nil
	}
	drafts, err := s.adaptiveDraftSource()
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	changes, refusal, err := adaptiveConfigChanges(drafts, source, fresh, merge, shown)
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	if refusal != "" {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Why: refusal}, nil
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, changes)
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	if len(blockers) != 0 {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Blockers: blockers}, nil
	}
	return adaptiveStagedChange{source: source, drafts: drafts, changes: changes, candidate: candidate}, adaptiveSaveOutcome{}, nil
}

// stagedPeerChange is stagedConfigChange for one peer block. A nil shown skips the
// draft view check, for the federation PUT whose body carries no view of the draft.
func (s *Server) stagedPeerChange(change configmap.PeerDraft, shown *string) (adaptiveStagedChange, adaptiveSaveOutcome, error) {
	return s.stagedConfigChange(configmap.Draft{Peers: []configmap.PeerDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergePeerDraft(pending, change) }, shown)
}

// saveStagedConfigChange stores a change staged under the caller's locks and audits
// the revision. audit builds the event text from the saved revision; it must not
// repeat a secret value.
func (s *Server) saveStagedConfigChange(r *http.Request, staged adaptiveStagedChange, audit func(revision int64) string) (adaptiveSaveOutcome, error) {
	saved, err := staged.drafts.SaveDraft(staged.changes, staged.source.current.LogicalHash)
	if errors.Is(err, store.ErrConfigApplyPending) {
		return adaptiveSaveOutcome{Why: "An apply is waiting for confirm or rollback; nothing was saved."}, nil
	}
	if err != nil {
		return adaptiveSaveOutcome{}, err
	}
	s.audit(r, audit(saved.Revision))
	return adaptiveSaveOutcome{Revision: saved.Revision}, nil
}

// saveAdaptiveObjectChange stages and stores one object change. audit builds the
// event text from the saved revision; it must not repeat a secret value.
func (s *Server) saveAdaptiveObjectChange(r *http.Request, fresh configmap.Draft, merge adaptiveDraftMerge,
	shown string, audit func(revision int64) string) (adaptiveSaveOutcome, error) {
	staged, outcome, err := s.stagedConfigChange(fresh, merge, &shown)
	if err != nil || stagedConfigRefused(outcome) {
		return outcome, err
	}
	return s.saveStagedConfigChange(r, staged, audit)
}

// saveAdaptivePeerChange stages and stores one peer change. Nothing is written to
// disk or to the model: the draft is what an apply under Changes turns into files.
func (s *Server) saveAdaptivePeerChange(r *http.Request, change configmap.PeerDraft, shown *string) (adaptiveSaveOutcome, error) {
	staged, outcome, err := s.stagedPeerChange(change, shown)
	if err != nil || stagedConfigRefused(outcome) {
		return outcome, err
	}
	return s.saveStagedConfigChange(r, staged, func(revision int64) string { return adaptivePeerSaveAudit(revision, change) })
}

// stagedConfigRefused reports an outcome that carries a reason instead of a staged
// change.
func stagedConfigRefused(outcome adaptiveSaveOutcome) bool {
	return outcome.Err != "" || outcome.Why != "" || len(outcome.Blockers) != 0
}

// adaptiveOutcomeText is the one sentence a redirect can flash for a refused save.
func adaptiveOutcomeText(outcome adaptiveSaveOutcome) string {
	switch {
	case outcome.Err != "":
		return outcome.Err
	case outcome.Why != "":
		return outcome.Why
	}
	return strings.Join(outcome.Blockers, "; ")
}

// adaptiveConfigChanges returns the change set to store: fresh when no draft exists,
// else the pending draft with merge applied. A refusal names a view that is not the
// stored one, a draft an apply already wrote, or a draft authored against other
// files. shown nil skips the view check, for a caller whose body carries no view.
func adaptiveConfigChanges(drafts configDraftEditor, source adaptiveConfig, fresh configmap.Draft,
	merge adaptiveDraftMerge, shown *string) (configmap.Draft, string, error) {
	current, ok, err := drafts.CurrentDraft()
	if err != nil {
		return fresh, "", err
	}
	if shown != nil {
		view, err := adaptiveDraftViewToken(current, ok, source.current.LogicalHash)
		if err != nil {
			return fresh, "", err
		}
		if *shown != view {
			return configmap.Draft{}, staleDraftViewRefusal, nil
		}
	}
	if !ok {
		return fresh, "", nil
	}
	switch {
	case !current.Pending():
		return configmap.Draft{}, fmt.Sprintf(
			"Draft revision %d waits for a confirm or a rollback; nothing was saved.", current.Revision), nil
	case current.BaseHash != source.current.LogicalHash:
		return configmap.Draft{}, "The pending draft was written against other config files; nothing was saved." +
			" Apply it or roll it back first, then edit again.", nil
	}
	return merge(current.Changes), "", nil
}

// mergeNamedDraft puts change into items under its name and keeps every other
// entry. combine decides what two changes of one name become. A name the list does
// not hold is appended.
func mergeNamedDraft[T any](items []T, change T, nameOf func(T) string, combine func(staged, change T) T) []T {
	out := append([]T(nil), items...)
	for at := range out {
		if nameOf(out[at]) == nameOf(change) {
			out[at] = combine(out[at], change)
			return out
		}
	}
	return append(out, change)
}

// mergePeerDraft replaces this peer's change in a pending draft and keeps every
// other change: saving one peer must not discard what another page staged.
func mergePeerDraft(base configmap.Draft, change configmap.PeerDraft) configmap.Draft {
	merged := base
	merged.Peers = mergeNamedDraft(base.Peers, change,
		func(peer configmap.PeerDraft) string { return peer.Name }, mergePeerChange)
	return merged
}
