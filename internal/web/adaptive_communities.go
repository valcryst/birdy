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

const adaptiveCommunitiesPath = "/library/communities"

var errAdaptiveCommunityMissing = errors.New("adaptive community not found")

type adaptiveCommunityRow struct {
	Name  string
	Value string
	Where string
	// Pending changes; the community shown is still the one the files declare.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptiveCommunitiesView struct {
	Active      string
	ReadOnly    bool
	Flash       string
	Err         string
	Ownership   string
	CanEdit     bool
	Communities []adaptiveCommunityRow
	Pager       Pager
	Draft       *adaptiveDraftStatus
	DraftErr    string
	DraftView   string
}

type adaptiveCommunityFormView struct {
	Active         string
	ReadOnly       bool
	Flash          string
	IsNew          bool
	Name           string
	Where          string
	Value          string
	PendingRemoval bool
	// Err means the files cannot be read; Why leaves the page readable.
	Err       string
	Why       string
	CanSave   bool
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	staged    map[string]configmap.CommunityDraft
}

func (s *Server) handleAdaptiveCommunitiesList(w http.ResponseWriter, r *http.Request) {
	v := adaptiveCommunitiesView{Active: "library", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_communities.html", v)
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
	v.CanEdit = err == nil && adaptiveObjectRefusal(state, v.Draft, "community") == ""
	staged := stagedCommunities(held.Pending)
	var rows []adaptiveCommunityRow
	for _, community := range configmap.ProjectConfig(source.parsed).Communities {
		row := adaptiveCommunityRow{Name: community.Name, Value: community.Value.Value, Where: community.Span.String()}
		if change, changed := staged[community.Name]; changed {
			row.PendingEdit = true
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		rows = append(rows, row)
	}
	v.Communities = pageModelRows(r, rows, &v.Pager)
	render(w, s.log, "adaptive_communities.html", v)
}

func (s *Server) handleAdaptiveCommunityForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptiveCommunityForm(r.PathValue("name"))
	if errors.Is(err, errAdaptiveCommunityMissing) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.serverError(w, "read the adaptive community", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_community_form.html", v)
}

// handleAdaptiveCommunitySave stages the change as the pending draft; the config
// files and the model stay untouched.
func (s *Server) handleAdaptiveCommunitySave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the community page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveCommunitiesPath, remoteModelPeerPinChanged, true)
		return
	}
	v, err := s.adaptiveCommunityForm(r.PathValue("name"))
	if errors.Is(err, errAdaptiveCommunityMissing) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.serverError(w, "read the adaptive community", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_community_form.html", v)
		return
	}
	change, unchanged, valid := adaptiveCommunityChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_community_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptiveCommunitiesPath, "The form changed nothing on "+v.Name+"; nothing was saved.", false)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{Communities: []configmap.CommunityDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeCommunityDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveCommunityAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_community_form.html", v)
		return
	}
	s.flashRedirect(w, r, adaptiveCommunitiesPath, fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

// handleAdaptiveCommunityDelete stages the removal of one define; the updater
// refuses a name another statement still uses.
func (s *Server) handleAdaptiveCommunityDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the communities page")
	if !ok {
		return
	}
	defer finish()
	name := r.PathValue("name")
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptiveCommunitiesPath, "The removal of "+name+" was not staged: "+err.Error(), true)
		return
	}
	if _, found, problem := adaptiveCommunityByName(source, name); problem != "" {
		s.flashRedirect(w, r, adaptiveCommunitiesPath, problem, true)
		return
	} else if !found {
		http.NotFound(w, r)
		return
	}
	change := configmap.CommunityDraft{Name: name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{Communities: []configmap.CommunityDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeCommunityDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveCommunityAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptiveCommunitiesPath, "The removal of "+name+" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptiveCommunitiesPath, fmt.Sprintf("Staged the removal of %s (draft revision %d). "+
		"The config files and BIRD stay as they are until you apply it under Changes.", name, outcome.Revision), false)
}

