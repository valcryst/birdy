package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// adaptiveBMPFormInput is the posted form after the page's read-only fields
// have been skipped, together with what the operator changed and the parsed
// values the native validation checks.
type adaptiveBMPFormInput struct {
	probe        store.BMPStation
	shownAddress string
	shownPort    string
	shownTx      string
	addressSet   bool
	portSet      bool
	txSet        bool
	txBad        bool
}

// adaptiveBMPChangeFromForm reads the posted fields into the change to stage. A
// field the form disabled is never read, and a field that still shows the value the
// page displayed is left out of the change, so saving one field does not rewrite a
// statement birdy could not shape.
func adaptiveBMPChangeFromForm(r *http.Request, v *adaptiveBMPFormView) (change configmap.BMPStationDraft, unchanged, valid bool) {
	input := adaptiveBMPReadForm(r, v)
	if !adaptiveBMPValidateForm(v, input) {
		return configmap.BMPStationDraft{}, false, false
	}
	change = adaptiveBMPDraftFromForm(v, input)
	return change, change.Address == nil && change.Port == nil && change.TxBufferLimit == nil, true
}

// adaptiveBMPReadForm copies the posted fields into the view for a re-render and
// into the probe the native validation reads. A field the page disabled keeps its
// projected value, so an untouched statement never enters the draft.
func adaptiveBMPReadForm(r *http.Request, v *adaptiveBMPFormView) adaptiveBMPFormInput {
	input := adaptiveBMPFormInput{
		probe:        store.BMPStation{Name: v.Name, Enabled: true, PrePolicy: v.PrePolicy, PostPolicy: v.PostPolicy},
		shownAddress: v.Address, shownPort: v.Port, shownTx: v.TxBufferLimit,
	}
	if v.AddressReadOnly {
		input.probe.Address = v.Address
	} else {
		v.Address = strings.TrimSpace(r.FormValue("address"))
		input.addressSet = v.Address != input.shownAddress
		input.probe.Address = v.Address
	}
	if v.PortReadOnly {
		// The read-only fields below are never written, so a value the parser cannot
		// read as a number stays out of the probe and cannot block another field.
		if port, err := strconv.Atoi(v.Port); err == nil {
			input.probe.Port = port
		}
	} else {
		v.Port = strings.TrimSpace(r.FormValue("port"))
		input.portSet = v.Port != input.shownPort
		input.probe.Port = formInt(r, "port")
	}
	if v.TxReadOnly {
		if limit, err := strconv.Atoi(v.TxBufferLimit); err == nil {
			input.probe.TxBufferLimit = limit
		}
		return input
	}
	v.TxBufferLimit = strings.TrimSpace(r.FormValue("txBufferLimit"))
	input.txSet = v.TxBufferLimit != input.shownTx
	input.probe.TxBufferLimit = formInt(r, "txBufferLimit")
	if input.txSet && v.TxBufferLimit != "" {
		if _, err := strconv.Atoi(v.TxBufferLimit); err != nil {
			input.txBad = true
		}
	}
	return input
}

// adaptiveBMPValidateForm reports why a changed field cannot be staged. An
// unchanged value is never the reason a different field is refused: the files may
// carry a value outside the native model's bounds and the operator only wants to
// edit something else.
func adaptiveBMPValidateForm(v *adaptiveBMPFormView, input adaptiveBMPFormInput) bool {
	if input.txBad {
		v.Errs["txBufferLimit"] = "Enter a whole number of megabytes, or leave the field empty to keep BIRD's default."
	}
	for field, message := range adaptiveBMPChangedFieldErrors(input.probe.Validate(), input) {
		v.Errs[field] = message
	}
	if input.addressSet {
		v.Address = input.probe.Address
	}
	// BIRD refuses a tx buffer statement below one megabyte, and the updater can
	// replace an existing statement but not remove it.
	if v.TxPresent && input.txSet && !input.txBad && input.probe.TxBufferLimit < 1 {
		v.Errs["txBufferLimit"] = "BIRD needs at least 1 MB. birdy cannot remove an existing tx buffer statement; edit the config files to drop it."
	}
	return len(v.Errs) == 0
}

// adaptiveBMPChangedFieldErrors keeps the native validation messages of the fields
// the operator actually changed; an untouched field cannot block another edit.
func adaptiveBMPChangedFieldErrors(errs map[string]string, input adaptiveBMPFormInput) map[string]string {
	changed := make(map[string]string, 3)
	if input.addressSet && errs["address"] != "" {
		changed["address"] = errs["address"]
	}
	if input.portSet && errs["port"] != "" {
		changed["port"] = errs["port"]
	}
	if input.txSet && errs["txBufferLimit"] != "" {
		changed["txBufferLimit"] = errs["txBufferLimit"]
	}
	return changed
}

