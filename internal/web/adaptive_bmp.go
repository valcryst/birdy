package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptiveBMPPath = "/bmp"

// errAdaptiveBMPStationMissing is a name the config files do not declare as a
// protocol bmp block; the page answers 404 like it does for a name the model does
// not hold.
var errAdaptiveBMPStationMissing = errors.New("adaptive BMP station not found")

// adaptiveBMPUnnamedPath addresses a block BIRD names itself. BIRD symbols are
// letters, digits and underscore (or quoted - . :), so "@" cannot be a protocol
// name and cannot shadow a real station.
const adaptiveBMPUnnamedPath = "@"

type adaptiveBMPRow struct {
	Name       string
	PathName   string
	Address    string
	Port       string
	PrePolicy  bool
	PostPolicy bool
	// TxBufferLimit is empty when the block leaves BIRD's default in place.
	TxBufferLimit string
	// EditReason and DeleteReason name what keeps one row read-only.
	EditReason   string
	DeleteReason string
	// PendingEdit and PendingRemoval mark what a pending draft stages; the files
	// still declare the station as it stands.
	PendingEdit    bool
	PendingRemoval bool
}

type adaptiveBMPView struct {
	Active    string
	ReadOnly  bool
	Flash     string
	Err       string
	Ownership string
	CanEdit   bool
	Stations  []adaptiveBMPRow
	Live      map[string]protoRow
	Pager     Pager
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

type adaptiveBMPFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// IsNew marks the form that stages a new protocol bmp block: the name is an
	// input, and the RIB views are the block's own choice instead of a read-only
	// statement of an existing block.
	IsNew    bool
	Name     string
	PathName string
	Address  string
	Port     string
	// TxBufferLimit is empty when the block states no tx statement.
	TxBufferLimit string
	TxPresent     bool
	PrePolicy     bool
	PostPolicy    bool
	// AddressReadOnly, PortReadOnly and TxReadOnly stop a field the updater
	// cannot rewrite. The reason travels with the field so a disabled input is
	// never the only explanation.
	AddressReadOnly bool
	PortReadOnly    bool
	PortReason      string
	TxReadOnly      bool
	TxReason        string
	// DeleteReason names why the block cannot be removed.
	DeleteReason   string
	CanSave        bool
	CanDelete      bool
	PendingRemoval bool
	// Err stops the form because the files cannot be read; Why is a refusal that
	// leaves the page readable.
	Err       string
	Why       string
	Errs      map[string]string
	Blockers  []string
	Draft     *adaptiveDraftStatus
	DraftView string
	staged    map[string]configmap.BMPStationDraft
}

func (s *Server) handleAdaptiveBMPList(w http.ResponseWriter, r *http.Request) {
	v := adaptiveBMPView{Active: "bmp", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "adaptive_bmp.html", v)
		return
	}
	state := adaptiveAuthorship(source)
	v.Ownership = state.String()
	held, draftErr := s.readAdaptiveObjectDraft(source)
	if draftErr != nil {
		v.DraftErr = draftErr.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.CanEdit = draftErr == nil && adaptiveObjectRefusal(state, v.Draft, "BMP station") == ""
	v.Live = s.liveStates()

	stations := configmap.ProjectConfig(source.parsed).BMPStations
	v.Stations = pageModelRows(r, adaptiveBMPRows(stations, stagedBMPStations(held.Pending)), &v.Pager)
	render(w, s.log, "adaptive_bmp.html", v)
}

// adaptiveBMPRows shows every projected block with the pending draft applied. A
// duplicated name keeps both rows read-only, since the updater addresses a block by
// name alone.
func adaptiveBMPRows(stations []configmap.BMPStation, staged map[string]configmap.BMPStationDraft) []adaptiveBMPRow {
	counts := bmpStationNameCounts(stations)
	rows := make([]adaptiveBMPRow, 0, len(stations))
	for _, station := range stations {
		rows = append(rows, adaptiveBMPRowFor(station, counts[station.Name], staged))
	}
	return rows
}

