package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

const (
	// applyOutcomeKey marks a request whose apply flow answers the API instead
	// of a browser.
	applyOutcomeKey ctxKey = 3
	// expectedHashKey carries the candidate hash the operator previewed to the
	// gate that compares it with the candidate about to be staged.
	expectedHashKey ctxKey = 4
)

type applyOutcome struct {
	publicMessage string
	pendingID     int64
}

// applyOutcomeFor is nil for a browser request, which is what keeps the flow's
// redirect and flash behaviour unchanged there.
func applyOutcomeFor(r *http.Request) *applyOutcome {
	out, _ := r.Context().Value(applyOutcomeKey).(*applyOutcome)
	return out
}

// expectedCandidateHash is "" for a browser, whose apply flow has no preview.
func expectedCandidateHash(r *http.Request) string {
	hash, _ := r.Context().Value(expectedHashKey).(string)
	return hash
}

// applyCandidate is one config on its way to BIRD: the logical text, how it gets
// onto disk, and how the confirmed state gets back. Each mode builds its candidate
// with its own gates and its own prepare; the armed window and the version record
// after it are shared, so a mode cannot quietly lose the auto-revert bookkeeping.
type applyCandidate struct {
	logical   string // hashed, bird -p-checked and stored as the version
	filesJSON string // encoded layout, so recording the version cannot fail once BIRD is armed
	soft      bool   // reload filters instead of bouncing the sessions

	// backup is the native snapshot taken before the first write; "" when there was
	// no config. Adaptive keeps its file manifest in filesJSON instead.
	backup string

	// mode, format and target are recorded on the version row. They are what tells
	// a later confirm or rollback which writer put the files there.
	mode   string // store.ConfigModeNative or store.ConfigModeAdaptive
	format string // store.ConfigFileFormatRendered or store.ConfigFileFormatSource
	target string // BIRD release line the candidate was checked against, "" if unpinned

	// prepare writes the candidate onto disk in the layout its mode uses and sets
	// undo. On failure it returns the sentence the operator reads; the caller writes
	// nothing else.
	prepare func(c *applyCandidate) (message string, err error)

	// undo puts the confirmed config back on disk, and returns a warning suffix when
	// it could not. It is set by prepare.
	undo func() string
}

// armedApply is BIRD's answer to an armed apply plus what the steps around it
// learned. None of it exists before BIRD was asked: whether its reply arrived,
// and what the operator must be warned about.
type armedApply struct {
	deadline    time.Time // BIRD's revert deadline, counted from its answer
	unanswered  bool      // the reply was lost; BIRD may be running the config anyway
	reloadNote  string    // a peer could not be refreshed for a soft apply
	restoreWarn string    // the previous config did not make it back onto disk
}

func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.runApply(w, r)
}

