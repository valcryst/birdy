package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// configDraftEditor is what peer editing needs of a draft store: the row it would
// replace and the save that replaces it. A source that only reads leaves saving
// unavailable rather than writing a row the apply path does not read.
type configDraftEditor interface {
	CurrentDraft() (configdraft.Draft, bool, error)
	SaveDraft(changes configmap.Draft, baseHash string) (configdraft.Draft, error)
}

// adaptiveDraftSource resolves the store the peer pages read and write. A wired
// source that cannot store is an error rather than a reason to fall back: a save
// into another row would be invisible to the apply the operator runs next.
func (s *Server) adaptiveDraftSource() (configDraftEditor, error) {
	if s.drafts == nil {
		return configdraft.NewInstanceDrafts(s.store, localDraftInstance)
	}
	drafts, ok := s.drafts.(configDraftEditor)
	if !ok {
		return nil, errors.New("the wired config draft source cannot store a draft")
	}
	return drafts, nil
}

// adaptiveConfigMode reports whether this request runs in adaptive mode, where
// the operator's files are the source of truth. It writes its own response and
// returns ok=false when the mode cannot be read: falling back to native would
// render a page whose edits the next apply overwrites.
func (s *Server) adaptiveConfigMode(w http.ResponseWriter) (adaptive, ok bool) {
	mode, err := s.configMode()
	if err != nil {
		s.serverError(w, "read the config mode", err)
		return false, false
	}
	return mode == store.ConfigModeAdaptive, true
}

// adaptivePeersView is the peers page in adaptive mode: the protocols the files
// declare, the statements each block and its template carry, and what birdy's
// model cannot.
type adaptivePeersView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// Err stops the table: a config that cannot be parsed has no peers to show.
	Err string
	// Ownership is the relationship between the files on disk and the baseline
	// birdy adopted, in the same vocabulary the native pages use.
	Ownership string
	// CanEdit reports whether a peer change can be stored at all.
	CanEdit bool
	Peers   []adaptivePeerRow
	// Draft is the change an apply would write, so the page says whether one is
	// already pending.
	Draft    *adaptiveDraftStatus
	DraftErr string
}

// Adaptive switches peers.html off the model table. Adaptive mode keeps no model
// rows, so the native table would be empty.
func (v adaptivePeersView) Adaptive() bool { return true }

// adaptivePeerRow is one peer the files declare, as the list shows it.
type adaptivePeerRow struct {
	Name  string
	Where string
	// Template names the template the peer declares from, empty for none.
	Template string
	// Fields are the statements the block and its template supply, in form order.
	Fields   []adaptiveField
	Channels []string
	// Unsupported is read-only: birdy's model has no field for it and the draft
	// updater cannot write it exactly.
	Unsupported []adaptiveConstruct
	// PendingEdit reports a stored draft that already changes this peer.
	PendingEdit bool
}

// adaptiveField is one statement as the config writes it. Origin is "local",
// "from <template>" or "unsupported"; Where is the file position to open.
type adaptiveField struct {
	Label  string
	Value  string
	Origin string
	Reason string
	Where  string
}

// adaptiveConstruct is a block or statement birdy's model cannot carry.
type adaptiveConstruct struct {
	Text   string
	Reason string
	Origin string
	Where  string
}

// adaptiveDraftStatus is the stored draft as the peer pages show it.
type adaptiveDraftStatus struct {
	Revision int64
	// Pending is false once an apply wrote the draft: it then waits for a confirm
	// or a rollback, and a save would replace the files that apply wrote.
	Pending bool
	// Stale marks a draft authored against other files than the ones on disk, so
	// an apply refuses it.
	Stale bool
}

