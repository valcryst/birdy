package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerNewView is the form that stages a new protocol bgp block: the identity
// the updater needs, the template the block may declare from, and an optional
// password. The password value never enters the view.
type adaptivePeerNewView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// Err stops the form: the files could not be read.
	Err string
	// Why explains why no draft can be written at all, in one sentence.
	Why string
	// CanSave reports whether the files allow a draft at all.
	CanSave bool
	// Templates are the template bgp names the block may declare from, in config
	// order. A template is required and decides which file the new block is
	// appended to: a standalone block would have to state the local as BIRD 3
	// demands, and the draft updater has no field for it.
	Templates []string
	// Submitted values, so a refused save re-renders the form instead of emptying it.
	Name     string
	Template string
	Neighbor string
	RemoteAS string
	Multihop string
	// Switched holds the switch inputs the body posted; the decoder refuses any
	// value other than the checkbox's own "1".
	Switched map[string]bool
	// Channels are the address families the new block declares itself, in form order.
	Channels []string
	// Filters are the typed filter fields keyed family_direction, as the edit form names them.
	Filters map[string]string
	Errs    map[string]string
	// Blockers are the updater's refusals, one literal each.
	Blockers []string
	Draft    *adaptiveDraftStatus
	// DraftView is the token the form posts back to name the draft and files it saw.
	DraftView string

	// templateSessions are the projected template blocks, so the multihop check reads
	// what BIRD would inherit instead of the select's name alone.
	templateSessions []configmap.BGPSession
	policyMarkers    map[string]configmap.FilterChannelMarker
}

// HasChannel reports whether the submitted form ticked an address family, so a
// refused save re-renders the boxes the operator checked.
func (v adaptivePeerNewView) HasChannel(family string) bool {
	return slices.Contains(v.Channels, family)
}

// handleAdaptivePeerNew renders the form that stages a new peer block. It reads the
// files and nothing else: no model row, no daemon query, no write.
func (s *Server) handleAdaptivePeerNew(w http.ResponseWriter, r *http.Request) {
	v := s.adaptivePeerNewForm()
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_peer_new.html", v)
}

// adaptivePeerNewForm reads the files once and builds the create form. A refused save
// calls it again, so the template list is always the one the files declare now.
func (s *Server) adaptivePeerNewForm() adaptivePeerNewView {
	v := adaptivePeerNewView{Active: "peers", ReadOnly: s.readOnly, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v
	}
	v.templateSessions = configmap.ProjectConfig(source.parsed).PeerTemplates
	v.policyMarkers = configmap.FilterChannelMarkers(source.parsed)
	for _, template := range v.templateSessions {
		v.Templates = append(v.Templates, template.Name)
	}
	status, _, ok, err := s.adaptiveStoredDraft(source)
	switch {
	case err != nil:
		v.Why = "The pending config draft cannot be read: " + err.Error()
	case ok:
		v.Draft = &status
	}
	v.DraftView = status.ViewToken
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(v.Draft)
	}
	if v.Why == "" && len(v.Templates) == 0 {
		v.Why = "The config declares no template bgp block, and a new peer has to declare from one:" +
			" birdy cannot write the local as a standalone block needs under BIRD 3." +
			" Add a template bgp block to the config."
	}
	v.CanSave = v.Why == ""
	return v
}

