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

const adaptivePrefixSetsPath = "/library/prefix-sets"

// errAdaptivePrefixSetMissing is a name the config files do not declare as a prefix
// set; the page answers 404 like it does for a name the model does not hold.
var errAdaptivePrefixSetMissing = errors.New("adaptive prefix set not found")

type adaptivePrefixSetRow struct {
	Name    string
	Where   string
	Entries int
	// PendingEdit and PendingRemoval mark what a pending draft stages; the files
	// still declare the set as it stands.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptivePrefixSetsView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Sets      []adaptivePrefixSetRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

type adaptivePrefixSetFormView struct {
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

func (s *Server) handleAdaptivePrefixSetsList(w http.ResponseWriter, r *http.Request) {
	v := adaptivePrefixSetsView{Active: "library", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_prefix_sets.html", v)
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
	v.CanEdit = err == nil && adaptiveObjectRefusal(state, v.Draft, "prefix set") == ""
	staged := stagedSetDrafts(held.Pending.PrefixSets)
	var rows []adaptivePrefixSetRow
	for _, set := range configmap.ProjectConfig(source.parsed).PrefixSets {
		row := adaptivePrefixSetRow{Name: set.Name, Where: set.Span.String(), Entries: len(set.Entries)}
		if change, changed := staged[set.Name]; changed {
			row.PendingEdit = true
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		rows = append(rows, row)
	}
	v.Sets = pageModelRows(r, rows, &v.Pager)
	render(w, s.log, "adaptive_prefix_sets.html", v)
}

func (s *Server) handleAdaptivePrefixSetForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptivePrefixSetForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptivePrefixSetMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive prefix set", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_prefix_set_form.html", v)
}

// handleAdaptivePrefixSetSave stages a new or changed prefix set as the pending
// draft. It writes no config file and no model row.
func (s *Server) handleAdaptivePrefixSetSave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the prefix set page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptivePrefixSetsPath, remoteModelPeerPinChanged, true)
		return
	}
	stored := r.PathValue("name")
	v, err := s.adaptivePrefixSetForm(stored)
	switch {
	case errors.Is(err, errAdaptivePrefixSetMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive prefix set", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_prefix_set_form.html", v)
		return
	}
	change, unchanged, valid := adaptivePrefixSetChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_prefix_set_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptivePrefixSetsPath, "The form changed nothing on "+v.Name+"; nothing was saved.", false)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{PrefixSets: []configmap.SetDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergePrefixSetDraft(pending, change) },
		shown, func(revision int64) string { return adaptivePrefixSetAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_prefix_set_form.html", v)
		return
	}
	s.flashRedirect(w, r, adaptivePrefixSetsPath, fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

// handleAdaptivePrefixSetDelete stages the removal of one define. The updater
// refuses a name another statement still uses, since BIRD would stop parsing.
func (s *Server) handleAdaptivePrefixSetDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the prefix sets page")
	if !ok {
		return
	}
	defer finish()
	name := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptivePrefixSetsPath, "The removal of "+name+" was not staged: "+err.Error(), true)
		return
	}
	if _, found, problem := adaptivePrefixSetByName(source, name); problem != "" {
		s.flashRedirect(w, r, adaptivePrefixSetsPath, problem, true)
		return
	} else if !found {
		http.NotFound(w, r)
		return
	}
	change := configmap.SetDraft{Name: name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{PrefixSets: []configmap.SetDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergePrefixSetDraft(pending, change) },
		shown, func(revision int64) string { return adaptivePrefixSetAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptivePrefixSetsPath, "The removal of "+name+" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptivePrefixSetsPath, fmt.Sprintf("Staged the removal of %s (draft revision %d). "+
		"The config files and BIRD stay as they are until you apply it under Changes.", name, outcome.Revision), false)
}

func (s *Server) handleAdaptivePrefixSetToggle(w http.ResponseWriter, r *http.Request) {
	s.flashRedirect(w, r, adaptivePrefixSetsPath, "A define has no disabled state in the config files. "+
		"Remove the prefix set instead, or edit its entries.", true)
}