// handleAdaptivePeersList shows the peers the config files declare. It reads the
// files and nothing else: no model row, no daemon query, no write.
func (s *Server) handleAdaptivePeersList(w http.ResponseWriter, r *http.Request) {
	v := adaptivePeersView{Active: "peers", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		render(w, s.log, "peers.html", v)
		return
	}
	state := adaptiveAuthorship(source)
	v.Ownership = state.String()
	v.CanEdit = state == authOwned

	status, staged, ok, err := s.adaptiveStoredDraft(source)
	switch {
	case err != nil:
		v.DraftErr = err.Error()
		v.CanEdit = false
	case ok:
		v.Draft = &status
	}
	for _, peer := range configmap.ProjectConfig(source.parsed).Peers {
		row := adaptivePeerRowOf(peer)
		if _, changed := staged[peer.Name]; changed {
			row.PendingEdit = true
		}
		v.Peers = append(v.Peers, row)
	}
	render(w, s.log, "peers.html", v)
}

// adaptivePeerFormView is the edit page of one peer: the fields a draft can write
// and everything around them that the page will not touch.
type adaptivePeerFormView struct {
	Active   string
	ReadOnly bool
	Flash    string
	Name     string
	// Where is the peer block's own position in the file.
	Where    string
	Template string
	Neighbor string
	// NeighborOrigin says where the shown address comes from and, when it is not
	// the peer's own statement, why the field cannot be rewritten.
	NeighborOrigin string
	// NeighborEditable reports whether the address may be saved as a draft change.
	NeighborEditable bool
	Multihop         string
	MultihopOrigin   string
	MultihopEditable bool
	// PasswordOrigin says where the block's password comes from. Its value never
	// enters the page: it is the session secret and the page goes to a browser.
	PasswordOrigin string
	// CanSave reports whether the files allow a draft at all. A field flag may still
	// be false, and a save then carries only the fields it can.
	CanSave bool
	// Why explains a save that cannot happen at all, in one sentence.
	Why string
	// Err stops the form: the files could not be read.
	Err         string
	Fields      []adaptiveField
	Channels    []string
	Unsupported []adaptiveConstruct
	Draft       *adaptiveDraftStatus
	Errs        map[string]string
	// Blockers are the updater's refusals, one literal each.
	Blockers []string
}

// errAdaptivePeerMissing reports a name the config files do not declare. The page
// answers 404, the way a name the model does not hold does.
var errAdaptivePeerMissing = errors.New("adaptive peer not found")

// handleAdaptivePeerEdit renders one peer's own neighbor statement.
func (s *Server) handleAdaptivePeerEdit(w http.ResponseWriter, r *http.Request) {
	v, err := s.adaptivePeerForm(r.PathValue("name"))
	switch {
	case errors.Is(err, errAdaptivePeerMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive peer", err)
		return
	}
	v.Flash = s.flashMsg(w, r)
	render(w, s.log, "adaptive_peer_form.html", v)
}

// handleAdaptivePeerSave stores a peer change as the instance's pending draft: the
// edit of one peer, or a new block when the form names none. It writes no config file
// and no model row: the draft is what an apply under Changes turns into files, after
// the candidate has been checked.
func (s *Server) handleAdaptivePeerSave(w http.ResponseWriter, r *http.Request) {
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
		http.Error(w, "The config mode changed. Reload the peer page.", http.StatusConflict)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if r.PathValue("name") == "" {
		s.saveAdaptivePeerCreate(w, r)
		return
	}
	s.saveAdaptivePeerEdit(w, r)
}

// saveAdaptivePeerEdit stages one peer's changed fields. A field the page cannot
// write is not part of the change, so saving the other one never copies an inherited
// neighbor into the peer.
func (s *Server) saveAdaptivePeerEdit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	v, err := s.adaptivePeerForm(name)
	switch {
	case errors.Is(err, errAdaptivePeerMissing):
		http.NotFound(w, r)
		return
	case err != nil:
		s.serverError(w, "read the adaptive peer", err)
		return
	}
	v.Errs = map[string]string{}
	if v.Err != "" || !v.CanSave {
		render(w, s.log, "adaptive_peer_form.html", v)
		return
	}
	change, valid := adaptivePeerChangeFromForm(r, &v)
	if !valid {
		render(w, s.log, "adaptive_peer_form.html", v)
		return
	}
	if change.Neighbor == nil && change.Multihop == nil && change.Password == nil {
		s.flashRedirect(w, r, "/peers", "The form changed nothing on "+name+"; nothing was saved.", false)
		return
	}
	outcome, err := s.saveAdaptivePeerChange(r, change)
	if err != nil {
		s.serverError(w, "save the config draft", err)
		return
	}
	if outcome.Revision == 0 {
		v.Err, v.Why, v.Blockers = outcome.Err, outcome.Why, outcome.Blockers
		v.CanSave = v.Err == "" && v.Why == ""
		render(w, s.log, "adaptive_peer_form.html", v)
		return
	}
	s.flashRedirect(w, r, "/peers", fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		name, outcome.Revision), false)
}