func (s *Server) adaptiveCommunityForm(name string) (adaptiveCommunityFormView, error) {
	v := adaptiveCommunityFormView{Active: "library", ReadOnly: s.readOnly, IsNew: name == "", Name: name, Errs: map[string]string{}}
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
	v.staged = stagedCommunities(held.Pending)
	if !v.IsNew {
		community, found, problem := adaptiveCommunityByName(source, name)
		switch {
		case problem != "":
			v.Why = problem
		case !found:
			return v, errAdaptiveCommunityMissing
		default:
			v.Where = community.Span.String()
			v.Value = community.Value.Value
		}
		if change, changed := v.staged[name]; changed {
			v.PendingRemoval = change.Kind == configmap.ChangeDelete
			if change.Kind == configmap.ChangeUpdate {
				v.Value = change.Value
			}
		}
	}
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "community")
	}
	if v.Why == "" && v.PendingRemoval {
		v.Why = "A pending draft removes this community. Apply or discard that draft under Changes first."
	}
	v.CanSave = v.Why == ""
	return v, nil
}

// unchanged reports an edit that posts the tuple the form showed.
func adaptiveCommunityChangeFromForm(r *http.Request, v *adaptiveCommunityFormView) (change configmap.CommunityDraft, unchanged, valid bool) {
	shownValue := v.Value
	v.Value = strings.TrimSpace(r.FormValue("value"))
	if v.IsNew {
		v.Name = strings.TrimSpace(r.FormValue("name"))
		if problem := newCommunityNameProblem(v); problem != "" {
			v.Errs["name"] = problem
		}
	}
	if v.Value == "" {
		v.Errs["value"] = "Enter a community tuple, e.g. (65000, 666)."
	}
	if len(v.Errs) != 0 {
		return change, false, false
	}
	if v.IsNew {
		return configmap.CommunityDraft{Name: v.Name, Kind: configmap.ChangeCreate, Value: v.Value}, false, true
	}
	if v.Value == shownValue {
		return change, true, true
	}
	return configmap.CommunityDraft{Name: v.Name, Kind: configmap.ChangeUpdate, Value: v.Value}, false, true
}

// newCommunityNameProblem covers what the updater does not: the shape of the
// name, the words BIRD's command line takes, and a name the draft already
// changes. Names the files declare are the updater's to refuse.
func newCommunityNameProblem(v *adaptiveCommunityFormView) string {
	switch {
	case v.Name == "":
		return "A community needs a name."
	case !birdc.SymbolName(v.Name):
		return "A name is letters, digits and underscores, and does not start with a digit."
	}
	if _, staged := v.staged[v.Name]; staged {
		return "A pending draft already changes a community with this name."
	}
	return store.ControlKeywordError(v.Name)
}

// adaptiveCommunityByName finds one community in the projection. A name the
// config declares twice gets a sentence instead: a draft addresses a define by
// name, so the updater refuses it.
func adaptiveCommunityByName(source adaptiveConfig, name string) (community configmap.Community, found bool, problem string) {
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).Communities {
		if candidate.Name == name {
			community = candidate
			count++
		}
	}
	switch count {
	case 1:
		return community, true, ""
	case 0:
		return configmap.Community{}, false, ""
	}
	return configmap.Community{}, false, "The config declares " + name +
		" more than once, so no draft can address it. Nothing can be saved for this community."
}

func stagedCommunities(pending configmap.Draft) map[string]configmap.CommunityDraft {
	staged := make(map[string]configmap.CommunityDraft, len(pending.Communities))
	for _, community := range pending.Communities {
		staged[community.Name] = community
	}
	return staged
}

func mergeCommunityDraft(pending configmap.Draft, change configmap.CommunityDraft) configmap.Draft {
	merged := pending
	merged.Communities = mergeNamedDraft(pending.Communities, change,
		func(community configmap.CommunityDraft) string { return community.Name },
		func(staged, change configmap.CommunityDraft) configmap.CommunityDraft {
			// An update of a community the draft creates stays a create: the files
			// do not declare it yet.
			if staged.Kind == configmap.ChangeCreate && change.Kind == configmap.ChangeUpdate {
				change.Kind = configmap.ChangeCreate
			}
			return change
		})
	return merged
}

func adaptiveCommunityAudit(revision int64, change configmap.CommunityDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: community %s", revision, change.Name)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		message += " created"
	}
	return fmt.Sprintf("%s %s", message, change.Value)
}