// runApply is the apply flow both the browser and the API run; the caller holds
// applyMu, which is what serialises the candidate it checks with the one BIRD is
// armed with.
func (s *Server) runApply(w http.ResponseWriter, r *http.Request) {
	if !s.writeGuard(w) {
		return
	}
	release, ok := s.lockConfigOperation(w, r)
	if !ok {
		return
	}
	defer release()
	if !s.canStartApply(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	mode, err := s.configMode()
	if err != nil {
		s.serverError(w, "read the config mode", err)
		return
	}
	soft := r.FormValue("soft") == "on"
	var candidate *applyCandidate
	if mode == store.ConfigModeAdaptive {
		candidate, err = s.newAdaptiveCandidate(w, r, soft)
	} else {
		candidate, err = s.newNativeCandidate(w, r, soft)
	}
	if err != nil {
		s.serverError(w, "build the apply candidate", err)
		return
	}
	if candidate != nil {
		s.applyConfig(w, r, candidate)
	}
}

// newNativeCandidate renders the config from birdy's model and runs the gates that
// need nothing written. It returns nil after writing its own response.
func (s *Server) newNativeCandidate(w http.ResponseWriter, r *http.Request, soft bool) (*applyCandidate, error) {
	in, reason, err := s.renderInput(false) // real passwords: this is going to disk
	if err != nil {
		return nil, fmt.Errorf("build render input: %w", err)
	}
	if reason != "" {
		s.redirectChanges(w, r, reason)
		return nil, nil
	}
	if !s.acknowledgedRisks(w, r, in) {
		return nil, nil
	}
	set, err := birdconf.Files(in, s.configDir())
	if err != nil {
		s.redirectChanges(w, r, "The config cannot be rendered: "+err.Error())
		return nil, nil
	}
	return s.newApplyCandidate(w, r, set.Logical(), set, soft)
}

// checkCandidateHash stops an apply whose candidate is not the one the operator
// previewed. The API passes the preview's hash on the request; a browser apply
// has no preview and no expectation. It runs under applyMu on the candidate the
// very next step stages, so no other apply or preview can slip between.
func (s *Server) checkCandidateHash(w http.ResponseWriter, r *http.Request, candidate string) bool {
	want := expectedCandidateHash(r)
	if want == "" || hashBytes([]byte(candidate)) == want {
		return true
	}
	s.redirectChangesPublic(w, r, "The config changed since your preview, so nothing was written. Reload the preview and review it again.")
	return false
}

// acknowledgedRisks enforces the ackRisks gate: a config the linter flags as
// dangerous, or one that would take down live sessions, goes out only after the
// operator ticked the box. It writes its own response and reports false when the
// apply must stop.
func (s *Server) acknowledgedRisks(w http.ResponseWriter, r *http.Request, in birdconf.Input) bool {
	var dangers int
	for _, warning := range birdconf.Lint(in) {
		if warning.Severity == birdconf.SeverityDanger {
			dangers++
		}
	}
	wouldRemove := s.sessionsWouldRemove(in.Peers)
	if dangers == 0 && len(wouldRemove) == 0 {
		return true
	}
	if r.FormValue("ackRisks") == "on" {
		return true
	}
	s.redirectChangesPublic(w, r, "Review the serious findings and live sessions at risk, then explicitly acknowledge them before applying.")
	return false
}

// applyConfig stages a candidate, arms it with BIRD's auto-revert timeout, puts the
// confirmed config back on disk and records the pending version. The caller must
// have run its mode's gates and hold applyMu.
func (s *Server) applyConfig(w http.ResponseWriter, r *http.Request, c *applyCandidate) {
	if !s.checkCandidateHash(w, r, c.logical) {
		return
	}
	if !s.stageCandidate(w, r, c) {
		return
	}

	// From here birdy is mutating BIRD's running config: check, arm with the
	// auto-revert timeout, then reload filters. A dropped browser connection must
	// not abort this mid-flight: BIRD's armed timeout is the safety net, and
	// leaving a version unrecorded while BIRD holds a freshly-armed config is the
	// worst outcome. Detach from the request; birdc still bounds each call with its
	// own socket deadline, so this cannot hang.
	applyCtx := context.WithoutCancel(r.Context())
	armed, ok := s.armApplyCandidate(w, r, applyCtx, c)
	if !ok {
		return
	}
	// The trick that keeps disk and daemon consistent: BIRD now holds the new
	// config in memory (armed). Put the confirmed config back on disk, so if the
	// timeout fires, or anything restarts BIRD, disk still matches the config
	// BIRD reverts to. The new set lives in the version row until confirm.
	armed.restoreWarn = c.undo()
	s.recordArmedApply(w, r, c, armed)
}

// stageCandidate writes the candidate through its mode's writer. The writer captures
// what puts the confirmed state back, so a later failure anywhere in the pipeline can
// undo the files without knowing which mode wrote them.
func (s *Server) stageCandidate(w http.ResponseWriter, r *http.Request, c *applyCandidate) bool {
	message, err := c.prepare(c)
	if err != nil {
		// The usual native cause is that birdy cannot write to bird.conf's directory
		// (grant it, or run read-only). The message says which step failed.
		s.log.Error("write the config candidate", "mode", c.mode, "error", err)
		s.redirectChanges(w, r, message)
		return false
	}
	return true
}

// newApplyCandidate applies every gate that needs nothing but the config and the
// stored hash: birdy must own the file, a BIRD-3 daemon must accept the write
// path, the config must not be the one already running, the control socket must
// survive, and `bird -p` must parse it. A refusal writes its own response and
// returns nil; only an internal failure comes back as an error.
func (s *Server) newApplyCandidate(w http.ResponseWriter, r *http.Request, cfg string, set birdconf.FileSet, soft bool) (*applyCandidate, error) {
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	auth, onDisk, err := s.birdConfState(settings.AppliedConfigHash)
	if err != nil {
		return nil, fmt.Errorf("read bird.conf: %w", err)
	}
	if !auth.canApply() {
		s.redirectChanges(w, r, "birdy has not adopted this router. bird.conf was not written by birdy. Adopt it first.")
		return nil, nil
	}
	strict := s.bird3Writer()
	if strict != nil {
		if err := s.checkBird3Write(r.Context(), strict); err != nil {
			s.redirectChanges(w, r, "BIRD write blocked; nothing was written: "+err.Error())
			return nil, nil
		}
	}
	if onDisk == hashBytes([]byte(cfg)) {
		s.redirectChanges(w, r, "Already applied: the running config already matches this.")
		return nil, nil
	}
	if !s.checkApplyCandidate(w, r, cfg, strict) {
		return nil, nil
	}
	if err := s.nativeControlSocketCheck(cfg); err != nil {
		s.redirectChanges(w, r, "This config would cut birdy off the router, so nothing was written: "+err.Error()+".")
		return nil, nil
	}
	// Encoded before anything is touched, so it cannot fail once BIRD is armed.
	filesJSON, err := json.Marshal(set)
	if err != nil {
		return nil, fmt.Errorf("encode file set: %w", err)
	}
	return &applyCandidate{
		logical: cfg, filesJSON: string(filesJSON), soft: soft,
		mode: store.ConfigModeNative, format: store.ConfigFileFormatRendered,
		prepare: s.nativePrepare(set),
	}, nil
}

// nativePrepare snapshots bird.conf and its birdy.d files and writes the rendered
// set over them, keeping the snapshot as the way back.
func (s *Server) nativePrepare(set birdconf.FileSet) func(*applyCandidate) (string, error) {
	return func(c *applyCandidate) (string, error) {
		backup, err := s.snapshotConfig(time.Now())
		if err != nil {
			return "Could not back up the current config: " + err.Error(), err
		}
		if err := s.writeFileSet(set); err != nil {
			suffix := s.rollbackConfig(backup)
			return "Could not write to " + s.configDir() + ": " + err.Error() +
				". birdy needs write access to that directory." + suffix, err
		}
		c.backup = backup
		c.undo = func() string { return s.rollbackConfig(backup) }
		return "", nil
	}
}

// checkApplyCandidate runs `bird -p` over the logical config before anything on
// disk is touched: a config that fails here never becomes a backup-and-write
// churn. A binary that cannot be run only lets the apply through when no BIRD-3
// daemon was verified, because that daemon's own checks cannot be skipped.
func (s *Server) checkApplyCandidate(w http.ResponseWriter, r *http.Request, cfg string, strict bird3Writer) bool {
	res := birdconf.Check(r.Context(), s.birdBinary, cfg)
	switch {
	case res.OK:
		return true
	case res.Skipped != "" && strict == nil:
		return true
	case res.Skipped != "":
		s.redirectChanges(w, r, "Could not run bird -p; nothing was written: "+res.Skipped)
		return false
	default:
		s.redirectChanges(w, r, "bird -p rejected the config; nothing was written:\n"+res.Output)
		return false
	}
}

// armApplyCandidate checks the written config on the daemon that will load it and
// arms it with the auto-revert timeout. It reports false when nothing was armed,
// which means the confirmed config is back on disk.
func (s *Server) armApplyCandidate(w http.ResponseWriter, r *http.Request, applyCtx context.Context, c *applyCandidate) (armedApply, bool) {
	// The daemon's own check, against the exact files it will load.
	res, err := s.client.ConfigureCheck(applyCtx)
	if err != nil {
		c.undo()
		s.serverError(w, "configure check", err)
		return armedApply{}, false
	}
	if !res.OK {
		suffix := c.undo()
		s.redirectChanges(w, r, "BIRD rejected the config; it was rolled back:\n"+res.Message+suffix)
		return armedApply{}, false
	}
	return s.armApplyTimeout(w, r, applyCtx, c)
}

// armApplyTimeout applies the config with the safety timeout armed. If this
// operator loses reachability, or the sessions never come up, BIRD reverts on its
// own.
func (s *Server) armApplyTimeout(w http.ResponseWriter, r *http.Request, applyCtx context.Context, c *applyCandidate) (armedApply, bool) {
	res, err := s.client.ConfigureTimeout(applyCtx, s.applyTimeout, c.soft)
	// BIRD arms its timer while handling the command, so it is running by the time
	// BIRD answers: counting from the answer puts birdy's deadline at or after
	// BIRD's revert, never before it. Counting from before the snapshot, the writes
	// and `configure check` (a full parse of its own) put it early by however long
	// those took.
	armed := armedApply{deadline: time.Now().Add(time.Duration(s.applyTimeout) * time.Second)}
	// A reply lost after the command went out is not a refusal: BIRD may be
	// running the new config with the revert armed. Rolling back and recording
	// nothing would let the next apply stack on it and make it BIRD's undo target.
	// So it is recorded like an armed apply: a confirm then gets BIRD's verdict
	// (confirmed, or nothing to do), and the timeout path reconciles either way.
	armed.unanswered = errors.Is(err, birdc.ErrNoReply)
	if armed.unanswered {
		s.log.Error("configure timeout: no reply from BIRD; treating the apply as armed", "error", err)
	} else if err != nil {
		c.undo()
		s.serverError(w, "configure timeout", err)
		return armedApply{}, false
	}
	if !armed.unanswered && !res.OK {
		suffix := c.undo()
		s.redirectChanges(w, r, "BIRD could not apply the config; it was rolled back:\n"+res.Message+suffix)
		return armedApply{}, false
	}
	// A soft reconfigure leaves the routes already in the table under the old
	// filters (see ConfigureTimeout): it only applies the new ones to routes that
	// arrive later. So a policy or prefix change would not visibly take effect. A
	// hard reconfigure restarted the affected protocols already, so it needs no
	// reload.
	if c.soft {
		armed.reloadNote = s.reloadArmedFilters(applyCtx)
	}
	return armed, true
}

// reloadArmedFilters re-runs the filters on the routes already in the table while
// the config is armed, so the operator sees the real result within the safety
// window and can roll it back if it is wrong. It returns the note for the
// operator, "" when every peer was refreshed.
func (s *Server) reloadArmedFilters(ctx context.Context) string {
	// Detached from the request like the rest of the armed window, so a dropped
	// browser cannot cancel the reload that makes the filter change visible while
	// the config is still revertible.
	ok, msg := s.reloadFilters(ctx, "apply")
	if ok || msg == "" {
		return ""
	}
	return " Heads up: a peer could not be refreshed, so an import-policy" +
		" change to it may need a session restart to fully apply: " + msg
}

// recordArmedApply records the armed config as the pending version, audits it and
// tells the operator how to keep or undo it. The row is what makes the apply
// resolvable later, so a failure to record is handed to unrecordedApply.
func (s *Server) recordArmedApply(w http.ResponseWriter, r *http.Request, c *applyCandidate, a armedApply) {
	how := "hard"
	if c.soft {
		how = "soft"
	}
	message := fmt.Sprintf("Applied (%s) with a %ds safety timeout.", how, s.applyTimeout)
	if a.unanswered {
		message += " BIRD's answer was lost, so it may not have taken effect."
	}
	id, err := s.store.CreateConfigVersion(store.ConfigVersion{
		SHA256: hashBytes([]byte(c.logical)), Size: len(c.logical), ConfigText: c.logical, BackupPath: c.backup,
		Status: store.ConfigPending, Deadline: a.deadline,
		Message:          message,
		BaselineSessions: strings.Join(s.establishedSessions(), ","),
		ConfigFiles:      c.filesJSON,
		Mode:             c.mode,
		FileFormat:       c.format,
		TargetVersion:    c.target,
	})
	if err != nil {
		s.unrecordedApply(w, r, c, a, err)
		return
	}
	// The API's success signal: this call armed the version, whatever message the
	// rest of the flow ends with.
	if out := applyOutcomeFor(r); out != nil {
		out.pendingID = id
	}
	s.emitAuditedEvent(r, store.EventConfigApply,
		fmt.Sprintf("Config applied with a %ds safety timeout (version %d)", s.applyTimeout, id))

	restoreWarn := a.restoreWarn
	if restoreWarn != "" {
		restoreWarn += " Confirm or roll back now; either rewrites them."
	}
	if a.unanswered {
		s.redirectChanges(w, r, fmt.Sprintf("birdy sent the apply, but BIRD's answer never arrived, so BIRD may be running"+
			" the new config with its %ds safety timeout armed. birdy is treating it as pending: check the sessions,"+
			" then confirm it or let it revert on its own. If BIRD never took it, confirming says so and records it"+
			" as reverted.%s%s", s.applyTimeout, a.reloadNote, restoreWarn))
		return
	}
	s.redirectChanges(w, r, fmt.Sprintf("Applied. Confirm within %ds to keep it, or it reverts on its own.%s%s", s.applyTimeout, a.reloadNote, restoreWarn))
}

// unrecordedApply handles an armed apply whose version could not be recorded.
// Unrecorded, nothing would ever resolve it, and the next apply would stack on
// it. birdy armed it a moment ago, so BIRD's state is known: undo it now. When
// BIRD's answer to the apply was lost that is not known: an undo with nothing
// armed reverts BIRD's previous reconfigure instead, so the timeout is left to
// revert it.
func (s *Server) unrecordedApply(w http.ResponseWriter, r *http.Request, c *applyCandidate, a armedApply, cause error) {
	s.log.Error("record config version", "error", cause)
	ctx := context.WithoutCancel(r.Context()) // still inside the armed window
	restoreWarn := a.restoreWarn
	if restoreWarn != "" {
		restoreWarn = c.undo() // one more try; "" once it worked
	}
	if a.unanswered {
		s.redirectChanges(w, r, fmt.Sprintf("birdy could not record the apply in its database, and BIRD's answer to it"+
			" was lost, so BIRD may be running it armed: it reverts on its own within %ds. Do not apply again before"+
			" then.%s", s.applyTimeout, restoreWarn))
		return
	}
	res, err := s.client.ConfigureUndo(ctx)
	if err != nil || !res.OK {
		s.log.Error("undo the unrecorded apply", "error", err, "message", res.Message)
		s.redirectChanges(w, r, fmt.Sprintf("birdy could not record the apply in its database, and undoing it failed"+
			" too: BIRD reverts it on its own within %ds. Do not apply again before then.%s", s.applyTimeout, restoreWarn))
		return
	}
	s.reloadFilters(ctx, "undo unrecorded apply")
	s.emitAuditedEvent(r, store.EventConfigRevert, "Config apply undone: it could not be recorded")
	s.redirectChanges(w, r, "birdy could not record the apply in its database, so it was undone: BIRD is back on the"+
		" previous config."+restoreWarn)
}

// Use only fixed messages here: shared apply diagnostics may quote config secrets.
func (s *Server) redirectChangesPublic(w http.ResponseWriter, r *http.Request, msg string) {
	if out := applyOutcomeFor(r); out != nil {
		out.publicMessage = msg
		return
	}
	s.redirectChanges(w, r, msg)
}

// redirectChanges reports local details without exposing them to the API.
func (s *Server) redirectChanges(w http.ResponseWriter, r *http.Request, msg string) {
	if applyOutcomeFor(r) != nil {
		return
	}
	s.flashRedirect(w, r, "/changes", msg, false)
}
