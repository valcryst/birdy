package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptiveASSetsPath = "/library/as-sets"

// errAdaptiveASSetMissing is a name the config files do not declare as an AS set;
// the page answers 404 like it does for a name the model does not hold.
var errAdaptiveASSetMissing = errors.New("adaptive AS set not found")

type adaptiveASSetRow struct {
	Name    string
	Where   string
	Members int
	// PendingEdit and PendingRemoval mark what a pending draft stages; the files
	// still declare the set as it stands.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptiveASSetsView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Sets      []adaptiveASSetRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

type adaptiveASSetFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	IsNew    bool
	Name     string
	Where    string
	// Entries is the textarea: what the form showed, or what the refused save posted.
	Entries        string
	PendingRemoval bool
	// Err stops the form because the files cannot be read; Why is a refusal that
	// leaves the page readable.
	Err       string
	Why       string
	CanSave   bool
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	// staged is what the pending draft already does to a set, keyed by name; the
	// template has no use for it.
	staged map[string]configmap.SetDraft
}

func (s *Server) handleAdaptiveASSetsList(w http.ResponseWriter, r *http.Request) {
	v := adaptiveASSetsView{Active: "library", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_as_sets.html", v)
		return
	}
	state := adaptiveAuthorship(source)
	v.Ownership = state.String()
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.DraftErr = err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.CanEdit = err == nil && adaptiveObjectRefusal(state, v.Draft, "AS set") == ""
	staged := stagedSetDrafts(held.Pending.ASSets)
	var rows []adaptiveASSetRow
	for _, set := range configmap.ProjectConfig(source.parsed).ASSets {
		row := adaptiveASSetRow{Name: set.Name, Where: set.Span.String(), Members: len(set.Entries)}
		if change, changed := staged[set.Name]; changed {
			row.PendingEdit = true
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		rows = append(rows, row)
	}
	v.Sets = pageModelRows(r, rows, &v.Pager)
	render(w, s.log, "adaptive_as_sets.html", v)
}

func (s *Server) handleAdaptiveASSetForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptiveASSetForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptiveASSetMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive AS set", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_as_set_form.html", v)
}

// handleAdaptiveASSetSave stages a new or changed AS set as the pending draft. It
// writes no config file and no model row.
func (s *Server) handleAdaptiveASSetSave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the AS set page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveASSetsPath, remoteModelPeerPinChanged, true)
		return
	}
	v, err := s.adaptiveASSetForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptiveASSetMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive AS set", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_as_set_form.html", v)
		return
	}
	change, unchanged, valid := adaptiveASSetChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_as_set_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptiveASSetsPath, "The form changed nothing on "+v.Name+"; nothing was saved.", false)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{ASSets: []configmap.SetDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeASSetDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveASSetAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.renderASSetSaveRefusal(w, v, outcome)
		return
	}
	s.flashRedirect(w, r, adaptiveASSetsPath, fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

// renderASSetSaveRefusal shows the form again with what stopped the save: a refused
// save still leaves the members the operator entered worth keeping on screen.
func (s *Server) renderASSetSaveRefusal(w http.ResponseWriter, v adaptiveASSetFormView, outcome adaptiveSaveOutcome) {
	v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
	v.CanSave = v.Err == "" && v.Why == ""
	render(w, s.log, "adaptive_as_set_form.html", v)
}

// handleAdaptiveASSetDelete stages the removal of one define. The updater refuses a
// name another statement still uses, since BIRD would stop parsing.
func (s *Server) handleAdaptiveASSetDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the AS sets page")
	if !ok {
		return
	}
	defer finish()
	name := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptiveASSetsPath, "The removal of "+name+" was not staged: "+err.Error(), true)
		return
	}
	if _, found, problem := adaptiveASSetByName(source, name); problem != "" {
		s.flashRedirect(w, r, adaptiveASSetsPath, problem, true)
		return
	} else if !found {
		http.NotFound(w, r)
		return
	}
	change := configmap.SetDraft{Name: name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{ASSets: []configmap.SetDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeASSetDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveASSetAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptiveASSetsPath, "The removal of "+name+" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptiveASSetsPath, fmt.Sprintf("Staged the removal of %s (draft revision %d). "+
		"The config files and BIRD stay as they are until you apply it under Changes.", name, outcome.Revision), false)
}

