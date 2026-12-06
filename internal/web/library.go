package web

import (
	"fmt"
	"net/http"
	"strings"

	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/store"
)

type prefixSetsView struct {
	remoteState

	Active   string            `json:"-"`
	ReadOnly bool              `json:"-"`
	Sets     []store.PrefixSet `json:"sets"`
	InUse    map[int64]int     `json:"inUse"` // set id -> number of peers announcing it
	Pager    Pager             `json:"-"`
	Flash    string            `json:"-"`
}

type prefixSetFormView struct {
	Active     string
	ReadOnly   bool
	IsNew      bool
	Set        store.PrefixSet
	Errs       map[string]string
	Preview    string
	PreviewErr string
	Bgpq4      bool // whether IRR expansion is enabled
	// StoredName is the name the set is saved under. A form re-rendered after
	// a failed rename posts back to it, not to the name the operator typed.
	StoredName string
}

// The bogon lists stay out: they are router settings, not library objects.
func (s *Server) buildPrefixSetsView() (prefixSetsView, error) {
	sets, err := s.store.ListSelectablePrefixSets()
	if err != nil {
		return prefixSetsView{}, fmt.Errorf("list prefix sets: %w", err)
	}
	inUse := map[int64]int{}
	for _, ps := range sets {
		n, err := s.store.PrefixSetUsage(ps.ID)
		if err != nil {
			return prefixSetsView{}, fmt.Errorf("prefix set usage: %w", err)
		}
		inUse[ps.ID] = n
	}
	return prefixSetsView{Active: "library/prefix-sets", ReadOnly: s.readOnly, Sets: sets, InUse: inUse}, nil
}

func (s *Server) selectedPrefixSetsView(r *http.Request) (prefixSetsView, error) {
	if selectedInstanceID(r) == 0 {
		return s.buildPrefixSetsView()
	}
	v := prefixSetsView{Active: "library/prefix-sets", ReadOnly: true, remoteState: remoteState{Remote: true}}
	if err := s.remoteModelView(r, "prefix-sets", &v); err != nil {
		v.RemoteErr = "Could not read the remote prefix sets: " + err.Error()
	}
	return v, nil
}

func (s *Server) handlePrefixSetsList(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetsList(w, r)
		return
	}
	v, err := s.selectedPrefixSetsView(r)
	if err != nil {
		s.serverError(w, "read the prefix set page", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	v.Sets = pageModelRows(r, v.Sets, &v.Pager)
	render(w, s.log, "prefix_sets.html", v)
}

func (s *Server) apiModelPrefixSets(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedPrefixSetsView(r)
	if err != nil {
		s.serverError(w, "read the prefix set model", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	writeJSON(w, v)
}

func (s *Server) handlePrefixSetNew(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetForm(w, r)
		return
	}
	s.renderPrefixSetForm(w, prefixSetFormView{
		Active: "library/prefix-sets", ReadOnly: s.readOnly, IsNew: true,
		Set: store.PrefixSet{Family: store.FamilyV4, OriginateAction: store.OriginateBlackhole},
	})
}

func (s *Server) handlePrefixSetEdit(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetForm(w, r)
		return
	}
	ps, ok := namedEntity(s, w, r, s.store.GetPrefixSetByName, "prefix set")
	if !ok {
		return
	}
	s.renderPrefixSetForm(w, prefixSetFormView{Active: "library/prefix-sets", ReadOnly: s.readOnly, Set: ps})
}

// prefixSetFromForm parses the textarea of prefixes. One entry per line, with
// an optional BIRD pattern suffix glued to the prefix ("10.0.0.0/8+"). Blank
// lines and # comments are ignored so a list can be pasted in with notes.
func prefixSetFromForm(r *http.Request) store.PrefixSet {
	ps := store.PrefixSet{
		Name:            r.FormValue("name"),
		Description:     strings.TrimSpace(r.FormValue("description")),
		Family:          r.FormValue("family"),
		Originate:       r.FormValue("originate") == "on",
		OriginateAction: r.FormValue("originateAction"),
		Source:          strings.TrimSpace(r.FormValue("source")),
		AutoRefresh:     r.FormValue("autoRefresh") == "on",
	}
	for line := range strings.Lines(r.FormValue("entries")) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		prefix, modifier := splitPattern(line)
		ps.Entries = append(ps.Entries, store.PrefixEntry{Prefix: prefix, Modifier: modifier})
	}
	return ps
}

// splitPattern separates "10.0.0.0/8{16,24}" into prefix and modifier. The
// modifier is whatever follows the prefix; validation decides if it is legal.
func splitPattern(s string) (prefix, modifier string) {
	if i := strings.IndexAny(s, "+-{"); i >= 0 {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i:])
	}
	return s, ""
}

