package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdc"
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

type adaptivePeersView struct {
	Active   string
	ReadOnly bool
	Flash    string
	// Err stops the table: a config that cannot be parsed has no peers to show.
	Err       string
	Ownership string
	CanEdit   bool
	Polled    bool
	Peers     []adaptivePeerRow
	Draft     *adaptiveDraftStatus
	DraftErr  string
	DraftView string
}

// Adaptive switches peers.html off the model table. Adaptive mode keeps no model
// rows, so the native table would be empty.
func (v adaptivePeersView) Adaptive() bool { return true }

// adaptivePeerRow is one block in the overview. A cell whose value the files do not
// settle stays empty and carries the reason, so the table never shows a token or a
// zero it cannot stand behind.
type adaptivePeerRow struct {
	Name         string
	AFI          []string
	AFINote      string
	Neighbor     string
	NeighborNote string
	RemoteAS     string
	RemoteASNote string
	Live         protoRow
	LiveHref     string
	ConfigHref   string
	PendingEdit  bool
	// PendingRemoval marks a block the draft stages for removal; the files still declare it.
	PendingRemoval bool
	// SessionSwitchable offers a run-time switch for a session the last poll read
	// under this exact name; SessionEnabled picks which direction it offers.
	SessionSwitchable bool
	// SessionEnabled is BIRD's administrative answer, not the block's: a run-time
	// switch leaves the files untouched. A protocol it will not start rests at "down";
	// one it runs reads "start" until the session establishes.
	SessionEnabled bool
}

// adaptiveField is one statement as the config writes it. Origin is "local",
// the template name or "unsupported"; Where is the file position to open.
type adaptiveField struct {
	Label  string
	Value  string
	Origin string
	Reason string
	Where  string
}

type adaptiveConstruct struct {
	Text   string
	Reason string
	Origin string
	Where  string
}

type adaptiveDraftStatus struct {
	Revision int64
	// Pending is false once an apply wrote the draft: it then waits for a confirm
	// or a rollback, and a save would replace the files that apply wrote.
	Pending bool
	// Stale marks a draft authored against other files than the ones on disk, so
	// an apply refuses it.
	Stale bool
	// ViewToken is what a form posts back to name the draft and files it was
	// rendered from; it is set even when no draft exists.
	ViewToken string
}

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
	v.DraftView = status.ViewToken
	live, polled := s.adaptiveLiveSessions()
	v.Polled = polled
	for _, peer := range configmap.ProjectConfig(source.parsed).Peers {
		row := adaptivePeerRowOf(peer)
		if polled {
			row.Live = live[peer.Name]
			if row.Live.Name != "" {
				row.LiveHref = adaptiveSessionHref(peer.Name)
				// The link exists exactly where the session can be addressed by name.
				row.SessionSwitchable = row.LiveHref != ""
				row.SessionEnabled = row.Live.State != "down"
			}
		}
		if change, changed := staged[peer.Name]; changed {
			row.PendingEdit = true
			row.PendingRemoval = change.Kind == configmap.ChangeDelete
		}
		v.Peers = append(v.Peers, row)
	}
	render(w, s.log, "peers.html", v)
}

type adaptivePeerFormView struct {
	Active           string
	ReadOnly         bool
	Flash            string
	Name             string
	Where            string
	Template         string
	Neighbor         string
	NeighborOrigin   string
	NeighborEditable bool

	RemoteAS         string
	RemoteASOrigin   string
	RemoteASEditable bool

	SourceAddress         string
	SourceAddressOrigin   string
	SourceAddressEditable bool

	Multihop         string
	MultihopOrigin   string
	MultihopEditable bool
	Switches         []adaptivePeerSwitch
	ChannelFilters   []adaptiveChannelFilterField
	ChannelLimits    []adaptiveChannelLimitField
	ChannelOptions   []adaptiveChannelOptions
	DraftView        string
	// PasswordOrigin says where the block's password comes from. Its value never
	// enters the page: it is the session secret and the page goes to a browser.
	PasswordOrigin string
	// CanSave reports whether the files allow a draft at all. A field flag may still
	// be false, and a save then carries only the fields it can.
	CanSave     bool
	Why         string
	Err         string
	Fields      []adaptiveField
	Channels    []string
	Unsupported []adaptiveConstruct
	Draft       *adaptiveDraftStatus
	Errs        map[string]string
	Blockers    []string
}

