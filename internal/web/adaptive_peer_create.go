package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/valcryst/birdy-ng/internal/configmap"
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
	CanSave       bool
	Templates     []string
	Name          string
	Template      string
	Neighbor      string
	LocalAS       string
	RemoteAS      string
	SourceAddress string
	Multihop      string
	KeepFiltered  map[string]bool
	// Switched holds the switch inputs the body posted; the decoder refuses any
	// value other than the checkbox's own "1".
	Switched map[string]bool
	// Channels are the address families the new block declares itself, in form order.
	Channels []string
	// Filters are the typed filter fields keyed family_direction, as the edit form names them.
	Filters map[string]string
	// Limits are the typed import limits keyed family_import_limit, as the edit form
	// names them.
	Limits map[string]string
	// PolicyChoices are the filters the config declares, for the channel selects.
	PolicyChoices []adaptivePolicyChoice
	// TemplateStates says what each template supplies per channel field, so the form
	// script can follow the template select without a round trip.
	TemplateStates map[string]adaptiveNewPeerTemplateState
	Errs           map[string]string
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

// HasChannel reports whether the form declares an address family. A channel option
// can only live inside its channel, so setting one declares the family even when the
// box is unticked; a refused save then re-renders the boxes the operator meant.
func (v adaptivePeerNewView) HasChannel(family string) bool {
	return slices.Contains(v.Channels, family) || v.KeepFiltered[family] ||
		v.Filters[family+"_import"] != "" || v.Filters[family+"_export"] != "" ||
		v.Limits[family+"_import_limit"] != ""
}

// handleAdaptivePeerNew renders the form that stages a new peer block. It reads the
// files and nothing else: no model row, no daemon query, no write.
func (s *Server) handleAdaptivePeerNew(w http.ResponseWriter, r *http.Request) {
	v := s.adaptivePeerNewForm()
	if name := r.URL.Query().Get("template"); slices.Contains(v.Templates, name) {
		v.Template = name
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_peer_new.html", v)
}

// adaptivePeerNewForm reads the files once and builds the create form. A refused save
// calls it again, so the template list is always the one the files declare now.
func (s *Server) adaptivePeerNewForm() adaptivePeerNewView {
	v := adaptivePeerNewView{Active: "peers/new", ReadOnly: s.readOnly, Errs: map[string]string{}}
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
	held, err := s.readAdaptiveObjectDraft(source)
	switch {
	case err != nil:
		v.Why = "The pending config draft cannot be read: " + err.Error()
	case held.Present:
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.PolicyChoices = adaptivePolicyChoices(sortedFilterNames(v.policyMarkers), v.policyMarkers, held.Pending)
	v.TemplateStates = adaptiveNewPeerTemplateStates(v.templateSessions)
	if v.Why == "" {
		v.Why = adaptiveObjectRefusal(v.Draft)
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
	v.LocalAS = strings.TrimSpace(r.FormValue("localAS"))
	v.RemoteAS = strings.TrimSpace(r.FormValue("remoteAS"))
	v.SourceAddress = strings.TrimSpace(r.FormValue("sourceAddress"))
	v.Multihop = strings.TrimSpace(r.FormValue("multihop"))
	switched, switchesValid := adaptiveSwitchValues(r, v.Errs)
	v.Switched = switched
	v.Channels = adaptiveChannelsFromForm(r)
	v.Filters = adaptiveNewPeerFilterInputs(r)
	v.Limits = adaptiveNewPeerLimitInputs(r)
	v.KeepFiltered = adaptiveNewPeerKeepFiltered(r)
	change, valid := adaptivePeerCreateFromForm(v, r.FormValue("password"))
	return change, valid && switchesValid
}

// adaptiveNewPeerFirstFieldError names the refusal of the field the form asks first.
// The pane shows one sentence, so the order here has to be the form's, not a map's.
func adaptiveNewPeerFirstFieldError(v adaptivePeerNewView) string {
	fields := []string{"name", "template", "sourceAddress", "localAS", "neighbor", "remoteAS"}
	for _, spec := range adaptiveSwitchSpecs {
		fields = append(fields, spec.input)
	}
	for _, family := range adaptiveNewPeerFamilies {
		for _, direction := range adaptiveFilterDirections {
			fields = append(fields, family+"_"+direction)
		}
	}
	fields = append(fields, "multihop")
	for _, family := range adaptiveNewPeerFamilies {
		fields = append(fields, family+"_import_limit")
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
	change.LocalAS = adaptiveNewPeerASN(v, "localAS", v.LocalAS, "local")
	change.RemoteAS = adaptiveNewPeerASN(v, "remoteAS", v.RemoteAS, "remote")
	source, problem := adaptiveSourceAddressDraft("", v.SourceAddress)
	if problem != "" {
		v.Errs["sourceAddress"] = problem
	}
	change.SourceAddress = source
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

func adaptiveNewPeerTemplate(v *adaptivePeerNewView) string {
	if v.Template != "" && !slices.Contains(v.Templates, v.Template) {
		v.Errs["template"] = "Choose a template bgp block the config declares."
	}
	return v.Template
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

func adaptiveNewPeerASN(v *adaptivePeerNewView, field, value, side string) *int64 {
	if field == "localAS" && value == "" && v.Template != "" {
		return nil
	}
	asn, err := strconv.ParseInt(value, 10, 64)
	if err != nil || asn < 1 || asn > 1<<32-1 {
		v.Errs[field] = "Enter a " + side + " AS number between 1 and 4294967295."
		return nil
	}
	return &asn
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
