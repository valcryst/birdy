package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/configdraft"
)

// pendingDraftControl is a pending adaptive draft as Changes offers it for
// discard: the revision and view token the form posts back, and whether the files
// on disk no longer match the base it was written against.
type pendingDraftControl struct {
	Revision  int64
	ViewToken string
	Stale     bool
}

const (
	noPendingDraftMessage    = "There is no pending config draft to discard."
	staleDraftDiscardRefusal = "The pending config draft changed since this page was loaded; nothing was discarded." +
		" Reload Changes and review it again."
)

// fillPendingDraftControl describes the pending draft so the page can offer to
// discard it. filesHash is the logical hash of the files on disk, "" when they
// could not be read; the token then still names the draft, and a page loaded while
// the files were unreadable refuses once they are readable again.
func (s *Server) fillPendingDraftControl(v *changesView, filesHash string) error {
	drafts, err := s.draftLifecycle()
	if err != nil || drafts == nil {
		return err
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || !draft.Pending() {
		return err
	}
	token, err := adaptiveDraftViewToken(draft, true, filesHash)
	if err != nil {
		return err
	}
	v.PendingDraft = &pendingDraftControl{
		Revision:  draft.Revision,
		ViewToken: token,
		Stale:     filesHash != "" && draft.BaseHash != filesHash,
	}
	return nil
}

// handleDiscardConfigDraft deletes a pending draft without writing a file or
// asking BIRD anything. The form names the revision and view it was rendered
// from, so a page that went stale cannot delete the draft that replaced it.
func (s *Server) handleDiscardConfigDraft(w http.ResponseWriter, r *http.Request) {
	if !s.writeGuard(w) {
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if adaptive, ok := s.adaptiveConfigMode(w); !ok {
		return
	} else if !adaptive {
		http.Error(w, "The config mode changed. Reload the changes page.", http.StatusConflict)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	shown := strings.TrimSpace(r.PostFormValue("draftView"))
	if !adaptiveDraftViewShape.MatchString(shown) {
		http.Error(w, "The form does not name the draft view it was loaded with. Reload Changes.", http.StatusBadRequest)
		return
	}
	drafts, current, ok := s.pendingDraftForDiscard(w, r)
	if !ok {
		return
	}
	matches, err := s.configDraftViewMatches(shown, current)
	if err != nil {
		s.serverError(w, "compare the config draft view", err)
		return
	}
	if !matches {
		s.redirectChanges(w, r, staleDraftDiscardRefusal)
		return
	}
	discarded, err := drafts.Discard(current)
	if err != nil {
		s.serverError(w, "discard the config draft", err)
		return
	}
	if !discarded {
		s.redirectChanges(w, r, staleDraftDiscardRefusal)
		return
	}
	s.audit(r, fmt.Sprintf("discarded pending config draft revision %d", current.Revision))
	s.redirectChanges(w, r, fmt.Sprintf(
		"Discarded pending config draft revision %d. No config file was written and BIRD was not touched.",
		current.Revision))
}

// pendingDraftForDiscard resolves the row the form may delete, writing the
// response and returning ok=false when there is nothing to discard.
func (s *Server) pendingDraftForDiscard(w http.ResponseWriter, r *http.Request) (configDraftLifecycle, configdraft.Draft, bool) {
	drafts, err := s.draftLifecycle()
	if err != nil {
		s.serverError(w, "read the config draft store", err)
		return nil, configdraft.Draft{}, false
	}
	if drafts == nil {
		s.redirectChanges(w, r, noPendingDraftMessage)
		return nil, configdraft.Draft{}, false
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil {
		s.serverError(w, "read the pending config draft", err)
		return nil, configdraft.Draft{}, false
	}
	if !ok {
		s.redirectChanges(w, r, noPendingDraftMessage)
		return nil, configdraft.Draft{}, false
	}
	if !draft.Pending() {
		s.redirectChanges(w, r, fmt.Sprintf(
			"Draft revision %d is applied and waits for a confirm or a rollback, so it was not discarded.",
			draft.Revision))
		return nil, configdraft.Draft{}, false
	}
	return drafts, draft, true
}

// configDraftViewMatches compares the posted view with the draft and files that
// stand now. An unreadable config must not block a reset that writes no file: the
// page built its token from the empty hash too, and a later readable state simply
// refuses that old token.
func (s *Server) configDraftViewMatches(shown string, draft configdraft.Draft) (bool, error) {
	filesHash := ""
	if source, err := s.readAdaptiveConfig(); err == nil {
		filesHash = source.current.LogicalHash
	} else {
		s.log.Debug("cannot hash the config files for the draft discard view", "error", err)
	}
	want, err := adaptiveDraftViewToken(draft, true, filesHash)
	if err != nil {
		return false, err
	}
	return shown == want, nil
}