const staleDraftViewRefusal = "The pending draft changed since this page was loaded; nothing was saved." +
	" Reload the page to work from the current draft."

// errAdaptivePeerMissing reports a name the config files do not declare. The page
// answers 404, the way a name the model does not hold does.
var errAdaptivePeerMissing = errors.New("adaptive peer not found")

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
	shown, valid := adaptiveShownView(r)
	if !valid {
		http.Error(w, "The form does not name the draft view it was loaded with. Reload the peer page.", http.StatusBadRequest)
		return
	}
	if r.PathValue("name") == "" {
		s.saveAdaptivePeerCreate(w, r, shown)
		return
	}
	s.saveAdaptivePeerEdit(w, r, shown)
}

// adaptiveShownView reads the draft view token the posted form was rendered with. A
// missing or malformed value is invalid rather than "no draft", so a form from
// before this field existed cannot pass as one that saw no draft.
func adaptiveShownView(r *http.Request) (string, bool) {
	token := r.PostFormValue("draftView")
	return token, adaptiveDraftViewShape.MatchString(token)
}

// saveAdaptivePeerEdit stages one peer's changed fields. A field the page cannot
// write is not part of the change, so saving the other one never copies an inherited
// neighbor into the peer.
func (s *Server) saveAdaptivePeerEdit(w http.ResponseWriter, r *http.Request, shown string) {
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
	if adaptivePeerFormChangesNothing(change) {
		s.flashRedirect(w, r, "/peers", "The form changed nothing on "+name+"; nothing was saved.", false)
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
		render(w, s.log, "adaptive_peer_form.html", v)
		return
	}
	s.flashRedirect(w, r, "/peers", fmt.Sprintf(
		"Saved a pending change to %s (draft revision %d). Review it under Changes and apply it there.",
		name, outcome.Revision), false)
}

func adaptivePeerFormChangesNothing(change configmap.PeerDraft) bool {
	return change.Neighbor == nil && change.RemoteAS == nil && change.SourceAddress == nil &&
		change.Multihop == nil && adaptivePeerSwitchesUnchanged(change) && change.Password == nil && len(change.Channels) == 0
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
	if v.RemoteASEditable {
		remoteAS, problem := adaptiveRemoteASDraft(v.RemoteAS, r.FormValue("remoteAS"))
		if problem != "" {
			v.Errs["remoteAS"] = problem
			return change, false
		}
		change.RemoteAS = remoteAS
	}
	if v.SourceAddressEditable {
		address, problem := adaptiveSourceAddressDraft(v.SourceAddress, r.FormValue("sourceAddress"))
		if problem != "" {
			v.Errs["sourceAddress"] = problem
			return change, false
		}
		change.SourceAddress = address
	}
	if v.MultihopEditable {
		multihop, problem := adaptiveMultihopDraft(v.Multihop, r.FormValue("multihop"))
		if problem != "" {
			v.Errs["multihop"] = problem
			return change, false
		}
		change.Multihop = multihop
	}
	switched, switchesValid := adaptiveSwitchValues(r, v.Errs)
	if !switchesValid {
		return change, false
	}
	adaptivePeerSwitchChanges(switched, v.Switches, &change)
	channels, valid := adaptiveChannelFilterChanges(r, v)
	if !valid {
		return change, false
	}
	if channels, valid = adaptiveChannelLimitChanges(r, v, channels); !valid {
		return change, false
	}
	change.Channels = channels
	if password := r.FormValue("password"); password != "" {
		change.Password = &password
	}
	return change, true
}

type adaptiveSaveOutcome struct {
	Err      string
	Why      string
	Blockers []string
	Revision int64
}

// staged is a save that has not happened: one peer change checked against the files,
// with the draft source that would store it and the candidate the change set builds.
// Reading the block out of such a candidate is what the live preview does instead of
// storing it.
type adaptiveStagedChange struct {
	source    adaptiveConfig
	drafts    configDraftEditor
	changes   configmap.Draft
	candidate adaptiveCandidate
}

