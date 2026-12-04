package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// revertGrace is how long past an apply's deadline birdy waits before it
// records BIRD's auto-revert. The deadline is counted from BIRD's answer to
// `configure timeout`, so BIRD's timer started no later than that; the grace
// covers BIRD running its timer late on a busy main loop and the revert itself.
const revertGrace = 5 * time.Second

// reconcilePending catches up with an auto-revert BIRD performed on its own. Once
// a pending apply's deadline and revertGrace have passed, BIRD has reverted to
// the previous config; birdy just records it. bird.conf on disk is normally the
// previous config already (the apply flow restores it the moment the timeout is
// armed), but it is put back again in case that restore failed.
//
// Acting early is worse than acting late: the reload below would run under the
// still-armed config, whose routes then survive BIRD's soft revert, and the
// apply this unblocks would stack on the armed config and make it BIRD's undo
// target. Late only means the panel shows 0s for a few seconds; a confirm in
// that window gets BIRD's "nothing to do" and is recorded as reverted.
//
// This runs on a page view, so it is reachable in read-only mode, where birdy
// must neither write BIRD's files nor send BIRD commands. There it only records
// the revert (BIRD did that on its own whether or not anyone records it) and
// says in the record that the files and filters were left as they were.
func (s *Server) reconcilePending() error {
	pending, ok, err := s.store.PendingConfigVersion()
	if err != nil || !ok {
		return err
	}
	if !pending.Expired(time.Now().Add(-revertGrace)) {
		return nil
	}
	if s.readOnly {
		return s.recordReadOnlyRevert(pending)
	}
	// The auto-revert reconcile is self-healing, not tied to one request, so it
	// runs on a background context bounded by the client's own command timeout.
	if c := s.bird3Writer(); c != nil {
		if err := s.checkPendingRevertWindow(c); err != nil {
			return err
		}
	}
	return s.recordAutoRevert(pending)
}

// recordReadOnlyRevert records an auto-revert without touching BIRD's files or its
// socket, which is all a read-only birdy may do.
func (s *Server) recordReadOnlyRevert(pending store.ConfigVersion) error {
	if err := s.store.ResolveConfigVersion(pending.ID, store.ConfigReverted,
		"Auto-reverted: the apply was not confirmed within the safety timeout."+
			" The config files were not restored and the filters were not re-run because birdy is read-only;"+
			" check from a read-write birdy that bird.conf on disk is the previous config."); err != nil {
		return err
	}
	if pending.Mode == store.ConfigModeAdaptive {
		if err := s.reconcileAdaptiveDraftLocked(); err != nil {
			return err
		}
	}
	s.emitEvent(store.EventConfigRevert, "", "Config apply auto-reverted (not confirmed in time)")
	return nil
}

// checkPendingRevertWindow refuses to reconcile while BIRD still holds an armed
// config: the reload that follows would run under it, and the apply it unblocks
// would stack on it.
func (s *Server) checkPendingRevertWindow(c bird3Writer) error {
	ctx := context.Background()
	if err := s.checkBird3Write(ctx, c); err != nil {
		return err
	}
	armed, err := c.ReconfigureArmed(ctx)
	if err != nil {
		return err
	}
	if armed {
		return fmt.Errorf("BIRD still has an armed configuration; not modifying files or reloading filters")
	}
	return s.checkPendingFiles()
}

// recordAutoRevert puts the previous config back on disk, records the apply as
// reverted and re-runs the restored filters, which BIRD's own revert does not do.
// No request waits on this reconcile, so the warning a failed restore produces has
// nowhere to go but the recorded message; recordRevert writes it there.
func (s *Server) recordAutoRevert(pending store.ConfigVersion) error {
	if _, err := s.recordRevert(context.Background(), pending, "auto-revert",
		"Auto-reverted: the apply was not confirmed within the safety timeout.", nil); err != nil {
		return err
	}
	s.emitEvent(store.EventConfigRevert, "", "Config apply auto-reverted (not confirmed in time)")
	return nil
}

// recordRevert records a pending apply as reverted once BIRD is back on the
// previous config. It first puts that config back on disk: normally a no-op, as
// the apply restored it when it armed, but that restore can fail, and a BIRD
// restart must never load the unconfirmed files. The apply may also have
// reloaded the new filters onto the table, which BIRD's revert does not undo, so
// the restored filters are re-run. The returned suffix warns the operator when
// the files could not be put back; it is recorded with the message as well, since a
// timeout reconcile has no page to show it on.
func (s *Server) recordRevert(ctx context.Context, pending store.ConfigVersion, reason, message string, restore func() string) (string, error) {
	if restore == nil {
		restore = func() string { return s.restorePendingConfig(pending) }
	}
	suffix := restore()
	if err := s.store.ResolveConfigVersion(pending.ID, store.ConfigReverted, message+suffix); err != nil {
		return suffix, err
	}
	s.reloadFilters(ctx, reason)
	return suffix, nil
}

