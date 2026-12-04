package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// handleAdaptivePeerDelete stages one block's removal as the pending draft: it writes
// no config file and sends no command, only an apply under Changes deletes the block,
// and the include file keeps its place even when the block was its only statement.
func (s *Server) handleAdaptivePeerDelete(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	release, ok := s.lockConfigOperation(w, r)
	if !ok {
		return
	}
	defer release()
	if adaptive, modeRead := s.adaptiveConfigMode(w); !modeRead {
		return
	} else if !adaptive {
		http.Error(w, "The config mode changed. Reload the peers page.", http.StatusConflict)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	shown, valid := adaptiveShownView(r)
	if !valid {
		http.Error(w, "The form does not name the draft view it was loaded with. Reload the peers page.", http.StatusBadRequest)
		return
	}
	name := r.PathValue("name")
	outcome, err := s.saveAdaptivePeerChange(r, configmap.PeerDraft{Name: name, Kind: configmap.ChangeDelete}, &shown)
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, "/peers", adaptivePeerDeleteRefusal(name, outcome), true)
		return
	}
	s.flashRedirect(w, r, "/peers", fmt.Sprintf("Staged the removal of %s (draft revision %d). "+
		"The config files and BIRD stay as they are until you apply it under Changes, and the include "+
		"file keeps its place even when the block was its only one.", name, outcome.Revision), false)
}

// A removal has no form to render a refusal into, so the outcome becomes the one
// sentence the overview can flash.
func adaptivePeerDeleteRefusal(name string, outcome adaptiveSaveOutcome) string {
	switch {
	case outcome.Err != "":
		return "The removal of " + name + " was not staged: " + outcome.Err
	case outcome.Why != "":
		return outcome.Why
	}
	return "The config updater refuses the removal of " + name + ": " + strings.Join(outcome.Blockers, "; ")
}
