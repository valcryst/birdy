package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/valcryst/birdy-ng/internal/irr"
	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/store"
)

type asSetsView struct {
	remoteState

	Active   string        `json:"-"`
	ReadOnly bool          `json:"-"`
	Bgpq4    bool          `json:"bgpq4"` // whether the instance that built this view expands from the IRR
	Sets     []store.ASSet `json:"sets"`
	Pager    Pager         `json:"-"`
	InUse    map[int64]int `json:"inUse"` // set id -> policies filtering through it
	Flash    string        `json:"-"`
}

type asSetFormView struct {
	Active     string
	ReadOnly   bool
	Bgpq4      bool
	IsNew      bool
	Set        store.ASSet
	EntryText  string
	Errs       map[string]string
	Preview    string
	PreviewErr string
	// StoredName is the name the set is saved under. A form re-rendered after
	// a failed rename posts back to it, not to the name the operator typed.
	StoredName string
}

func (s *Server) buildASSetsView() (asSetsView, error) {
	sets, err := s.store.ListASSets()
	if err != nil {
		return asSetsView{}, fmt.Errorf("list AS sets: %w", err)
	}
	inUse := map[int64]int{}
	for _, as := range sets {
		n, err := s.store.ASSetUsage(as.ID)
		if err != nil {
			return asSetsView{}, fmt.Errorf("AS set usage: %w", err)
		}
		inUse[as.ID] = n
	}
	return asSetsView{Active: "library/as-sets", ReadOnly: s.readOnly, Bgpq4: s.bgpq4Bin != "", Sets: sets, InUse: inUse}, nil
}

func (s *Server) selectedASSetsView(r *http.Request) (asSetsView, error) {
	if selectedInstanceID(r) == 0 {
		return s.buildASSetsView()
	}
	v := asSetsView{Active: "library/as-sets", ReadOnly: true, remoteState: remoteState{Remote: true}}
	if err := s.remoteModelView(r, "as-sets", &v); err != nil {
		v.RemoteErr = "Could not read the remote AS sets: " + err.Error()
	}
	return v, nil
}

func (s *Server) handleASSetsList(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetsList(w, r)
		return
	}
	v, err := s.selectedASSetsView(r)
	if err != nil {
		s.serverError(w, "read the AS set page", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	v.Sets = pageModelRows(r, v.Sets, &v.Pager)
	render(w, s.log, "as_sets.html", v)
}

func (s *Server) apiModelASSets(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedASSetsView(r)
	if err != nil {
		s.serverError(w, "read the AS set model", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	writeJSON(w, v)
}

func (s *Server) handleASSetNew(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetForm(w, r)
		return
	}
	s.renderASSetForm(w, asSetFormView{Active: "library/as-sets", ReadOnly: s.readOnly, IsNew: true})
}

func (s *Server) handleASSetEdit(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetForm(w, r)
		return
	}
	as, ok := namedEntity(s, w, r, s.store.GetASSetByName, "AS set")
	if !ok {
		return
	}
	s.renderASSetForm(w, asSetFormView{
		Active: "library/as-sets", ReadOnly: s.readOnly, Set: as,
		EntryText: store.FormatASNRanges(as.Entries),
	})
}

// handleASSetRefresh re-expands one set from its AS-SET right now, so an
// operator does not have to wait for the timer (or open the form) after a
// customer adds a downstream. Like the timer, it updates the model only.
func (s *Server) handleASSetRefresh(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetRefresh(w, r)
		return
	}
	as, ok := namedEntity(s, w, r, s.store.GetASSetByName, "AS set")
	if !ok {
		return
	}
	if as.Source == "" {
		s.flashRedirect(w, r, "/library/as-sets", as.Name+" has no IRR AS-SET to expand.", false)
		return
	}
	client := irr.New(s.bgpq4Bin)
	if !client.Available() {
		s.flashRedirect(w, r, "/library/as-sets", "bgpq4 is not installed on the router, so "+as.Source+" cannot be expanded.", false)
		return
	}
	msg := s.refreshOneASSet(r.Context(), client, as)
	// Who asked, whatever came of it: when the members did change, the
	// irr_refresh event refreshOneASSet records says by how much, but carries no
	// actor (the timer writes the same one).
	s.audit(r, "refreshed AS set "+as.Name+" from "+as.Source)
	s.flashRedirect(w, r, "/library/as-sets", msg, false)
}