// stagedPeerChange checks one change against the files as they stand now and builds
// the candidate an apply would write. The files are parsed again here, so the draft is
// authored against exactly the config its base hash names. Nothing is written to disk
// or to the model; a refusal is an outcome, never an error.
//
// shown is the draft view token the submitting page rendered, checked under the same
// lock that stores the save so a stale tab cannot overwrite a newer draft. nil skips
// the check, for the federation PUT whose body carries no view of the draft.
func (s *Server) stagedPeerChange(change configmap.PeerDraft, shown *string) (adaptiveStagedChange, adaptiveSaveOutcome, error) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Err: err.Error()}, nil
	}
	if state := adaptiveAuthorship(source); state != authOwned {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Why: "The config files changed while this page was open (" + state.String() +
			"); nothing was saved. Reload the page to work from the files as they stand."}, nil
	}
	drafts, err := s.adaptiveDraftSource()
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	changes, refusal, err := adaptivePeerChanges(drafts, source, change, shown)
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	if refusal != "" {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Why: refusal}, nil
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, changes)
	if err != nil {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{}, err
	}
	if len(blockers) != 0 {
		return adaptiveStagedChange{}, adaptiveSaveOutcome{Blockers: blockers}, nil
	}
	return adaptiveStagedChange{source: source, drafts: drafts, changes: changes, candidate: candidate}, adaptiveSaveOutcome{}, nil
}

// saveAdaptivePeerChange checks one change against the files as they stand now and
// stores it. Nothing is written to disk or to the model: the draft is what an apply
// under Changes turns into files.
func (s *Server) saveAdaptivePeerChange(r *http.Request, change configmap.PeerDraft, shown *string) (adaptiveSaveOutcome, error) {
	staged, outcome, err := s.stagedPeerChange(change, shown)
	if err != nil || outcome.Err != "" || outcome.Why != "" || len(outcome.Blockers) != 0 {
		return outcome, err
	}
	saved, err := staged.drafts.SaveDraft(staged.changes, staged.source.current.LogicalHash)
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
	if change.Kind == configmap.ChangeDelete {
		return message + " removed"
	}
	if change.Neighbor != nil {
		message += " neighbor " + *change.Neighbor
	}
	if change.RemoteAS != nil {
		message += fmt.Sprintf(" remote as %d", *change.RemoteAS)
	}
	if change.SourceAddress != nil {
		message += " source address " + *change.SourceAddress
	}
	if change.Multihop != nil {
		message += fmt.Sprintf(" multihop %d", *change.Multihop)
	}
	message += adaptiveSwitchAudit(change)
	message += adaptiveChannelAudit(change.Channels)
	if change.CloneSource != nil {
		message += " cloned from " + *change.CloneSource
	}
	return message
}