// saveAdaptivePeerCreate stages the submitted block and fills the form when the
// updater refuses it. The block's placement is the updater's: the file of the
// template it declares from, and the entry file otherwise.
func (s *Server) saveAdaptivePeerCreate(w http.ResponseWriter, r *http.Request, shown string) {
	v := s.adaptivePeerNewForm()
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_peer_new.html", v)
		return
	}
	change, valid := adaptiveNewPeerChangeFromForm(&v, r)
	if !valid {
		render(w, s.log, "adaptive_peer_new.html", v)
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
		render(w, s.log, "adaptive_peer_new.html", v)
		return
	}
	s.flashRedirect(w, r, "/peers", fmt.Sprintf(
		"Staged a new peer %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

// adaptiveNewPeerChangeFromForm reads the create form into the change a stage would
// write, keeping the submitted values on the view. The save and the live preview both
// come through here, so the pane cannot show a block other fields would stage.
func adaptiveNewPeerChangeFromForm(v *adaptivePeerNewView, r *http.Request) (configmap.PeerDraft, bool) {
	v.Name = strings.TrimSpace(r.FormValue("name"))
	v.Template = strings.TrimSpace(r.FormValue("template"))
	v.Neighbor = strings.TrimSpace(r.FormValue("neighbor"))
	v.RemoteAS = strings.TrimSpace(r.FormValue("remoteAS"))
	v.Multihop = strings.TrimSpace(r.FormValue("multihop"))
	switched, switchesValid := adaptiveSwitchValues(r, v.Errs)
	v.Switched = switched
	v.Channels = adaptiveChannelsFromForm(r)
	v.Filters = adaptiveNewPeerFilterInputs(r)
	change, valid := adaptivePeerCreateFromForm(v, r.FormValue("password"))
	return change, valid && switchesValid
}

// adaptiveNewPeerFirstFieldError names the refusal of the field the form asks first.
// The pane shows one sentence, so the order here has to be the form's, not a map's.
func adaptiveNewPeerFirstFieldError(v adaptivePeerNewView) string {
	fields := []string{"name", "template", "neighbor", "remoteAS", "multihop"}
	for _, spec := range adaptiveSwitchSpecs {
		fields = append(fields, spec.input)
	}
	for _, family := range adaptiveNewPeerFamilies {
		for _, direction := range adaptiveFilterDirections {
			fields = append(fields, family+"_"+direction)
		}
	}
	for _, field := range fields {
		if msg := v.Errs[field]; msg != "" {
			return msg
		}
	}
	return "The form is not complete."
}

// adaptivePeerCreateFromForm reads the create form into the change the updater gets.
// The shape checks give a precise message beside the field; the updater still has the
// last word on every value it writes.
func adaptivePeerCreateFromForm(v *adaptivePeerNewView, password string) (configmap.PeerDraft, bool) {
	change := configmap.PeerDraft{Name: v.Name, Kind: configmap.ChangeCreate}
	if v.Name == "" {
		v.Errs["name"] = "A new peer needs a name."
	}
	change.Template = adaptiveNewPeerTemplate(v)
	change.Neighbor = adaptivePeerNeighborInput(v.Neighbor, v.Errs)
	change.RemoteAS = adaptiveNewPeerRemoteAS(v)
	change.Multihop = adaptiveNewPeerMultihop(v)
	for _, spec := range adaptiveSwitchSpecs {
		*spec.draft(&change) = adaptiveNewPeerSwitch(v, spec)
	}
	if password != "" {
		change.Password = &password
	}
	change.Channels = adaptiveNewPeerChannels(v)
	return change, len(v.Errs) == 0
}

// adaptiveNewPeerTemplate validates the template the new block declares from. The
// select is the only source the page offers, so a name outside it never reaches the
// updater and never becomes a standalone block.
func adaptiveNewPeerTemplate(v *adaptivePeerNewView) string {
	switch {
	case v.Template == "":
		v.Errs["template"] = "A new peer needs a template bgp block to declare from."
	case !slices.Contains(v.Templates, v.Template):
		v.Errs["template"] = "Choose a template bgp block the config declares."
	default:
		return v.Template
	}
	return ""
}

// adaptivePeerNeighborInput validates the address a new session needs, for the form
// that writes the block and for the clone that copies one. The refusal lands in errs
// under "neighbor", the field both forms render it beside.
func adaptivePeerNeighborInput(value string, errs map[string]string) *string {
	switch {
	case value == "":
		errs["neighbor"] = "A new peer needs a neighbor address."
		return nil
	case !isAddress(value):
		errs["neighbor"] = "A neighbor must be a single IPv4 or IPv6 address."
		return nil
	}
	neighbor := value
	return &neighbor
}

// adaptiveNewPeerRemoteAS validates the AS a new session needs. The bound is BIRD's
// 32-bit field, not the model's policy on reserved AS numbers: the files decide.
func adaptiveNewPeerRemoteAS(v *adaptivePeerNewView) *int64 {
	remoteAS, err := strconv.ParseInt(v.RemoteAS, 10, 64)
	if err != nil || remoteAS < 1 || remoteAS > 4294967295 {
		v.Errs["remoteAS"] = "Enter a remote AS number between 1 and 4294967295."
		return nil
	}
	return &remoteAS
}

// adaptiveChannelsFromForm reads the address families the operator ticked. A family
// the form does not offer is dropped instead of reaching the updater.
func adaptiveChannelsFromForm(r *http.Request) []string {
	var families []string
	for _, family := range r.Form["channel"] {
		if family == "ipv4" || family == "ipv6" {
			families = append(families, family)
		}
	}
	return families
}