func (s *Server) handleASSetSave(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetSave(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	isNew := r.PathValue("name") == ""
	entryText := r.FormValue("entries")

	as := store.ASSet{
		Name:        r.FormValue("name"),
		Description: strings.TrimSpace(r.FormValue("description")),
		Source:      strings.TrimSpace(r.FormValue("source")),
		AutoRefresh: r.FormValue("autoRefresh") == "on",
	}
	entries, entryErrs := store.ParseASNRanges(entryText)
	as.Entries = entries

	if !isNew {
		existing, ok := namedEntity(s, w, r, s.store.GetASSetByName, "AS set")
		if !ok {
			return
		}
		as.ID = existing.ID
	}

	errs := as.Validate()
	keepStoredName(errs, r.PathValue("name"), as.Name)
	if err := s.refuseTemplateName(as.Name, errs); err != nil {
		s.serverError(w, "check name", err)
		return
	}
	for k, v := range entryErrs {
		errs[k] = v
	}

	if len(errs) == 0 {
		var err error
		if isNew {
			_, err = s.store.CreateASSet(as)
		} else {
			err = s.store.UpdateASSet(as)
		}
		if err != nil {
			if isUniqueViolation(err) {
				errs["name"] = "An AS set with this name already exists."
			} else {
				s.serverError(w, "save AS set", err)
				return
			}
		}
	}
	if len(errs) == 0 {
		s.audit(r, fmt.Sprintf("%s AS set %s (%d entries)", savedVerb(isNew), as.Name, len(as.Entries)))
		s.flashRedirect(w, r, "/library/as-sets", "Saved "+as.Name, false)
		return
	}
	s.renderASSetForm(w, asSetFormView{
		Active: "library/as-sets", ReadOnly: s.readOnly, IsNew: isNew, StoredName: r.PathValue("name"),
		Set: as, EntryText: entryText, Errs: errs,
	})
}

func (s *Server) handleASSetDelete(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveASSetDelete(w, r)
		return
	}
	as, ok := namedEntity(s, w, r, s.store.GetASSetByName, "AS set")
	if !ok {
		return
	}
	if err := s.store.DeleteASSet(as.ID); err != nil {
		s.flashRedirect(w, r, "/library/as-sets", "Could not delete "+as.Name+": "+err.Error(), false)
		return
	}
	s.audit(r, "deleted AS set "+as.Name)
	s.flashRedirect(w, r, "/library/as-sets", "Deleted "+as.Name, false)
}

func (s *Server) renderASSetForm(w http.ResponseWriter, v asSetFormView) {
	v.Bgpq4 = s.bgpq4Bin != ""
	v.Preview, v.PreviewErr = previewASSet(v.Set)
	render(w, s.log, "as_set_form.html", v)
}

func previewASSet(as store.ASSet) (string, string) {
	probe := as
	if errs := probe.Validate(); len(errs) > 0 {
		return "", "Fix the errors above to see the generated BIRD code."
	}
	full, err := birdconf.Config(birdconf.Input{
		RouterID: "0.0.0.1", LocalASN: 65000, ASSets: []store.ASSet{probe},
	})
	if err != nil {
		return "", err.Error()
	}
	return asSetSection(full, probe.Name), ""
}

func asSetSection(cfg, name string) string {
	start := strings.Index(cfg, "define "+name+" = [")
	if start < 0 {
		return ""
	}
	// Walk back over the comment lines birdy writes above the define.
	if i := strings.LastIndex(cfg[:start], "\n\n"); i >= 0 {
		start = i + 2
	}
	end := strings.Index(cfg[start:], "];")
	if end < 0 {
		return strings.TrimRight(cfg[start:], "\n")
	}
	return cfg[start : start+end+2]
}