// adaptiveBMPDraftFromForm names only the values the form moved away from. The merge
// carries every staged field this change leaves out.
func adaptiveBMPDraftFromForm(v *adaptiveBMPFormView, input adaptiveBMPFormInput) configmap.BMPStationDraft {
	change := configmap.BMPStationDraft{Name: v.Name, Kind: configmap.ChangeUpdate}
	if !v.AddressReadOnly && input.probe.Address != input.shownAddress {
		address := input.probe.Address
		change.Address = &address
	}
	if !v.PortReadOnly && strconv.Itoa(input.probe.Port) != input.shownPort {
		port := int64(input.probe.Port)
		change.Port = &port
	}
	if !v.TxReadOnly {
		switch {
		case v.TxPresent && strconv.Itoa(input.probe.TxBufferLimit) != input.shownTx:
			limit := int64(input.probe.TxBufferLimit)
			change.TxBufferLimit = &limit
		case !v.TxPresent && input.probe.TxBufferLimit > 0:
			limit := int64(input.probe.TxBufferLimit)
			change.TxBufferLimit = &limit
		}
	}
	return change
}

// adaptiveBMPCreateChange reads the create form into the change a stage would write.
// The field messages are the native form's, so the same value is refused here and
// there; only a name the pending draft already changes is the page's own check.
func adaptiveBMPCreateChange(r *http.Request, v *adaptiveBMPFormView) (configmap.BMPStationDraft, bool) {
	v.Name = strings.TrimSpace(r.FormValue("name"))
	v.Address = strings.TrimSpace(r.FormValue("address"))
	v.Port = strings.TrimSpace(r.FormValue("port"))
	v.TxBufferLimit = strings.TrimSpace(r.FormValue("txBufferLimit"))
	v.PrePolicy = r.FormValue("monitorPre") == "on"
	v.PostPolicy = r.FormValue("monitorPost") == "on"
	station := store.BMPStation{
		Name: v.Name, Address: v.Address, Port: formInt(r, "port"),
		PrePolicy: v.PrePolicy, PostPolicy: v.PostPolicy,
		TxBufferLimit: formInt(r, "txBufferLimit"), Enabled: true,
	}
	for field, message := range station.Validate() {
		v.Errs[field] = message
	}
	if _, staged := v.staged[v.Name]; staged && v.Errs["name"] == "" {
		v.Errs["name"] = "A pending draft already changes a BMP station with this name."
	}
	if len(v.Errs) != 0 {
		return configmap.BMPStationDraft{}, false
	}
	return adaptiveBMPCreatedDraft(station), true
}

// adaptiveBMPCreatedDraft names what a new block states. Both RIB views travel with
// the change, so an unticked box stays a decision of this draft instead of a field a
// later merge could fill in. A send buffer of zero states no statement, which is
// BIRD's default.
func adaptiveBMPCreatedDraft(station store.BMPStation) configmap.BMPStationDraft {
	name, address, port := station.Name, station.Address, int64(station.Port)
	pre, post := station.PrePolicy, station.PostPolicy
	change := configmap.BMPStationDraft{
		Name: name, Kind: configmap.ChangeCreate,
		Address: &address, Port: &port, PrePolicy: &pre, PostPolicy: &post,
	}
	if station.TxBufferLimit > 0 {
		limit := int64(station.TxBufferLimit)
		change.TxBufferLimit = &limit
	}
	return change
}

func stagedBMPStations(pending configmap.Draft) map[string]configmap.BMPStationDraft {
	staged := make(map[string]configmap.BMPStationDraft, len(pending.BMPStations))
	for _, station := range pending.BMPStations {
		staged[station.Name] = station
	}
	return staged
}

func mergeBMPStationDraft(pending configmap.Draft, change configmap.BMPStationDraft) configmap.Draft {
	merged := pending
	merged.BMPStations = mergeNamedDraft(pending.BMPStations, change,
		func(station configmap.BMPStationDraft) string { return station.Name },
		combineBMPStationDrafts)
	return merged
}

// combineBMPStationDrafts keeps a staged field the newer change does not name: the
// form can save one writable field while another field stays exactly as the pending
// draft already stages it.
func combineBMPStationDrafts(staged, change configmap.BMPStationDraft) configmap.BMPStationDraft {
	if staged.Kind != configmap.ChangeUpdate || change.Kind != configmap.ChangeUpdate {
		return change
	}
	if change.Address == nil {
		change.Address = staged.Address
	}
	if change.Port == nil {
		change.Port = staged.Port
	}
	if change.TxBufferLimit == nil {
		change.TxBufferLimit = staged.TxBufferLimit
	}
	return change
}

func adaptiveBMPAudit(revision int64, change configmap.BMPStationDraft) string {
	object := "unnamed BMP station"
	if change.Name != "" {
		object = "BMP station " + change.Name
	}
	message := fmt.Sprintf("saved pending config draft revision %d: %s", revision, object)
	switch change.Kind {
	case configmap.ChangeDelete:
		return message + " removed"
	case configmap.ChangeCreate:
		return message + " created"
	}
	return message + " updated"
}
