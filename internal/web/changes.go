package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/renderinput"
	"github.com/valcryst/birdy-ng/internal/store"
)

type changesView struct {
	remoteState

	Active   string `json:"-"`
	ReadOnly bool   `json:"-"`
	Flash    string `json:"-"`

	// Tab is which panel the page opens on: "config" or "diff".
	Tab string `json:"-"`

	// ConfigMode is the mode this instance runs in: native, where birdy renders the
	// whole config, or adaptive, where the operator's own files are the source of
	// truth. The UI shows it and offers no switch; changing it is a local admin
	// command.
	ConfigMode string `json:"configMode"`

	// Apply state. Ownership is birdy's relationship to the file on disk; the
	// adaptive view reports owned, because its files on disk are the reference.
	// Pending is a live armed reconfigure awaiting confirm.
	Ownership      string `json:"ownership"` // owned | absent | foreign | edited
	Pending        bool   `json:"pending"`
	PendingSecs    int    `json:"pendingSecs"` // seconds left before the auto-revert fires
	PendingMessage string `json:"pendingMessage"`
	InSync         bool   `json:"inSync"` // on-disk file already matches the candidate
	ApplyTimeout   int    `json:"applyTimeout"`
	// LiveSessions is the current BGP session states, shown on a pending apply so
	// the operator can see the effect before deciding to confirm.
	LiveSessions []protoRow `json:"liveSessions"`
	// Regressed names sessions that were established when the pending config was
	// applied but are not established now — the signal to roll back.
	Regressed []string `json:"regressed"`

	// Candidate is the config birdy would write, secrets masked. Its text stays
	// off the wire; the token read carries the candidate's state.
	Candidate      string          `json:"-"`
	CandidateLines []candidateLine `json:"-"`
	// RenderErr is set when the model cannot produce a valid config at all
	// (no router id, no local ASN, a peer pointing at a mismatched set). In
	// adaptive mode it says why the config files cannot be read or written.
	RenderErr string `json:"renderErr"`
	// DraftErrs are the changes of a pending adaptive draft that the updater
	// refuses. They block an apply the same way a render error does.
	DraftErrs []string `json:"draftErrs"`
	// PendingDraft is the stored draft Changes offers to discard. It is nil when
	// no draft is pending and when an apply has already claimed it.
	PendingDraft *pendingDraftControl `json:"-"`

	LivePath       string          `json:"-"`
	LiveErr        string          `json:"liveErr"` // why the running config could not be read
	Hunks          []birdconf.Hunk `json:"-"`
	remoteDiffSafe bool
	Added          int  `json:"added"`
	Removed        int  `json:"removed"`
	Identical      bool `json:"identical"`
	// Files is the same diff attributed to each rendered unit of the config, so a
	// giant file becomes a browsable tree of per-section changes.
	Files []birdconf.FileChange `json:"-"`

	Check    birdconf.CheckResult `json:"check"`
	Warnings []birdconf.Warning   `json:"warnings"`

	// WouldRemove are BGP sessions BIRD is running now that have no matching peer
	// in birdy's model — applying the whole-file config would tear them down. The
	// headline signal that the model does not yet match the router.
	WouldRemove []protoRow `json:"wouldRemove"`

	PeerCount   int `json:"peerCount"`
	SetCount    int `json:"setCount"`
	PolicyCount int `json:"policyCount"`

	// Structures are the constructs the model cannot carry, grouped by rubric and
	// kind; each finding carries the code the modal quotes. They stay off the
	// wire: a federation peer reads this router's change state, not its config
	// layout.
	Structures structureCategories `json:"-"`

	// CandidateHash hashes the config birdy would write with the real passwords,
	// and RunningHash the file on disk, so a reader on another router can see a
	// divergence without either text leaving this one.
	CandidateHash string `json:"candidateHash"`
	RunningHash   string `json:"runningHash"`

	// RemoteTarget is the selected target's own capabilities and redacted
	// preview. It stays off the wire: /api/changes carries this instance's state.
	RemoteTarget *remoteTargetView `json:"-"`
}