// adaptivePeerChangeFromForm reads the fields one edit may write into the change
// the updater gets. A disabled input posts nothing, so a hand-built request cannot
// rewrite a field the page showed as read-only.
func adaptivePeerChangeFromForm(r *http.Request, v *adaptivePeerFormView) (configmap.PeerDraft, bool) {
	change := configmap.PeerDraft{Name: v.Name, Kind: configmap.ChangeUpdate}
	if v.NeighborEditable {
		neighbor := strings.TrimSpace(r.FormValue("neighbor"))
		switch {
		case neighbor == "":
			v.Errs["neighbor"] = "A neighbor address is required."
		case !isAddress(neighbor):
			v.Errs["neighbor"] = "A neighbor must be a single IPv4 or IPv6 address."
		case neighbor != v.Neighbor:
			change.Neighbor = &neighbor
		}
		if v.Errs["neighbor"] != "" {
			return change, false
		}
	}
	if v.MultihopEditable {
		multihop, problem := adaptiveMultihopDraft(v.Multihop, r.FormValue("multihop"))
		if problem != "" {
			v.Errs["multihop"] = problem
			return change, false
		}
		change.Multihop = multihop
	}
	if password := r.FormValue("password"); password != "" {
		change.Password = &password
	}
	return change, true
}

// Blank and the shown value yield no change: saving an inherited number must not turn
// it into a local statement, and saving a local one must not drop it. A changed value
// must be decimal digits in BIRD's range.
func adaptiveMultihopDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || value < 1 || value > 255 {
		return nil, "A multihop value must be a whole number between 1 and 255."
	}
	if current, ok := parseHopCount(shown); ok && current == value {
		return nil, ""
	}
	return &value, ""
}

// parseHopCount reads the decimal or hex spelling BIRD accepts. The model keeps the
// source text, so a hex hop count is compared by value rather than spelling.
func parseHopCount(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if value, err := strconv.ParseInt(text, 10, 64); err == nil {
		return value, true
	}
	if len(text) > 2 && text[0] == '0' && (text[1] == 'x' || text[1] == 'X') {
		if value, err := strconv.ParseInt(text[2:], 16, 64); err == nil {
			return value, true
		}
	}
	return 0, false
}

// adaptiveSaveOutcome is what one peer save reports: the stored revision, the read
// failure that stops the page, or the reason and refusals the form shows instead.
type adaptiveSaveOutcome struct {
	Err      string
	Why      string
	Blockers []string
	Revision int64
}

// saveAdaptivePeerChange checks one change against the files as they stand now and
// stores it. The files are parsed again here, so the draft is authored against
// exactly the config its base hash names. Nothing is written to disk or to the model.
func (s *Server) saveAdaptivePeerChange(r *http.Request, change configmap.PeerDraft) (adaptiveSaveOutcome, error) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return adaptiveSaveOutcome{Err: err.Error()}, nil
	}
	if state := adaptiveAuthorship(source); state != authOwned {
		return adaptiveSaveOutcome{Why: "The config files changed while this page was open (" + state.String() +
			"); nothing was saved. Reload the page to work from the files as they stand."}, nil
	}
	drafts, err := s.adaptiveDraftSource()
	if err != nil {
		return adaptiveSaveOutcome{}, err
	}
	changes, refusal, err := adaptivePeerChanges(drafts, source, change)
	if err != nil {
		return adaptiveSaveOutcome{}, err
	}
	if refusal != "" {
		return adaptiveSaveOutcome{Why: refusal}, nil
	}
	blockers, err := s.adaptiveDraftBlockers(source, changes)
	if err != nil {
		return adaptiveSaveOutcome{}, err
	}
	if len(blockers) != 0 {
		return adaptiveSaveOutcome{Blockers: blockers}, nil
	}
	saved, err := drafts.SaveDraft(changes, source.current.LogicalHash)
	if errors.Is(err, store.ErrConfigApplyPending) {
		return adaptiveSaveOutcome{Why: "An apply is waiting for confirm or rollback; nothing was saved."}, nil
	}
	if err != nil {
		return adaptiveSaveOutcome{}, err
	}
	s.audit(r, adaptivePeerSaveAudit(saved.Revision, change))
	return adaptiveSaveOutcome{Revision: saved.Revision}, nil
}