func (s *Server) handlePrefixSetSave(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetSave(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	isNew := r.PathValue("name") == ""
	ps := prefixSetFromForm(r)

	if !isNew {
		existing, ok := namedEntity(s, w, r, s.store.GetPrefixSetByName, "prefix set")
		if !ok {
			return
		}
		ps.ID = existing.ID
		ps.Builtin = existing.Builtin
		ps.System = existing.System
		if ps.System {
			// Generated filters name this set; only its contents may change.
			ps.Name, ps.Family, ps.Originate = existing.Name, existing.Family, false
		}
	}

	errs := ps.Validate()
	keepStoredName(errs, r.PathValue("name"), ps.Name)
	if err := s.refuseTemplateName(ps.Name, errs); err != nil {
		s.serverError(w, "check name", err)
		return
	}
	if len(errs) == 0 {
		var err error
		if isNew {
			_, err = s.store.CreatePrefixSet(ps)
		} else {
			err = s.store.UpdatePrefixSet(ps)
		}
		if err != nil {
			if isUniqueViolation(err) {
				errs["name"] = "A prefix set with this name already exists."
			} else {
				s.serverError(w, "save prefix set", err)
				return
			}
		}
	}
	if len(errs) == 0 {
		s.audit(r, fmt.Sprintf("%s prefix set %s (%d entries)", savedVerb(isNew), ps.Name, len(ps.Entries)))
		s.flashRedirect(w, r, "/library/prefix-sets", "Saved "+ps.Name, false)
		return
	}
	s.renderPrefixSetForm(w, prefixSetFormView{Active: "library/prefix-sets", ReadOnly: s.readOnly, IsNew: isNew, StoredName: r.PathValue("name"), Set: ps, Errs: errs})
}

func (s *Server) handlePrefixSetDelete(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetDelete(w, r)
		return
	}
	ps, ok := namedEntity(s, w, r, s.store.GetPrefixSetByName, "prefix set")
	if !ok {
		return
	}
	if err := s.store.DeletePrefixSet(ps.ID); err != nil {
		// Expected failures: still referenced by a policy, or a system set.
		// Both are the user's to resolve, not a server fault.
		s.flashRedirect(w, r, "/library/prefix-sets", "Could not delete "+ps.Name+": "+err.Error(), false)
		return
	}
	s.audit(r, "deleted prefix set "+ps.Name)
	s.flashRedirect(w, r, "/library/prefix-sets", "Deleted "+ps.Name, false)
}

// handlePrefixSetToggle switches a prefix set off (or back on) from the list, the
// way a peer can be. It changes the model, not the router: a disabled set stops
// rendering its define and originator on the next apply. A filter that still
// names a disabled set will then fail `bird -p` at apply time, so the operator is
// told to clear the reference first — nothing reaches the router until it parses.
func (s *Server) handlePrefixSetToggle(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptivePrefixSetToggle(w, r)
		return
	}
	ps, ok := namedEntity(s, w, r, s.store.GetPrefixSetByName, "prefix set")
	if !ok {
		return
	}
	if ps.System {
		s.flashRedirect(w, r, "/library/prefix-sets", ps.Name+" is a system set and cannot be disabled.", false)
		return
	}
	if err := s.store.SetPrefixSetDisabled(ps.ID, !ps.Disabled); err != nil {
		s.serverError(w, "toggle prefix set", err)
		return
	}
	verb := "Disabled"
	if ps.Disabled {
		verb = "Enabled"
	}
	s.audit(r, strings.ToLower(verb)+" prefix set "+ps.Name)
	s.flashRedirect(w, r, "/library/prefix-sets", verb+" "+ps.Name+". Review it under Changes and apply to take effect on the router.", false)
}

func (s *Server) renderPrefixSetForm(w http.ResponseWriter, v prefixSetFormView) {
	v.Bgpq4 = s.bgpq4Bin != ""
	v.Preview, v.PreviewErr = previewPrefixSet(v.Set)
	render(w, s.log, "prefix_set_form.html", v)
}

func previewPrefixSet(ps store.PrefixSet) (string, string) {
	probe := ps
	if errs := probe.Validate(); len(errs) > 0 {
		return "", "Fix the errors above to see the generated BIRD code."
	}
	full, err := birdconf.Config(birdconf.Input{
		RouterID: "0.0.0.1", LocalASN: 65000, PrefixSets: []store.PrefixSet{probe},
	})
	if err != nil {
		return "", err.Error()
	}
	return prefixSetSection(full, probe.Name), ""
}

// prefixSetSection carves the define (and the static protocol, when the set
// originates) out of the full config.
func prefixSetSection(cfg, name string) string {
	start := strings.Index(cfg, "define "+name+" = [")
	if start < 0 {
		return ""
	}
	out := cfg[start:]
	// Stop at the next define, or keep going through an originating protocol.
	end := strings.Index(out, "];")
	if end < 0 {
		return strings.TrimRight(out, "\n")
	}
	head := out[:end+2]
	if origin := strings.Index(cfg, "protocol static originate_"+name+" {"); origin >= 0 {
		rest := cfg[origin:]
		if blockEnd := strings.Index(rest, "\n}\n"); blockEnd >= 0 {
			return head + "\n\n" + rest[:blockEnd+2]
		}
	}
	return head
}