func (s *Server) handleApplyConfirm(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if !s.writeGuard(w) {
		return
	}
	s.runApplyConfirm(w, r)
}

// runApplyConfirm confirms the apply waiting on this router. The caller holds
// applyMu and has passed the read-only guard.
func (s *Server) runApplyConfirm(w http.ResponseWriter, r *http.Request) {
	pending, ok := s.currentPendingApply(w, r, "Nothing to confirm: the apply already resolved.")
	if !ok {
		return
	}
	s.confirmPendingApply(w, r, pending)
}

func (s *Server) currentPendingApply(w http.ResponseWriter, r *http.Request, nothing string) (store.ConfigVersion, bool) {
	if err := s.reconcilePending(); err != nil {
		s.serverError(w, "reconcile pending", err)
		return store.ConfigVersion{}, false
	}
	return s.readPendingApply(w, r, nothing)
}

func (s *Server) readPendingApply(w http.ResponseWriter, r *http.Request, nothing string) (store.ConfigVersion, bool) {
	pending, ok, err := s.store.PendingConfigVersion()
	if err != nil {
		s.serverError(w, "pending check", err)
		return store.ConfigVersion{}, false
	}
	if !ok {
		s.redirectChangesPublic(w, r, nothing)
		return store.ConfigVersion{}, false
	}
	return pending, true
}

// pendingWrite is what a confirm has to put on disk before BIRD may keep the
// pending config: the candidate, the way back to the confirmed files, and the file
// baseline a successful confirm advances to (empty in native mode, where the
// rendered config is the source of truth).
type pendingWrite struct {
	write     func() error
	restore   func() string
	writeFail string // operator-facing prefix when the write fails
	baseline  store.ConfigBaseline

	// revert puts the confirmed config back on disk after BIRD answered that it never
	// had this apply, and returns the draft to pending. nil leaves both to the record,
	// which is all a native version needs; an adaptive confirm sets it once it knows
	// what its own write left in every file.
	revert func() string
}

// confirmPendingApply keeps the config BIRD is running: it writes the pending files
// to disk and then asks BIRD to drop the revert timer. Every failure before the
// confirm leaves the apply pending, so it can still be rolled back.
func (s *Server) confirmPendingApply(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion) {
	if !s.confirmWindowOpen(w, r, pending) {
		return
	}
	files, ok := s.pendingWriteFor(w, r, pending)
	if !ok {
		return
	}
	// Write the new config to disk first, so if confirm fails we can roll the
	// files back and leave nothing half-applied. On success this is what BIRD is
	// already running from memory.
	if !s.writePendingCandidate(w, r, pending, files) {
		return
	}
	// A dropped connection here must not leave BIRD confirmed while birdy still
	// records the version as pending; detach so confirm-and-record completes.
	applyCtx := context.WithoutCancel(r.Context())
	res, err := s.client.ConfigureConfirm(applyCtx)
	if err == nil && res.Code == birdc.CodeNothingToDo {
		s.recordConfirmNothingToDo(w, r, applyCtx, pending, files)
		return
	}
	if err != nil || !res.OK {
		s.recordConfirmRefused(w, r, res, pending, err, files)
		return
	}
	s.recordConfirmedApply(w, r, pending, files.baseline)
}

// pendingWriteFor prepares the on-disk half of a confirm in the mode the pending
// apply ran in. Every check runs before the first write: what birdy stored for the
// apply must still describe a candidate this instance may write.
func (s *Server) pendingWriteFor(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion) (pendingWrite, bool) {
	if pending.Mode == store.ConfigModeAdaptive {
		files, err := s.pendingAdaptiveWrite(pending)
		if err != nil {
			s.pendingWriteRefused(w, r, pending, err)
			return pendingWrite{}, false
		}
		return files, true
	}
	set, err := s.fileSetFor(pending)
	if err == nil {
		err = s.checkBackupPath(pending.BackupPath)
	}
	if err != nil {
		s.pendingWriteRefused(w, r, pending, err)
		return pendingWrite{}, false
	}
	return pendingWrite{
		write:     func() error { return s.writeFileSet(set) },
		restore:   func() string { return s.rollbackConfig(pending.BackupPath) },
		writeFail: "Could not write the config to " + s.configDir() + ": ",
	}, true
}