// adaptivePeerSaveAudit names what a save staged without repeating a value it
// writes: a password never belongs in an audit row.
func adaptivePeerSaveAudit(revision int64, change configmap.PeerDraft) string {
	message := fmt.Sprintf("saved pending config draft revision %d: peer %s", revision, change.Name)
	if change.Neighbor != nil {
		message += " neighbor " + *change.Neighbor
	}
	if change.Multihop != nil {
		message += fmt.Sprintf(" multihop %d", *change.Multihop)
	}
	return message
}

// adaptivePeerChanges returns the change set to save: this peer's change alone, or
// the pending draft with this peer's entry merged, so another page's staged change
// and an earlier field of this peer both survive. A refusal names why nothing may be
// saved.
func adaptivePeerChanges(drafts configDraftEditor, source adaptiveConfig, change configmap.PeerDraft) (configmap.Draft, string, error) {
	fresh := configmap.Draft{Peers: []configmap.PeerDraft{change}}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		return fresh, "", err
	}
	switch {
	case !current.Pending():
		return configmap.Draft{}, fmt.Sprintf(
			"Draft revision %d waits for a confirm or a rollback; nothing was saved.", current.Revision), nil
	case current.BaseHash != source.current.LogicalHash:
		return configmap.Draft{}, "The pending draft was written against other config files; nothing was saved." +
			" Apply it or roll it back first, then edit this peer.", nil
	}
	return mergePeerDraft(current.Changes, change), "", nil
}

// adaptiveDraftBlockers returns the updater's refusals for one change set. Nothing
// is written either way: the candidate is built in memory.
func (s *Server) adaptiveDraftBlockers(source adaptiveConfig, changes configmap.Draft) ([]string, error) {
	_, blockers, err := s.adaptiveEdits(source.parsed, changes)
	if err != nil {
		return nil, err
	}
	return blockers, nil
}

// adaptivePeerForm reads the files once and builds the page of one peer. A peer
// the files do not declare is errAdaptivePeerMissing; everything else that stops
// an edit is a sentence on the page, so the form still shows what it read.
func (s *Server) adaptivePeerForm(name string) (adaptivePeerFormView, error) {
	v := adaptivePeerFormView{Active: "peers", ReadOnly: s.readOnly, Name: name, Errs: map[string]string{}}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
		return v, nil
	}
	peer, found, problem := adaptivePeerByName(source, name)
	switch {
	case problem != "":
		v.Why = problem
		return v, nil
	case !found:
		return v, errAdaptivePeerMissing
	}
	state := adaptiveAuthorship(source)
	v.Where = peer.Span.String()
	v.Template = peer.Template
	v.Fields = adaptiveFieldsOf(peer)
	v.Unsupported = adaptiveConstructsOf(peer.Unsupported)
	v.PasswordOrigin = adaptivePeerPasswordOrigin(peer)
	for _, channel := range peer.Channels {
		v.Channels = append(v.Channels, channel.Family)
	}
	status, staged, ok, err := s.adaptiveStoredDraft(source)
	switch {
	case err != nil:
		v.Why = "The pending config draft cannot be read: " + err.Error()
	case ok:
		v.Draft = &status
	}
	local := adaptivePeerNeighborValue(&v, peer.Neighbor)
	multihop := adaptivePeerMultihopValue(&v, peer.Multihop, adaptiveStagedMultihop(staged, status, name), peer.Unsupported)
	if v.Why == "" {
		v.Why = adaptivePeerRefusal(state, v.Draft)
	}
	v.CanSave = v.Why == ""
	v.NeighborEditable = v.CanSave && local
	v.MultihopEditable = v.CanSave && multihop
	return v, nil
}