// handleAdaptiveASSetRefresh answers the native expansion from the IRR. In adaptive
// mode the members stand in the operator's file, not in a model row, so there is no
// AS-SET to expand from and nothing the native refresh could update.
func (s *Server) handleAdaptiveASSetRefresh(w http.ResponseWriter, r *http.Request) {
	s.flashRedirect(w, r, adaptiveASSetsPath, "An AS set in your config files carries its members itself; birdy has no "+
		"IRR source to expand in adaptive mode. Edit the members instead.", true)
}

// adaptiveASSetForm reads the files once and builds the page of one set; an empty
// name is the create form.
func (s *Server) adaptiveASSetForm(name string) (adaptiveASSetFormView, error) {
	v := adaptiveASSetFormView{Active: "library", ReadOnly: s.readOnly, IsNew: name == "", Name: name, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.staged = stagedSetDrafts(held.Pending.ASSets)
	if !v.IsNew {
		if err := fillASSetFormSet(&v, source); err != nil {
			return v, err
		}
	}
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "AS set")
	}
	if v.Why == "" && v.PendingRemoval {
		v.Why = "A pending draft removes this AS set. Apply or discard that draft under Changes first."
	}
	v.CanSave = v.Why == ""
	return v, nil
}

// fillASSetFormSet shows the set the name declares and what the pending draft
// already stages for it. A name the files do not declare comes back as
// errAdaptiveASSetMissing, so the page answers 404 rather than offering a save the
// updater would refuse.
func fillASSetFormSet(v *adaptiveASSetFormView, source adaptiveConfig) error {
	set, found, problem := adaptiveASSetByName(source, v.Name)
	switch {
	case problem != "":
		v.Why = problem
	case !found:
		return errAdaptiveASSetMissing
	default:
		v.Where = set.Span.String()
		v.Entries = joinEntryLines(entryValues(set.Entries))
	}
	if change, staged := v.staged[v.Name]; staged {
		v.PendingRemoval = change.Kind == configmap.ChangeDelete
		if change.Kind == configmap.ChangeUpdate {
			v.Entries = joinEntryLines(change.Entries)
		}
	}
	return nil
}

// adaptiveASSetChangeFromForm reads the posted fields into the change to stage.
// unchanged is true when an edit posts the entries the form showed.
func adaptiveASSetChangeFromForm(r *http.Request, v *adaptiveASSetFormView) (change configmap.SetDraft, unchanged, valid bool) {
	shownEntries := entryLines(v.Entries)
	v.Entries = r.FormValue("entries")
	entries := entryLines(v.Entries)
	if v.IsNew {
		v.Name = strings.TrimSpace(r.FormValue("name"))
		if problem := newASSetNameProblem(v); problem != "" {
			v.Errs["name"] = problem
		}
	}
	if len(entries) == 0 {
		v.Errs["entries"] = "Add at least one AS number."
	}
	if len(v.Errs) != 0 {
		return change, false, false
	}
	change, unchanged = setDraftFromForm(v.Name, v.IsNew, entries, shownEntries)
	return change, unchanged, true
}

// newASSetNameProblem checks what the updater does not: the shape of the name, the
// words BIRD's command line takes, and a name the draft already changes. Names the
// files declare are the updater's to refuse, and a name longer than a BIRD symbol is
// `bird -p`'s at apply: an AS set derives no longer name birdy would have to fit.
func newASSetNameProblem(v *adaptiveASSetFormView) string {
	switch {
	case v.Name == "":
		return "An AS set needs a name."
	case !birdc.SymbolName(v.Name):
		return "A name is letters, digits and underscores, and does not start with a digit."
	}
	if _, staged := v.staged[v.Name]; staged {
		return "A pending draft already changes an AS set with this name."
	}
	return store.ControlKeywordError(v.Name)
}

// adaptiveASSetByName finds one set in the projection. A name the config declares
// twice gets a sentence instead: a draft addresses a define by name, so the updater
// refuses it and the page says so first.
func adaptiveASSetByName(source adaptiveConfig, name string) (set configmap.ASSet, found bool, problem string) {
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).ASSets {
		if candidate.Name == name {
			set = candidate
			count++
		}
	}
	switch count {
	case 1:
		return set, true, ""
	case 0:
		return configmap.ASSet{}, false, ""
	}
	return configmap.ASSet{}, false, "The config declares " + name +
		" more than once, so no draft can address it. Nothing can be saved for this AS set."
}

func adaptiveASSetAudit(revision int64, change configmap.SetDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: AS set %s", revision, change.Name)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		message += " created"
	}
	return fmt.Sprintf("%s (%d members)", message, len(change.Entries))
}
