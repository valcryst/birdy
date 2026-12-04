package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerCloneView is the form that stages a copy of one protocol bgp block: the
// name and neighbor address the copy takes, and the block it is cut from. Neither the
// source's statements nor its secret enter the page.
type adaptivePeerCloneView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// Err stops the form: the files could not be read.
	Err string
	// Why explains why no draft can be written at all, in one sentence.
	Why string
	// CanSave reports whether the files allow a draft at all.
	CanSave  bool
	Source   string
	Where    string
	Template string
	// Submitted values, so a refused save re-renders the form instead of emptying it.
	Name     string
	Neighbor string
	Errs     map[string]string
	// Blockers are the updater's refusals, one literal each.
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
}

// handleAdaptivePeerClone renders the form that stages a copy of one protocol bgp
// block. It reads the files and nothing else: no statement of the copied block, no
// secret in it, no write.
func (s *Server) handleAdaptivePeerClone(w http.ResponseWriter, r *http.Request) {
	if !s.adaptivePeerClonePage(w, r) {
		return
	}
	v, err := s.adaptivePeerCloneForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptivePeerMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive peer", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_peer_clone.html", v)
}

// handleAdaptivePeerCloneSave stages the submitted copy as the instance's pending
// draft. It writes no config file and no model row: the copy becomes a block when an
// apply under Changes writes the draft.
func (s *Server) handleAdaptivePeerCloneSave(w http.ResponseWriter, r *http.Request) {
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
	s.saveAdaptivePeerClone(w, r, shown)
}

// adaptivePeerClonePage reports whether this request may render the clone form. Native
// mode clones a model peer from its own form, so the block copy answers with the
// sentence that says which clone action to use.
func (s *Server) adaptivePeerClonePage(w http.ResponseWriter, r *http.Request) bool {
	adaptive, ok := s.adaptiveConfigMode(w)
	if !ok {
		return false
	}
	if adaptive {
		return true
	}
	s.flashRedirect(w, r, "/peers", "Cloning a block of the config files is adaptive mode's action."+
		" Native mode clones a model peer; use the clone action in the peer list.", true)
	return false
}

// saveAdaptivePeerClone stages the copy and fills the form when the updater refuses the
// block. The copy's placement is the updater's: the file the source block stands in.
func (s *Server) saveAdaptivePeerClone(w http.ResponseWriter, r *http.Request, shown string) {
	source := r.PathValue("name")
	v, err := s.adaptivePeerCloneForm(source)
	switch {
	case errors.Is(err, errAdaptivePeerMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive peer", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_peer_clone.html", v)
		return
	}
	change, valid := adaptivePeerCloneChangeFromForm(&v, r)
	if !valid {
		render(w, s.log, "adaptive_peer_clone.html", v)
		return
	}
	outcome, err := s.saveAdaptivePeerChange(r, change, &shown)
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_peer_clone.html", v)
		return
	}
	s.flashRedirect(w, r, "/peers", fmt.Sprintf(
		"Staged a clone of %s as %s (draft revision %d). Review it under Changes and apply it there.",
		source, change.Name, outcome.Revision), false)
}

// adaptivePeerCloneForm reads the files once and builds the clone form. A block the
// files do not declare is errAdaptivePeerMissing; everything else that stops a clone is
// a sentence on the page, so the form still shows what it read.
func (s *Server) adaptivePeerCloneForm(source string) (adaptivePeerCloneView, error) {
	v := adaptivePeerCloneView{Active: "peers", ReadOnly: s.readOnly, Source: source, Errs: map[string]string{}}
	files, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	peer, found, problem := adaptivePeerByName(files, source)
	switch {
	case problem != "":
		v.Why = problem
		return v, nil
	case !found:
		return v, errAdaptivePeerMissing
	}
	v.Where = peer.Span.String()
	v.Template = peer.Template
	state := adaptiveAuthorship(files)
	status, _, ok, err := s.adaptiveStoredDraft(files)
	switch {
	case err != nil:
		v.Why = "The pending config draft cannot be read: " + err.Error()
	case ok:
		v.Draft = &status
	}
	v.DraftView = status.ViewToken
	if v.Why == "" {
		v.Why = adaptivePeerRefusal(state, v.Draft)
	}
	v.CanSave = v.Why == ""
	return v, nil
}

// adaptivePeerCloneChangeFromForm reads the two values a copy takes, keeping the
// submitted values on the view. The shape checks give a precise message beside the
// field; the updater still has the last word on the name, the address and whether the
// source block can be copied at all.
func adaptivePeerCloneChangeFromForm(v *adaptivePeerCloneView, r *http.Request) (configmap.PeerDraft, bool) {
	v.Name = strings.TrimSpace(r.FormValue("name"))
	v.Neighbor = strings.TrimSpace(r.FormValue("neighbor"))
	if v.Name == "" {
		v.Errs["name"] = "A clone needs a name for the new block."
	}
	neighbor := adaptivePeerNeighborInput(v.Neighbor, v.Errs)
	if len(v.Errs) != 0 {
		return configmap.PeerDraft{}, false
	}
	return configmap.ClonePeerDraft(configmap.PeerCloneRequest{
		Source: v.Source, Name: v.Name, Neighbor: *neighbor,
	}), true
}