// A resolved or stale draft stages nothing an apply would write, so its number must
// not stand in for the files'.
func adaptiveStagedMultihop(staged map[string]configmap.PeerDraft, status adaptiveDraftStatus, name string) *int64 {
	if !status.Pending || status.Stale {
		return nil
	}
	return staged[name].Multihop
}

// Birdy rewrites only the numeric statement. Direct and the other unsupported shapes
// set the same hop count field, so the input stays read-only even when the model
// projects no number; a staged value must not suggest otherwise.
func adaptivePeerMultihopValue(v *adaptivePeerFormView, value configmap.ModelValue, staged *int64, unsupported []configmap.UnsupportedConstruct) bool {
	if construct, found := adaptiveUnsupportedMultihop(unsupported, value.Origin == configmap.OriginLocal); found {
		v.MultihopOrigin = adaptiveMultihopRefusal(construct)
		return false
	}
	if staged != nil {
		v.Multihop = strconv.FormatInt(*staged, 10)
		v.MultihopOrigin = "Staged in the pending draft; the same number or an empty field changes nothing."
		return true
	}
	switch value.Origin {
	case configmap.OriginLocal:
		v.Multihop = value.Value
		v.MultihopOrigin = "Stated in this peer block (" + value.Span.String() + "). An empty field keeps it."
	case configmap.OriginInherited:
		v.Multihop = value.Value
		v.MultihopOrigin = "Comes from template " + value.InheritedFrom + " (" + value.Span.String() +
			"); a number typed here overrides it, an empty field keeps the inherited value."
	default:
		v.MultihopOrigin = "The block states no multihop of its own; a number typed here adds one."
	}
	return true
}

func adaptiveMultihopRefusal(construct configmap.UnsupportedConstruct) string {
	if words := strings.Fields(construct.Text); len(words) != 0 && words[0] == "direct" {
		return "The session is direct; birdy does not rewrite that statement, so the hop count stays read-only."
	}
	return "The multihop statement is one birdy cannot rewrite: " + construct.Reason
}

// adaptiveUnsupportedMultihop finds a statement birdy cannot rewrite that sets the
// same hop count; BIRD folds direct and multihop into that one field. A template's
// statement stops mattering once the peer states its own value.
func adaptiveUnsupportedMultihop(constructs []configmap.UnsupportedConstruct, valueIsLocal bool) (configmap.UnsupportedConstruct, bool) {
	for _, construct := range constructs {
		if valueIsLocal && construct.Origin != configmap.OriginLocal {
			continue
		}
		words := strings.Fields(construct.Text)
		if len(words) != 0 && (words[0] == "multihop" || words[0] == "direct") {
			return construct, true
		}
	}
	return configmap.UnsupportedConstruct{}, false
}

// adaptivePeerNeighborValue fills the form's edit field from the peer's neighbor
// statement and names where the shown address comes from. It reports whether the
// address is the peer's own statement, which is the only one a draft can rewrite.
func adaptivePeerNeighborValue(v *adaptivePeerFormView, value configmap.ModelValue) bool {
	switch value.Origin {
	case configmap.OriginLocal:
		v.Neighbor = value.Value
		v.NeighborOrigin = "Stated in this peer block (" + value.Span.String() + ")."
		return true
	case configmap.OriginInherited:
		v.NeighborOrigin = "Comes from template " + value.InheritedFrom + " (" +
			value.Span.String() + "), so it cannot be changed here."
	case configmap.OriginUnsupported:
		v.NeighborOrigin = "The neighbor statement is one birdy cannot rewrite: " + value.Reason
	default:
		v.NeighborOrigin = "The peer block states no neighbor address of its own."
	}
	return false
}