// Adaptive reports whether this view was built from the operator's own config
// files instead of birdy's rendered one. Templates key their wording off it.
func (v changesView) Adaptive() bool { return v.ConfigMode == store.ConfigModeAdaptive }

// Dangers counts the lint findings that describe a session which will not do
// what its author intended.
func (v changesView) Dangers() int {
	n := 0
	for _, w := range v.Warnings {
		if w.Severity == birdconf.SeverityDanger {
			n++
		}
	}
	return n
}

// ChangedFiles counts the rendered sections that differ from the running config.
func (v changesView) ChangedFiles() int {
	n := 0
	for _, f := range v.Files {
		if f.Status != "unchanged" {
			n++
		}
	}
	return n
}

// EstablishedAtRisk counts the would-be-removed sessions that are established
// right now — the ones actually carrying traffic.
func (v changesView) EstablishedAtRisk() int {
	n := 0
	for _, row := range v.WouldRemove {
		if row.Up {
			n++
		}
	}
	return n
}

// sessionsWouldRemove lists the BGP protocols BIRD is running that have no peer
// of the same name in the model. Because birdy renders the whole config and one
// peer becomes one `protocol bgp <name>`, any live BGP session the model does
// not name would be removed on apply — the classic footgun of pointing birdy at
// a router whose sessions it has not modelled yet.
func (s *Server) sessionsWouldRemove(peers []store.Peer) []protoRow {
	have := make(map[string]bool, len(peers))
	for _, p := range peers {
		have[p.Name] = true
	}
	return s.sessionsMissingFrom(have)
}