// adaptivePrefixSetForm reads the files once and builds the page of one set; an
// empty name is the create form.
func (s *Server) adaptivePrefixSetForm(name string) (adaptivePrefixSetFormView, error) {
	v := adaptivePrefixSetFormView{Active: "library", ReadOnly: s.readOnly, IsNew: name == "", Name: name, Errs: map[string]string{}}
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
	v.staged = stagedSetDrafts(held.Pending.PrefixSets)
	if !v.IsNew {
		set, found, problem := adaptivePrefixSetByName(source, name)
		switch {
		case problem != "":
			v.Why = problem
		case !found:
			return v, errAdaptivePrefixSetMissing
		default:
			v.Where = set.Span.String()
			v.Entries = joinEntryLines(entryValues(set.Entries))
		}
		if change, staged := v.staged[name]; staged {
			v.PendingRemoval = change.Kind == configmap.ChangeDelete
			if change.Kind == configmap.ChangeUpdate {
				v.Entries = joinEntryLines(change.Entries)
			}
		}
	}
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "prefix set")
	}
	if v.Why == "" && v.PendingRemoval {
		v.Why = "A pending draft removes this prefix set. Apply or discard that draft under Changes first."
	}
	v.CanSave = v.Why == ""
	return v, nil
}

// adaptivePrefixSetChangeFromForm reads the posted fields into the change to stage.
// unchanged is true when an edit posts the entries the form showed.
func adaptivePrefixSetChangeFromForm(r *http.Request, v *adaptivePrefixSetFormView) (change configmap.SetDraft, unchanged, valid bool) {
	shownEntries := entryLines(v.Entries)
	v.Entries = r.FormValue("entries")
	entries := entryLines(v.Entries)
	if v.IsNew {
		v.Name = strings.TrimSpace(r.FormValue("name"))
		if problem := newPrefixSetNameProblem(v); problem != "" {
			v.Errs["name"] = problem
		}
	}
	if len(entries) == 0 {
		v.Errs["entries"] = "Add at least one prefix."
	}
	if len(v.Errs) != 0 {
		return change, false, false
	}
	change, unchanged = setDraftFromForm(v.Name, v.IsNew, entries, shownEntries)
	return change, unchanged, true
}

// newPrefixSetNameProblem checks what the updater does not: the shape of the name,
// the words BIRD's command line takes, and a name the draft already changes. Names
// the files declare are the updater's to refuse.
func newPrefixSetNameProblem(v *adaptivePrefixSetFormView) string {
	switch {
	case v.Name == "":
		return "A prefix set needs a name."
	case !birdc.SymbolName(v.Name):
		return "A name is letters, digits and underscores, and does not start with a digit."
	case len(v.Name) > store.MaxPrefixSetNameLen:
		return fmt.Sprintf("A name is at most %d characters.", store.MaxPrefixSetNameLen)
	}
	if _, staged := v.staged[v.Name]; staged {
		return "A pending draft already changes a prefix set with this name."
	}
	return store.ControlKeywordError(v.Name)
}

// adaptivePrefixSetByName finds one set in the projection. A name the config
// declares twice gets a sentence instead: a draft addresses a define by name, so the
// updater refuses it and the page says so first.
func adaptivePrefixSetByName(source adaptiveConfig, name string) (set configmap.PrefixSet, found bool, problem string) {
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).PrefixSets {
		if candidate.Name == name {
			set = candidate
			count++
		}
	}
	switch count {
	case 1:
		return set, true, ""
	case 0:
		return configmap.PrefixSet{}, false, ""
	}
	return configmap.PrefixSet{}, false, "The config declares " + name +
		" more than once, so no draft can address it. Nothing can be saved for this prefix set."
}

func adaptivePrefixSetAudit(revision int64, change configmap.SetDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: prefix set %s", revision, change.Name)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		message += " created"
	}
	return fmt.Sprintf("%s (%d entries)", message, len(change.Entries))
}

func entryValues(entries []configmap.SetEntry) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Value)
	}
	return out
}

func joinEntryLines(entries []string) string {
	return strings.Join(entries, "\n")
}

// entryLines reads one entry per line. Blank lines and "#" lines are notes the
// operator pasted along, as in the native form; they never reach the config.
func entryLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}