// adaptivePeerPasswordOrigin names where the block's password comes from. It reads
// the statement's position and origin, never its value: the secret stays in the file.
func adaptivePeerPasswordOrigin(peer configmap.BGPSession) string {
	switch peer.Password.Origin {
	case configmap.OriginLocal:
		return "Stated in this peer block (" + peer.Password.Span.String() + ")."
	case configmap.OriginInherited:
		return "Comes from template " + peer.Password.InheritedFrom + " (" + peer.Password.Span.String() +
			"); a password typed here overrides it."
	}
	return "The block states no password of its own."
}

// adaptivePeerRefusal names what stops a save, or "" when the peer's own address
// can be rewritten.
func adaptivePeerRefusal(state authorship, draft *adaptiveDraftStatus) string {
	switch {
	case state != authOwned:
		return "The config files are not the ones birdy adopted (" + state.String() +
			"); peer editing stays read-only until they are adopted again."
	case draft != nil && !draft.Pending:
		return fmt.Sprintf("Draft revision %d waits for a confirm or a rollback; nothing is saved until it is resolved.",
			draft.Revision)
	}
	return ""
}

// adaptiveStoredDraft reads the draft the peer pages show and, when it is still
// pending, the peers it already changes, keyed by name. ok is false when the
// instance has no draft.
func (s *Server) adaptiveStoredDraft(source adaptiveConfig) (adaptiveDraftStatus, map[string]configmap.PeerDraft, bool, error) {
	drafts, err := s.adaptiveDraftSource()
	if err != nil {
		return adaptiveDraftStatus{}, nil, false, err
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		return adaptiveDraftStatus{}, nil, false, err
	}
	status := adaptiveDraftStatus{
		Revision: draft.Revision,
		Pending:  draft.Pending(),
		Stale:    draft.Pending() && draft.BaseHash != source.current.LogicalHash,
	}
	staged := make(map[string]configmap.PeerDraft, len(draft.Changes.Peers))
	if status.Pending {
		for _, peer := range draft.Changes.Peers {
			staged[peer.Name] = peer
		}
	}
	return status, staged, true, nil
}

// mergePeerDraft replaces this peer's change in a pending draft and keeps every
// other change: saving one peer must not discard what another page staged.
func mergePeerDraft(base configmap.Draft, change configmap.PeerDraft) configmap.Draft {
	merged := base
	merged.Peers = append([]configmap.PeerDraft(nil), base.Peers...)
	for at := range merged.Peers {
		if merged.Peers[at].Name == change.Name {
			merged.Peers[at] = mergePeerChange(merged.Peers[at], change)
			return merged
		}
	}
	merged.Peers = append(merged.Peers, change)
	return merged
}

// mergePeerChange folds two updates of one peer into the one to store: a field the
// new change leaves unset keeps the pending value, so saving another option does not
// silently drop a password the operator already staged. A create states its whole
// block, so it replaces the pending entry instead of inheriting from it.
func mergePeerChange(staged, change configmap.PeerDraft) configmap.PeerDraft {
	if staged.Kind != configmap.ChangeUpdate || change.Kind != configmap.ChangeUpdate {
		return change
	}
	merged := change
	merged.Neighbor = keepStagedValue(staged.Neighbor, change.Neighbor)
	merged.RemoteAS = keepStagedValue(staged.RemoteAS, change.RemoteAS)
	merged.SourceAddress = keepStagedValue(staged.SourceAddress, change.SourceAddress)
	merged.Password = keepStagedValue(staged.Password, change.Password)
	merged.Multihop = keepStagedValue(staged.Multihop, change.Multihop)
	merged.Passive = keepStagedValue(staged.Passive, change.Passive)
	merged.BFD = keepStagedValue(staged.BFD, change.BFD)
	merged.RRClient = keepStagedValue(staged.RRClient, change.RRClient)
	merged.TTLSecurity = keepStagedValue(staged.TTLSecurity, change.TTLSecurity)
	if len(change.Channels) == 0 {
		merged.Channels = staged.Channels
	}
	return merged
}

// keepStagedValue prefers the field this save carries and falls back to the one the
// draft already holds.
func keepStagedValue[T any](staged, change *T) *T {
	if change != nil {
		return change
	}
	return staged
}