// sessionsMissingFrom is sessionsWouldRemove for a config that names its BGP
// protocols directly, which is what an adaptive candidate does: every live session
// whose name is not in present would be removed by writing that config.
func (s *Server) sessionsMissingFrom(present map[string]bool) []protoRow {
	var out []protoRow
	for _, row := range s.liveStates() {
		if row.IsBGP() && !present[row.Name] {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Server) renderInput(mask bool) (birdconf.Input, string, error) {
	return renderinput.BuildInput(s.store, mask)
}

// The page never falls back to this instance's candidate when the target cannot
// answer.
const remoteChangesFailure = "Could not read the remote change state: "

var errRemoteChangesPayload = errors.New("the remote Birdy returned invalid change state")

// A list may be null (the empty state), but a null fact would read as an answer:
// pending=false says no apply waits, a null check leaves OK=false ("rejected").
var changesPayload = payloadShape{
	keys: []string{
		"renderErr", "check", "warnings", "wouldRemove", "ownership", "inSync", "pending",
		"pendingSecs", "liveSessions", "regressed", "peerCount", "setCount", "policyCount",
		"candidateHash", "runningHash",
	},
	strict: []string{
		"renderErr", "check", "ownership", "inSync", "pending", "pendingSecs",
		"peerCount", "setCount", "policyCount", "candidateHash", "runningHash",
	},
	rows: []string{"warnings", "wouldRemove", "liveSessions", "regressed"},
}

// The page and the token read share this builder, so a central Birdy sees exactly
// what the operator standing on this router sees.
//
// It dispatches on the stored config mode: native renders a candidate from the
// model, adaptive edits the operator's files. Both start from the same pending
// reconcile, so the page never shows an apply that BIRD already reverted.
func (s *Server) buildChangesView(r *http.Request) (changesView, error) {
	// An armed reconfigure that BIRD already auto-reverted is recorded here, so
	// the page never shows a pending apply that is really over. Under the apply
	// lock, since it mutates the pending record a concurrent apply also touches.
	s.applyMu.Lock()
	reconcileErr := s.reconcilePending()
	s.applyMu.Unlock()
	if reconcileErr != nil {
		s.log.Error("reconcile pending", "error", reconcileErr)
	}
	mode, err := s.configMode()
	if err != nil {
		return changesView{}, err
	}
	if mode == store.ConfigModeAdaptive {
		return s.buildAdaptiveChangesView(r)
	}
	return s.buildNativeChangesView(r)
}

// buildNativeChangesView shows the config birdy would render from its model and how
// it differs from what bird.conf holds.
func (s *Server) buildNativeChangesView(r *http.Request) (changesView, error) {
	v := changesView{
		Active:       "changes/candidate",
		ReadOnly:     s.readOnly,
		LivePath:     s.birdConfPath,
		Tab:          tabParam(r, "config", "diff"),
		ApplyTimeout: s.applyTimeout,
		ConfigMode:   store.ConfigModeNative,
	}
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return changesView{}, fmt.Errorf("get settings: %w", err)
	}
	auth, onDisk, err := s.birdConfState(settings.AppliedConfigHash)
	if err != nil {
		s.log.Error("read bird.conf state", "error", err)
		v.Ownership = "unknown"
	} else {
		v.Ownership = auth.String()
	}
	v.RunningHash = onDisk
	s.fillPendingState(&v)
	if err := s.fillNativeDiff(r, &v); err != nil {
		return changesView{}, err
	}
	return v, nil
}

// fillNativeDiff renders the model masked for the browser, lints it, diffs it against
// the running file and hashes the unmasked candidate for the apply panel.
func (s *Server) fillNativeDiff(r *http.Request, v *changesView) error {
	// Everything bound for a browser has its secrets masked. Applying renders
	// again, unmasked, straight to disk.
	in, reason, err := s.renderInput(true)
	if err != nil {
		return fmt.Errorf("build render input: %w", err)
	}
	v.PeerCount, v.SetCount, v.PolicyCount = len(in.Peers), len(in.PrefixSets), len(in.Policies)
	if reason != "" {
		v.RenderErr = reason
		return nil
	}

	// Lint before rendering: a config that fails to render still has findings
	// worth showing, and bird -p will never catch a route leak.
	v.Warnings = birdconf.Lint(in)

	// What applying would tear down: BGP sessions BIRD runs now that the model
	// does not include. This is the adoption trap made visible.
	v.WouldRemove = s.sessionsWouldRemove(in.Peers)

	candidate, err := birdconf.Config(in)
	if err != nil {
		v.RenderErr = err.Error()
		return nil
	}
	v.Candidate = candidate
	v.CandidateLines = candidateLines(candidate)

	// bird -p on the masked candidate still proves the syntax: the password is
	// a string literal either way.
	v.Check = birdconf.Check(r.Context(), s.birdBinary, candidate)

	s.fillNativeFileDiff(v, in, candidate)
	return nil
}

// fillNativeFileDiff diffs the masked candidate against the logical config on disk,
// attributes it to the rendered sections and hashes the unmasked candidate.
func (s *Server) fillNativeFileDiff(v *changesView, in birdconf.Input, candidate string) {
	// The on-disk side is the logical config: for a split layout, the birdy.d
	// includes reconstructed in order; for a single file, bird.conf itself.
	live, liveExists, liveErr := s.readLogicalConfig()
	switch {
	case errors.Is(liveErr, fs.ErrPermission):
		v.LiveErr = "birdy cannot read the config (permission denied)."
	case liveErr != nil:
		v.LiveErr = liveErr.Error()
	case !liveExists:
		v.LiveErr = "No config at this path yet. The whole candidate would be new."
	}

	// The live file holds real passwords; the candidate holds masked ones. A
	// naive diff would report a change on every password line forever, and
	// would print the running secret into the browser. Mask the live side the
	// same way, and tell the user that password values are not compared.
	liveText := birdconf.MaskPasswords(live)

	v.Hunks = birdconf.Diff(liveText, candidate, 3)
	v.Added, v.Removed = birdconf.Stat(v.Hunks)
	v.Identical = liveErr == nil && liveExists && len(v.Hunks) == 0

	// The same diff, attributed to each rendered section, for the file browser.
	// Uses the masked input so its candidate matches the masked live side exactly.
	if files, ferr := birdconf.SectionDiff(liveText, in, 3); ferr == nil {
		v.Files = files
	} else {
		s.log.Warn("section diff failed", "error", ferr)
	}

	// The apply panel's "in sync" compares the REAL config to the file on disk,
	// not the masked diff, which would hide a changed password. Re-render the
	// same model unmasked (no extra database work) purely to hash it.
	unmasked := in
	unmasked.MaskSecrets = false
	if realCfg, rerr := birdconf.Config(unmasked); rerr == nil {
		_, liveMaskErr := birdcfg.MaskConfigSecrets(live)
		_, candidateMaskErr := birdcfg.MaskConfigSecrets(realCfg)
		v.remoteDiffSafe = liveErr == nil && liveMaskErr == nil && candidateMaskErr == nil
		v.CandidateHash = hashBytes([]byte(realCfg))
		v.InSync = v.Ownership == "owned" && v.RunningHash == v.CandidateHash
	}
}

func (s *Server) selectedChangesView(r *http.Request) (changesView, error) {
	id := selectedInstanceID(r)
	if id == 0 {
		return s.buildChangesView(r)
	}
	v := changesView{Active: "changes/candidate", remoteState: remoteState{Remote: true}}
	if err := s.remoteChanges(r, id, &v); err != nil {
		v.RemoteErr = remoteChangesFailure + err.Error()
	}
	return v, nil
}

func (s *Server) remoteChanges(r *http.Request, id int64, v *changesView) error {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
	}
	if err != nil || !ok {
		return errRemoteInstanceGone
	}
	// The page makes three reads of the target now: its change state, its
	// capabilities and its redacted preview. Two of them make the target parse
	// its own config, so the budget is wider than one dashboard read.
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchChanges(ctx)
	if err != nil {
		return err
	}
	if err := checkPayload(body, changesPayload); err != nil {
		s.log.Error("incomplete remote change state", "instance", id, "error", err)
		return errRemoteChangesPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote change state", "instance", id, "error", err)
		return errRemoteChangesPayload
	}
	// What the target allows decides whether this page offers a write at all:
	// its read-only mode and config mode are reported by the target itself, so
	// the central never assumes either.
	return s.fillRemoteTarget(ctx, instance, v)
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedChangesView(r)
	if err != nil {
		s.serverError(w, "read the changes page", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	render(w, s.log, "changes.html", v)
}

// The candidate text itself stays here: unmasked it holds real session passwords,
// and it needs its own masking path before it may travel.
func (s *Server) apiChanges(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedChangesView(r)
	if err != nil {
		s.serverError(w, "read the change state", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	if viaToken(r) {
		v.withholdLocalDiagnostics()
	}
	writeJSON(w, v)
}

// pendingSeconds is how long an armed apply has left before BIRD reverts it.
func pendingSeconds(pending store.ConfigVersion) int {
	if pending.Deadline.IsZero() {
		return 0
	}
	left := int(time.Until(pending.Deadline).Seconds())
	if left < 0 {
		return 0
	}
	return left
}

func (s *Server) fillPendingState(v *changesView) {
	if pending, ok, err := s.store.PendingConfigVersion(); err == nil && ok {
		v.Pending = true
		v.PendingMessage = pending.Message
		v.PendingSecs = pendingSeconds(pending)
		// Show the live session states so the operator can judge the apply's
		// effect — did the sessions stay up? — before confirming it.
		live := s.liveStates()
		for _, row := range live {
			if row.IsBGP() {
				v.LiveSessions = append(v.LiveSessions, row)
			}
		}
		sort.Slice(v.LiveSessions, func(i, j int) bool { return v.LiveSessions[i].Name < v.LiveSessions[j].Name })

		// Compare against the sessions that were up when this was applied: any
		// that were established then and are not now have regressed.
		for _, name := range strings.Split(pending.BaselineSessions, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if row, ok := live[name]; !ok || !row.Up {
				v.Regressed = append(v.Regressed, name)
			}
		}
		sort.Strings(v.Regressed)
	}
}