// adaptivePeerChanges returns the change set to save: this peer's change alone, or
// the pending draft with this peer's entry merged, so another page's staged change
// and an earlier field of this peer both survive. A refusal names why nothing may be
// saved.
func adaptivePeerChanges(drafts configDraftEditor, source adaptiveConfig, change configmap.PeerDraft, shown *string) (configmap.Draft, string, error) {
	fresh := configmap.Draft{Peers: []configmap.PeerDraft{change}}
	current, ok, err := drafts.CurrentDraft()
	if err != nil {
		return fresh, "", err
	}
	if shown != nil {
		view, err := adaptiveDraftViewToken(current, ok, source.current.LogicalHash)
		if err != nil {
			return fresh, "", err
		}
		if *shown != view {
			return configmap.Draft{}, staleDraftViewRefusal, nil
		}
	}
	if !ok {
		return fresh, "", nil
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
	v.ChannelOptions = adaptiveChannelOptionsOf(peer)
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
	v.DraftView = status.ViewToken
	active := adaptiveActivePeerDraft(staged, status, name)
	local := adaptivePeerNeighborValue(&v, peer.Neighbor)
	remoteAS := adaptivePeerRemoteASValue(&v, peer.RemoteAS, active.RemoteAS, peer.Unsupported)
	sourceAddress := adaptivePeerSourceAddressValue(&v, peer.SourceAddress, active.SourceAddress)
	multihop := adaptivePeerMultihopValue(&v, peer.Multihop, active.Multihop, peer.Unsupported)
	if v.Why == "" {
		v.Why = adaptivePeerRefusal(state, v.Draft)
	}
	v.CanSave = v.Why == ""
	v.NeighborEditable = v.CanSave && local
	v.RemoteASEditable = v.CanSave && remoteAS
	v.SourceAddressEditable = v.CanSave && sourceAddress
	v.MultihopEditable = v.CanSave && multihop
	v.Switches = adaptivePeerSwitchFields(peer, active, v.CanSave)
	v.ChannelFilters = adaptiveChannelFilterFields(peer, active.Channels, v.CanSave)
	v.ChannelLimits = adaptiveChannelLimitFields(peer, active.Channels, v.CanSave)
	return v, nil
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

// Reads the statement's position and origin, never its value: the secret stays in
// the file.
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
	if err != nil {
		return adaptiveDraftStatus{}, nil, false, err
	}
	view, err := adaptiveDraftViewToken(draft, ok, source.current.LogicalHash)
	if err != nil || !ok {
		return adaptiveDraftStatus{ViewToken: view}, nil, false, err
	}
	status := adaptiveDraftStatus{
		Revision:  draft.Revision,
		Pending:   draft.Pending(),
		Stale:     draft.Pending() && draft.BaseHash != source.current.LogicalHash,
		ViewToken: view,
	}
	staged := make(map[string]configmap.PeerDraft, len(draft.Changes.Peers))
	if status.Pending {
		for _, peer := range draft.Changes.Peers {
			staged[peer.Name] = peer
		}
	}
	return status, staged, true, nil
}

// adaptiveActivePeerDraft is the one peer entry both the multihop and the channel
// fields may show as staged. A resolved or stale draft stages nothing an apply
// would write, so it yields the zero entry instead of standing in for the files.
func adaptiveActivePeerDraft(staged map[string]configmap.PeerDraft, status adaptiveDraftStatus, name string) configmap.PeerDraft {
	if !status.Pending || status.Stale {
		return configmap.PeerDraft{}
	}
	return staged[name]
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
	merged.Channels = mergeChannelDrafts(staged.Channels, change.Channels)
	return merged
}

// mergeChannelDrafts joins by family and then per option, because a channel draft
// states only the options it changes and replacing the list would drop the rest.
func mergeChannelDrafts(staged, change []configmap.ChannelDraft) []configmap.ChannelDraft {
	merged := append([]configmap.ChannelDraft(nil), staged...)
	for _, draft := range change {
		at := slices.IndexFunc(merged, func(held configmap.ChannelDraft) bool { return held.Family == draft.Family })
		if at < 0 {
			merged = append(merged, draft)
			continue
		}
		held := &merged[at]
		held.Import, held.RemoveImport = keepStagedOption(held.Import, held.RemoveImport, draft.Import, draft.RemoveImport)
		held.Export, held.RemoveExport = keepStagedOption(held.Export, held.RemoveExport, draft.Export, draft.RemoveExport)
		held.ImportLimit, held.RemoveImportLimit = keepStagedOption(held.ImportLimit, held.RemoveImportLimit, draft.ImportLimit, draft.RemoveImportLimit)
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

// keepStagedOption lets the save that sets or removes an option replace what the
// draft holds for it, so a removal and a new value never stand side by side.
func keepStagedOption[T any](staged *T, stagedRemoved bool, change *T, changeRemoved bool) (*T, bool) {
	if change != nil || changeRemoved {
		return change, changeRemoved
	}
	return staged, stagedRemoved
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

func adaptivePeerRowOf(peer configmap.BGPSession) adaptivePeerRow {
	row := adaptivePeerRow{
		Name:       peer.Name,
		AFINote:    adaptiveChannelNote(peer),
		ConfigHref: adaptiveConfigHref(peer.Name),
	}
	row.Neighbor, row.NeighborNote = adaptiveNeighborValue(peer)
	row.RemoteAS, row.RemoteASNote = adaptiveRemoteASLabel(peer)
	for _, channel := range peer.Channels {
		row.AFI = append(row.AFI, channel.Family)
	}
	return row
}

// adaptiveLiveSessions indexes the BGP protocols the last successful poll read.
// ok is false when there is none: the overview may then name no session and show no
// count, because the snapshot after a failed poll repeats the reading before it.
// Infrastructure protocols stay out: a device or kernel protocol can carry the name
// of a peer without being that peer's session.
func (s *Server) adaptiveLiveSessions() (map[string]protoRow, bool) {
	snap := s.poller.Snapshot()
	if snap.Err != nil || snap.UpdatedAt.IsZero() {
		return nil, false
	}
	rows, _, _ := buildProtoRows(snap)
	live := make(map[string]protoRow, len(rows))
	for _, row := range rows {
		if row.IsBGP() {
			live[row.Name] = row
		}
	}
	return live, true
}

// adaptiveSessionHref is where a peer's live session lives. The singular path keeps
// a block named "new" or "templates" from landing on the literal routes under
// /peers, and the detail query decides which names it can answer for at all.
func adaptiveSessionHref(name string) string {
	if birdc.ValidateProtocolName(name) != nil {
		return ""
	}
	return "/peer/" + url.PathEscape(name)
}

// adaptiveConfigHref is the page of the block's own statements. It reads them even
// where the files allow no save, so it is the one link every peer has.
func adaptiveConfigHref(name string) string {
	return "/peers/" + url.PathEscape(name) + "/edit"
}

// adaptiveNeighborValue is the address the block and its template give the session.
// A value the model could not read is not shown: the token behind it is no address.
func adaptiveNeighborValue(peer configmap.BGPSession) (address, note string) {
	switch peer.Neighbor.Origin {
	case configmap.OriginLocal, configmap.OriginInherited:
		return peer.Neighbor.Value, ""
	case configmap.OriginUnsupported:
		return "", peer.Neighbor.Reason
	}
	return "", peer.InheritanceProblem
}

// adaptiveRemoteASLabel is the AS the block and its template state. birdy's model
// stores it as a number, so a symbolic constant is shown as written and says why it
// is unresolved, while any other expression stays unshown: "as (702)" leaves the
// token "(" behind, which is no AS.
func adaptiveRemoteASLabel(peer configmap.BGPSession) (label, note string) {
	switch peer.RemoteAS.Origin {
	case configmap.OriginLocal, configmap.OriginInherited:
		return "AS" + peer.RemoteAS.Value, ""
	case configmap.OriginUnsupported:
		if birdc.SymbolName(peer.RemoteAS.Value) {
			return peer.RemoteAS.Value, peer.RemoteAS.Reason
		}
		return "", peer.RemoteAS.Reason
	}
	return "", peer.InheritanceProblem
}

// adaptiveChannelNote names why the block may declare address families the AFI
// column does not list: birdy has a channel only for a plain "ipv4" or "ipv6"
// statement, and a template it could not resolve may hold others.
func adaptiveChannelNote(peer configmap.BGPSession) string {
	if peer.InheritanceProblem != "" {
		return peer.InheritanceProblem
	}
	for _, construct := range peer.Unsupported {
		if adaptiveChannelStatement(construct.Text) {
			return construct.Reason
		}
	}
	return ""
}

// adaptiveChannelHeads are the channel blocks BIRD accepts beside the plain ipv4
// and ipv6 blocks birdy's model carries: bgp_afi in BIRD 3.3.4's proto/bgp/config.Y.
var adaptiveChannelHeads = []string{"ipv4 multicast", "ipv6 multicast", "ipv4 mpls", "ipv6 mpls"}

// adaptiveChannelStatement reports whether the statement opens a channel the model
// has none for. BIRD gives these heads no other meaning in a protocol block, so the
// words alone identify the declaration.
func adaptiveChannelStatement(text string) bool {
	return slices.Contains(adaptiveChannelHeads, strings.Join(strings.Fields(text), " "))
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

// A bare switch has no text of its own, so its presence is its value.
func adaptiveFieldOf(label string, value configmap.ModelValue, isFlag bool) adaptiveField {
	field := adaptiveField{Label: label, Value: value.Value, Where: value.Span.String()}
	if isFlag && value.Origin != 0 && value.Value == "" {
		field.Value = "on"
	}
	switch value.Origin {
	case configmap.OriginLocal:
		field.Origin = "local"
	case configmap.OriginInherited:
		field.Origin = value.InheritedFrom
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
			item.Origin = construct.InheritedFrom
		}
		out = append(out, item)
	}
	return out
}

// The draft updater writes only a single address into a neighbor statement.
func isAddress(text string) bool {
	_, err := netip.ParseAddr(text)
	return err == nil
}