func adaptiveBMPRowFor(station configmap.BMPStation, sameName int, staged map[string]configmap.BMPStationDraft) adaptiveBMPRow {
	row := adaptiveBMPRow{
		Name:          station.Name,
		PathName:      adaptiveBMPPathName(station.Name),
		Address:       station.Address.Value,
		Port:          station.Port.Value,
		PrePolicy:     station.PrePolicy.Origin != 0,
		PostPolicy:    station.PostPolicy.Origin != 0,
		TxBufferLimit: station.TxBufferLimit.Value,
		EditReason:    adaptiveBMPEditReason(station, sameName),
		DeleteReason:  adaptiveBMPDeleteReason(station, sameName),
	}
	change, changed := staged[station.Name]
	if !changed {
		return row
	}
	row.PendingEdit = change.Kind == configmap.ChangeUpdate
	row.PendingRemoval = change.Kind == configmap.ChangeDelete
	if change.Address != nil {
		row.Address = *change.Address
	}
	if change.Port != nil {
		row.Port = strconv.FormatInt(*change.Port, 10)
	}
	if change.TxBufferLimit != nil {
		row.TxBufferLimit = strconv.FormatInt(*change.TxBufferLimit, 10)
	}
	if row.PendingRemoval {
		row.EditReason = adaptiveBMPPendingRemoval
		row.DeleteReason = adaptiveBMPPendingRemoval
	}
	return row
}

// handleAdaptiveBMPNew renders the form that stages a new protocol bmp block. It
// reads the files and nothing else: no model row, no daemon query, no write.
func (s *Server) handleAdaptiveBMPNew(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptiveBMPForm("", true)
	if err != nil {
		s.serverError(w, "read the adaptive BMP station", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_bmp_form.html", v)
}

func (s *Server) handleAdaptiveBMPForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptiveBMPForm(adaptiveBMPBlockName(r.PathValue("name")), false)
	switch {
	case errors.Is(err, errAdaptiveBMPStationMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive BMP station", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_bmp_form.html", v)
}

// handleAdaptiveBMPSave stages a station as the pending draft. It writes no config
// file and no model row.
func (s *Server) handleAdaptiveBMPSave(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the BMP page")
	if !ok {
		return
	}
	defer finish()
	// The switcher can move to Local while a remote page is open; the form still
	// names its target, so the local file must not take the change.
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveBMPPath, remoteModelPeerPinChanged, true)
		return
	}
	if r.PathValue("name") == "" {
		s.saveAdaptiveBMPCreate(w, r, shown)
		return
	}
	s.saveAdaptiveBMPForm(w, r, shown)
}