// pendingWriteRefused stops a confirm whose stored apply does not pass its checks.
// BIRD is untouched and still armed, the confirmed config is on disk, and a
// rollback (or BIRD's own timeout) clears it.
func (s *Server) pendingWriteRefused(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion, cause error) {
	s.log.Error("pending apply failed its checks at confirm", "version", pending.ID, "error", cause)
	s.redirectChanges(w, r, "This apply cannot be confirmed: what birdy stored for it does not pass its checks ("+
		cause.Error()+"). Nothing was written. Roll back to clear it.")
}

// writePendingCandidate writes a pending apply's files when it is confirmed, and
// puts the confirmed config back if a file cannot be written: a BIRD restart must
// not load a mix of both.
func (s *Server) writePendingCandidate(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion, files pendingWrite) bool {
	if err := files.write(); err != nil {
		// Some files may already be the new ones; a BIRD restart must not load
		// that mix. BIRD is untouched and still armed, so the apply stays pending.
		s.log.Error("write config for confirm", "error", err)
		suffix := files.restore()
		s.redirectChanges(w, r, files.writeFail+err.Error()+
			". Nothing was confirmed and the previous config is back on disk; BIRD is still running the new one"+
			" armed, so fix the cause and confirm again, or roll back."+suffix)
		return false
	}
	return true
}

// confirmWindowOpen checks that BIRD still holds an armed config this pending
// apply may keep, before birdy writes anything. It reports false when the confirm
// must not proceed.
func (s *Server) confirmWindowOpen(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion) bool {
	c := s.bird3Writer()
	if c == nil {
		return true
	}
	if err := s.checkBird3Write(r.Context(), c); err != nil {
		s.redirectChanges(w, r, "BIRD write blocked; nothing was written: "+err.Error())
		return false
	}
	if err := s.checkPendingFiles(); err != nil {
		s.redirectChanges(w, r, "Cannot confirm the pending BIRD apply: "+err.Error())
		return false
	}
	armed, err := c.ReconfigureArmed(r.Context())
	if err != nil || armed && pending.Expired(time.Now()) {
		s.redirectChanges(w, r, "Cannot verify the pending BIRD apply; no files were written and no confirm was sent.")
		return false
	}
	return true
}

// recordConfirmNothingToDo handles a confirm BIRD answered with "nothing to do":
// it has no armed reconfigure to keep, so it is not running this apply. Keeping
// the new files and stamping their hash would make disk and record agree with
// each other while BIRD runs the previous config, a split no drift check sees.
func (s *Server) recordConfirmNothingToDo(w http.ResponseWriter, r *http.Request, applyCtx context.Context, pending store.ConfigVersion, files pendingWrite) {
	suffix, err := s.recordRevert(applyCtx, pending, "confirm",
		"Reverted before it was confirmed: BIRD had nothing to confirm (its timeout had fired, or it was restarted or reconfigured outside birdy).",
		files.revert)
	if err != nil {
		s.serverError(w, "resolve version", err)
		return
	}
	s.emitAuditedEvent(r, store.EventConfigRevert,
		fmt.Sprintf("Config apply found already reverted by BIRD at confirm (version %d)", pending.ID))
	s.redirectChanges(w, r, "BIRD had nothing to confirm, so it is no longer running this apply: its safety timeout"+
		" already reverted it, or BIRD was restarted or reconfigured outside birdy. The previous config is back on"+
		" disk and the apply is recorded as reverted; apply again if you still want it."+suffix)
}

// recordConfirmRefused handles BIRD refusing the confirm: the confirmed config goes
// back on disk, and the apply stays pending so it can be rolled back.
func (s *Server) recordConfirmRefused(w http.ResponseWriter, r *http.Request, res birdc.ConfigureResult, pending store.ConfigVersion, cause error, files pendingWrite) {
	if cause != nil {
		s.log.Error("configure confirm", "error", cause)
	}
	suffix := files.restore()
	msg := "BIRD would not confirm the apply"
	if cause == nil {
		msg += ": " + res.Message
	}
	s.redirectChanges(w, r, msg+". The previous config is back on disk; roll back to clear this."+suffix)
}