// adaptivePeerByName finds the projection of one peer. A name the config declares
// twice gets a sentence instead: a draft addresses a block by name, so the
// updater refuses it and so does the form.
func adaptivePeerByName(source adaptiveConfig, name string) (peer configmap.BGPSession, found bool, problem string) {
	count := 0
	for _, candidate := range configmap.ProjectConfig(source.parsed).Peers {
		if candidate.Name != name {
			continue
		}
		peer = candidate
		count++
	}
	switch count {
	case 1:
		return peer, true, ""
	case 0:
		return configmap.BGPSession{}, false, ""
	}
	return configmap.BGPSession{}, false, "The config declares " + name +
		" more than once, so no draft can address it. Nothing can be saved for this peer."
}

// adaptivePeerRowOf renders one peer for the list.
func adaptivePeerRowOf(peer configmap.BGPSession) adaptivePeerRow {
	row := adaptivePeerRow{
		Name:        peer.Name,
		Where:       peer.Span.String(),
		Template:    peer.Template,
		Fields:      adaptiveFieldsOf(peer),
		Unsupported: adaptiveConstructsOf(peer.Unsupported),
	}
	for _, channel := range peer.Channels {
		row.Channels = append(row.Channels, channel.Family)
	}
	return row
}

// adaptiveFieldsOf lists the statements the peer block and its template supply,
// in the order a form shows them. The password is left out: the value in the
// config is the real session secret and the page goes to a browser.
func adaptiveFieldsOf(peer configmap.BGPSession) []adaptiveField {
	options := []struct {
		label  string
		value  configmap.ModelValue
		isFlag bool
	}{
		{label: "Neighbor", value: peer.Neighbor},
		{label: "Remote AS", value: peer.RemoteAS},
		{label: "Source address", value: peer.SourceAddress},
		{label: "Description", value: peer.Description},
		{label: "Multihop", value: peer.Multihop},
		{label: "Passive", value: peer.Passive, isFlag: true},
		{label: "BFD", value: peer.BFD, isFlag: true},
		{label: "RR client", value: peer.RRClient, isFlag: true},
		{label: "TTL security", value: peer.GTSM, isFlag: true},
	}
	out := make([]adaptiveField, 0, len(options))
	for _, option := range options {
		if option.value.Origin == 0 {
			continue
		}
		out = append(out, adaptiveFieldOf(option.label, option.value, option.isFlag))
	}
	return out
}

// adaptiveFieldOf renders one statement with its provenance. A bare switch has no
// text of its own, so its presence is its value.
func adaptiveFieldOf(label string, value configmap.ModelValue, isFlag bool) adaptiveField {
	field := adaptiveField{Label: label, Value: value.Value, Where: value.Span.String()}
	if isFlag && value.Origin != 0 {
		field.Value = "on"
	}
	switch value.Origin {
	case configmap.OriginLocal:
		field.Origin = "local"
	case configmap.OriginInherited:
		field.Origin = "from " + value.InheritedFrom
	default:
		field.Origin = "unsupported"
		field.Reason = value.Reason
	}
	return field
}

// adaptiveConstructsOf lists what birdy's model cannot carry. It stays read-only
// in the template: the draft updater has no edit shape for these statements. Session
// secrets are masked, so a statement birdy cannot rewrite still cannot leak one.
func adaptiveConstructsOf(constructs []configmap.UnsupportedConstruct) []adaptiveConstruct {
	out := make([]adaptiveConstruct, 0, len(constructs))
	for _, construct := range constructs {
		item := adaptiveConstruct{
			Text:   birdconf.MaskPasswords(construct.Text),
			Reason: construct.Reason,
			Where:  construct.Span.String(),
			Origin: "local",
		}
		if construct.Origin == configmap.OriginInherited {
			item.Origin = "from " + construct.InheritedFrom
		}
		out = append(out, item)
	}
	return out
}

// isAddress reports whether text is one IPv4 or IPv6 address, the shape the draft
// updater writes into a neighbor statement.
func isAddress(text string) bool {
	_, err := netip.ParseAddr(text)
	return err == nil
}