// saveAdaptiveBMPCreate stages the submitted block and fills the form when the
// updater refuses it. Placement is the updater's: the block goes to the entry file.
func (s *Server) saveAdaptiveBMPCreate(w http.ResponseWriter, r *http.Request, shown string) {
	v, err := s.adaptiveBMPForm("", true)
	if err != nil {
		s.serverError(w, "read the adaptive BMP station", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	change, valid := adaptiveBMPCreateChange(r, &v)
	if !valid {
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{BMPStations: []configmap.BMPStationDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeBMPStationDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveBMPAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	s.flashRedirect(w, r, adaptiveBMPPath, fmt.Sprintf(
		"Staged a new BMP station %s (draft revision %d). Review it under Changes and apply it there.",
		change.Name, outcome.Revision), false)
}

func (s *Server) saveAdaptiveBMPForm(w http.ResponseWriter, r *http.Request, shown string) {
	v, err := s.adaptiveBMPForm(adaptiveBMPBlockName(r.PathValue("name")), false)
	switch {
	case errors.Is(err, errAdaptiveBMPStationMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive BMP station", err)
		return
	}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	change, unchanged, valid := adaptiveBMPChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	if unchanged {
		s.flashRedirect(w, r, adaptiveBMPPath, "The form changed nothing on "+v.Name+"; nothing was saved.", false)
		return
	}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{BMPStations: []configmap.BMPStationDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeBMPStationDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveBMPAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_bmp_form.html", v)
		return
	}
	s.flashRedirect(w, r, adaptiveBMPPath, fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		adaptiveBMPDisplayName(change.Name), outcome.Revision), false)
}

// handleAdaptiveBMPDelete stages the removal of one protocol bmp block. The writer
// deletes the block as a whole, so the page offers it only for a block it can name
// exactly.
func (s *Server) handleAdaptiveBMPDelete(w http.ResponseWriter, r *http.Request) {
	finish, shown, ok := s.beginAdaptiveObjectWrite(w, r, "the BMP page")
	if !ok {
		return
	}
	defer finish()
	if remotePinnedFormOnLocalSelection(r) {
		s.flashRedirect(w, r, adaptiveBMPPath, remoteModelPeerPinChanged, true)
		return
	}
	name := adaptiveBMPBlockName(r.PathValue("name"))
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.flashRedirect(w, r, adaptiveBMPPath, "The removal of "+name+" was not staged: "+err.Error(), true)
		return
	}
	station, count := adaptiveBMPStationByName(source, name)
	if count == 0 {
		http.NotFound(w, r)
		return
	}
	if reason := adaptiveBMPDeleteReason(station, count); reason != "" {
		s.flashRedirect(w, r, adaptiveBMPPath, "The removal of "+name+" was not staged: "+reason, true)
		return
	}
	change := configmap.BMPStationDraft{Name: name, Kind: configmap.ChangeDelete}
	outcome, err := s.saveAdaptiveObjectChange(r, configmap.Draft{BMPStations: []configmap.BMPStationDraft{change}},
		func(pending configmap.Draft) configmap.Draft { return mergeBMPStationDraft(pending, change) },
		shown, func(revision int64) string { return adaptiveBMPAudit(revision, change) })
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		s.flashRedirect(w, r, adaptiveBMPPath, "The removal of "+name+
			" was not staged: "+adaptiveOutcomeText(outcome), true)
		return
	}
	s.flashRedirect(w, r, adaptiveBMPPath, fmt.Sprintf("Staged the removal of %s (draft revision %d).",
		adaptiveBMPDisplayName(name), outcome.Revision), false)
}

const adaptiveBMPPendingRemoval = "A pending draft removes this BMP station. Apply or discard that draft under Changes first."

// adaptiveBMPForm reads the files once and builds the page of one station, or the
// form of a new block when isNew is set. An unnamed block is addressed by an empty
// name too, so the create form cannot be told apart by the name alone.
func (s *Server) adaptiveBMPForm(name string, isNew bool) (adaptiveBMPFormView, error) {
	v := adaptiveBMPFormView{Active: "bmp", ReadOnly: s.readOnly, IsNew: isNew, Name: name,
		PathName: adaptiveBMPPathName(name), Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	draftOK := s.readBMPFormDraft(source, &v)
	if v.IsNew {
		v.fillNewBMPStation()
		v.applyBMPFormRefusals(source, draftOK)
		return v, nil
	}
	station, count := adaptiveBMPStationByName(source, name)
	if count == 0 {
		return v, errAdaptiveBMPStationMissing
	}
	v.fillBMPStation(station)
	if count > 1 {
		v.Why = adaptiveBMPDuplicateReason(name)
		return v, nil
	}
	v.applyBMPFormRefusals(source, draftOK)
	return v, nil
}

// readBMPFormDraft puts the pending draft on the form and reports whether the draft
// state could be read; a save must not run on a guess.
func (s *Server) readBMPFormDraft(source adaptiveConfig, v *adaptiveBMPFormView) bool {
	held, err := s.readAdaptiveObjectDraft(source)
	if err != nil {
		v.Why = "The pending config draft cannot be read: " + err.Error()
	}
	if held.Present {
		v.Draft = &held.Status
	}
	v.DraftView = held.Status.ViewToken
	v.staged = stagedBMPStations(held.Pending)
	return err == nil
}

// applyBMPFormRefusals decides whether the page may save or delete. The station
// statement's own shape is already in Why; it blocks a save but not a removal,
// which addresses the whole block.
func (v *adaptiveBMPFormView) applyBMPFormRefusals(source adaptiveConfig, draftOK bool) {
	global := ""
	if draftOK {
		global = adaptiveObjectRefusal(adaptiveAuthorship(source), v.Draft, "BMP station")
	}
	if v.Why == "" {
		v.Why = global
	}
	v.CanDelete = !v.IsNew && draftOK && global == "" && v.DeleteReason == "" && !v.PendingRemoval
	if v.PendingRemoval {
		v.Why = adaptiveBMPPendingRemoval
		v.CanDelete = false
	}
	v.CanSave = v.Err == "" && v.Why == ""
}

// fillNewBMPStation sets what a new block starts from: the conventional BMP port and
// both RIB views, which is what the native page offers too. BIRD takes no default
// port, so the field is never empty.
func (v *adaptiveBMPFormView) fillNewBMPStation() {
	v.Port = "1790"
	v.PrePolicy = true
	v.PostPolicy = true
}

// fillBMPStation copies the projected block into the form and decides field by
// field what the updater can rewrite. The pending draft overlay comes last so the
// page shows what an apply would write, not only the bytes on disk.
func (v *adaptiveBMPFormView) fillBMPStation(station configmap.BMPStation) {
	v.Address = station.Address.Value
	v.Port = station.Port.Value
	v.TxBufferLimit = station.TxBufferLimit.Value
	v.TxPresent = station.TxBufferLimit.Origin != 0
	v.PrePolicy = station.PrePolicy.Origin != 0
	v.PostPolicy = station.PostPolicy.Origin != 0
	v.DeleteReason = adaptiveBMPDeleteReason(station, 1)
	v.fillBMPStationFields(station)
	v.applyBMPStagedStation()
}

func (v *adaptiveBMPFormView) fillBMPStationFields(station configmap.BMPStation) {
	if problem := adaptiveBMPStationProblem(station); problem != "" {
		v.AddressReadOnly = true
		v.PortReadOnly = true
		v.Why = "birdy cannot rewrite the station statement: " + problem
		return
	}
	if station.Port.Origin == 0 {
		v.PortReadOnly = true
		v.PortReason = "The station statement states no port. birdy does not add one."
	} else if _, err := strconv.Atoi(station.Port.Value); err != nil {
		v.PortReadOnly = true
		v.PortReason = "The station port is not a plain number, so birdy does not rewrite it."
	}
	if problem := adaptiveBMPTxProblem(station); problem != "" {
		v.TxReadOnly = true
		v.TxReason = "birdy cannot rewrite the tx buffer limit statement: " + problem
	}
}

func (v *adaptiveBMPFormView) applyBMPStagedStation() {
	change, staged := v.staged[v.Name]
	if !staged {
		return
	}
	switch change.Kind {
	case configmap.ChangeDelete:
		v.PendingRemoval = true
	case configmap.ChangeUpdate:
		if change.Address != nil {
			v.Address = *change.Address
		}
		if change.Port != nil {
			v.Port = strconv.FormatInt(*change.Port, 10)
		}
		if change.TxBufferLimit != nil {
			v.TxBufferLimit = strconv.FormatInt(*change.TxBufferLimit, 10)
			v.TxPresent = true
		}
	}
}

// adaptiveBMPEditReason names why a station has no editable fields, or returns an
// empty string when the address statement can be staged.
func adaptiveBMPEditReason(station configmap.BMPStation, sameName int) string {
	if sameName > 1 {
		return adaptiveBMPDuplicateReason(station.Name)
	}
	if problem := adaptiveBMPStationProblem(station); problem != "" {
		return "birdy cannot rewrite the station statement: " + problem
	}
	return ""
}

// adaptiveBMPDeleteReason names why deleting this block is not safe with the
// existing writer. The writer addresses a protocol by type and name, so a duplicated
// or unnamed block cannot be deleted without guessing which bytes are meant.
func adaptiveBMPDeleteReason(station configmap.BMPStation, sameName int) string {
	if sameName > 1 {
		return adaptiveBMPDuplicateReason(station.Name)
	}
	return ""
}

// adaptiveBMPPathName maps a block name to the path segment that addresses it. The
// existing /bmp/{name} route cannot carry an empty segment.
func adaptiveBMPPathName(name string) string {
	if name == "" {
		return adaptiveBMPUnnamedPath
	}
	return name
}

func adaptiveBMPBlockName(pathName string) string {
	if pathName == adaptiveBMPUnnamedPath {
		return ""
	}
	return pathName
}

func adaptiveBMPDisplayName(name string) string {
	if name == "" {
		return "the unnamed protocol bmp block"
	}
	return name
}

func adaptiveBMPDuplicateReason(name string) string {
	if name == "" {
		return "The config declares more than one unnamed protocol bmp block, so no draft can address it."
	}
	return "The config declares protocol bmp " + name + " more than once, so no draft can address it."
}

// adaptiveBMPStationProblem names why the station statement is no shape the writer
// rewrites. Every other unsupported statement stays untouched and does not block
// the address or tx buffer field.
func adaptiveBMPStationProblem(station configmap.BMPStation) string {
	for _, problem := range station.Unsupported {
		if problem.Keyword == "station" {
			return problem.Reason
		}
	}
	// An unnamed block is a normal target: the writer addresses it by an empty name
	// while it is the only protocol bmp block. A block without braces has no station
	// to rewrite, which the missing address reports.
	if station.Address.Origin == 0 {
		return "the block states no station address"
	}
	return ""
}

func adaptiveBMPTxProblem(station configmap.BMPStation) string {
	for _, problem := range station.Unsupported {
		if problem.Keyword == "tx" {
			return problem.Reason
		}
	}
	if station.TxBufferLimit.Origin != 0 {
		limit, err := strconv.Atoi(station.TxBufferLimit.Value)
		if err != nil {
			return "the value is not a plain number"
		}
		if limit < 1 {
			return "the value is below BIRD's minimum of 1 MB"
		}
	}
	return ""
}

// adaptiveBMPStationByName finds one block by name. A name the config declares
// twice comes back with count 2: the updater refuses it, and the page says so before
// an operator fills a form that cannot save.
func adaptiveBMPStationByName(source adaptiveConfig, name string) (configmap.BMPStation, int) {
	var station configmap.BMPStation
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).BMPStations {
		if candidate.Name == name {
			station = candidate
			count++
		}
	}
	return station, count
}

func bmpStationNameCounts(stations []configmap.BMPStation) map[string]int {
	counts := make(map[string]int, len(stations))
	for _, station := range stations {
		counts[station.Name]++
	}
	return counts
}