// Keep the version, baseline and draft in sync even if birdy stops immediately
// after committing the confirmation.
func (s *Server) recordConfirmedApply(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion, baseline store.ConfigBaseline) {
	draft, err := s.confirmedAdaptiveDraft(pending)
	if err != nil {
		s.serverError(w, "read confirmed draft", err)
		return
	}
	confirmation := store.ConfigApplyConfirmation{
		VersionID: pending.ID, SHA256: pending.SHA256, Status: store.ConfigConfirmed, Message: "Confirmed.",
		Baseline: baseline, Draft: draft,
	}
	if err := s.store.ConfirmConfigApply(confirmation); err != nil {
		s.serverError(w, "confirm applied version", err)
		return
	}
	s.emitAuditedEvent(r, store.EventConfigApply, fmt.Sprintf("Config apply confirmed (version %d)", pending.ID))
	// Keep an off-box copy: mail the applied config, password-masked, to any
	// email destinations. A disk failure then does not lose what was running.
	if s.notifier != nil {
		s.notifier.MailConfig(birdconf.MaskPasswords(pending.ConfigText))
	}
	s.redirectChanges(w, r, "Confirmed. birdy now owns this config.")
}

func (s *Server) handleApplyRollback(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if !s.writeGuard(w) {
		return
	}
	s.runApplyRollback(w, r)
}

// runApplyRollback rolls back the apply waiting on this router. The caller holds
// applyMu and has passed the read-only guard.
func (s *Server) runApplyRollback(w http.ResponseWriter, r *http.Request) {
	pending, ok := s.readPendingApply(w, r, "Nothing to roll back.")
	if !ok {
		return
	}
	s.rollbackPendingApply(w, r, pending)
}

// rollbackPendingApply drops the armed config and records the apply as reverted.
// BIRD is asked to undo only inside a verified rollback window; a config BIRD
// already reverted on its own is reconciled instead.
func (s *Server) rollbackPendingApply(w http.ResponseWriter, r *http.Request, pending store.ConfigVersion) {
	// bird.conf on disk is normally the previous config already (restored when
	// the timeout was armed), so this mainly tells BIRD to drop the armed config
	// and records the outcome. Undo is best-effort: if the timeout already fired,
	// BIRD has nothing to undo and that is fine. Detach from the request so a
	// dropped connection cannot leave BIRD reverted while birdy records nothing.
	applyCtx := context.WithoutCancel(r.Context())
	strict := s.bird3Writer()
	if strict != nil && !s.rollbackWindowOpen(w, r, applyCtx, strict, pending) {
		return
	}
	res, err := s.client.ConfigureUndo(applyCtx)
	if strict != nil && (err != nil || !res.OK || res.Code == birdc.CodeNothingToDo) {
		s.redirectChanges(w, r, "BIRD did not confirm the undo; the apply remains pending.")
		return
	}
	s.recordRolledBackApply(w, r, applyCtx, pending, s.rollbackMessage(res, err))
}

// rollbackWindowOpen verifies that BIRD still holds an armed config worth undoing
// and reconciles the apply instead when that window is gone, so no undo lands on
// a reconfigure the apply never armed.
func (s *Server) rollbackWindowOpen(w http.ResponseWriter, r *http.Request, applyCtx context.Context, strict bird3Writer, pending store.ConfigVersion) bool {
	if err := s.checkBird3Write(applyCtx, strict); err != nil {
		s.redirectChanges(w, r, "BIRD write blocked; nothing was written: "+err.Error())
		return false
	}
	if err := s.checkPendingFiles(); err != nil {
		s.redirectChanges(w, r, "Cannot roll back the pending BIRD apply: "+err.Error())
		return false
	}
	armed, err := strict.ReconfigureArmed(applyCtx)
	if err != nil {
		s.redirectChanges(w, r, "Cannot verify the pending BIRD apply: "+err.Error())
		return false
	}
	if !pending.Expired(time.Now()) && armed {
		return true
	}
	if err := s.reconcilePending(); err != nil {
		s.redirectChanges(w, r, "Cannot reconcile the pending BIRD apply: "+err.Error())
		return false
	}
	s.redirectChanges(w, r, "No verified rollback window; no undo was sent to BIRD.")
	return false
}

// rollbackMessage logs a failed undo and spells out for the operator what BIRD's
// answer means. The previous config is on disk either way.
func (s *Server) rollbackMessage(res birdc.ConfigureResult, err error) string {
	if err != nil {
		s.log.Warn("configure undo failed", "error", err)
		return "Rolled back (BIRD undo errored, but the previous config is on disk)."
	}
	if !res.OK {
		return "Rolled back (" + res.Message + ")."
	}
	return "Rolled back."
}

func (s *Server) recordRolledBackApply(w http.ResponseWriter, r *http.Request, applyCtx context.Context, pending store.ConfigVersion, msg string) {
	suffix, err := s.recordRevert(applyCtx, pending, "rollback", msg, nil)
	if err != nil {
		s.serverError(w, "resolve version", err)
		return
	}
	s.emitAuditedEvent(r, store.EventConfigRevert, fmt.Sprintf("Config apply rolled back (version %d)", pending.ID))
	s.redirectChanges(w, r, msg+suffix)
}
