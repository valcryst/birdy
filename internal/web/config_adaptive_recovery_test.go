package web

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/store"
)

// failPostArmRestore makes the restore right after arming fail and leaves the
// candidate on disk, which is the state a failed adaptive restore produces: birdy's
// config directory is gone while BIRD arms, so the restore cannot read it back. The
// returned function points birdy at the real files again.
func failPostArmRestore(t *testing.T, env *testEnv) func() {
	t.Helper()
	confPath := env.srv.birdConfPath
	env.fc.afterTimeout = func() {
		env.srv.birdConfPath = filepath.Join(filepath.Dir(confPath), "unreachable", "bird.conf")
	}
	return func() {
		env.fc.afterTimeout = nil
		env.srv.birdConfPath = confPath
	}
}

// The restore right after arming can fail and leave the candidate on disk. Confirm
// must still keep that candidate: it puts the confirmed files back first, rebuilds
// the candidate from them and advances the baseline.
func TestAdaptiveConfirmAfterFailedRestoreKeepsTheCandidate(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	recover := failPostArmRestore(t, env)
	rec := env.do(t, "POST", "/apply", nil)
	recover()
	if flash := flashOf(rec); !strings.Contains(flash, "WARNING") {
		t.Errorf("the operator should be warned the confirmed files were not restored, flash=%q", flash)
	}
	if got := readAdaptiveFile(t, peerPath); !strings.Contains(got, "neighbor 10.77.3.4") {
		t.Fatalf("the failed restore must leave the candidate on disk, file=%q", got)
	}

	if rec := env.do(t, "POST", "/apply/confirm", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: code=%d body=%s", rec.Code, rec.Body.String())
	}
	assertAdaptiveConfirmAdvanced(t, env, peerPath)
}

// A pending adaptive apply whose restore failed is reconciled once BIRD's timeout
// fired: the files the candidate left behind go back to the confirmed bytes and the
// version resolves.
func TestAdaptiveReconcileAfterFailedRestoreRestoresConfirmedFiles(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	recover := failPostArmRestore(t, env)
	env.do(t, "POST", "/apply", nil)
	recover()
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	if got := readAdaptiveFile(t, peerPath); !strings.Contains(got, "neighbor 10.77.3.4") {
		t.Fatalf("the failed restore must leave the candidate on disk, file=%q", got)
	}
	setAdaptiveArmed(t, env, false) // BIRD's own timeout fired
	sabotageDB(t, env, "UPDATE config_versions SET timeout_deadline = '"+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)+"'")

	env.do(t, "GET", "/changes", nil)

	if got := readAdaptiveFile(t, peerPath); got != adaptivePeerConf {
		t.Error("the candidate's leftovers must be back to the confirmed bytes after the auto-revert")
	}
	if _, pendingNow, _ := env.store.PendingConfigVersion(); pendingNow {
		t.Error("the reconciled apply must not stay pending")
	}
	reverted, err := env.store.GetConfigVersion(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reverted.Status != store.ConfigReverted {
		t.Errorf("version is %q, want it recorded as reverted", reverted.Status)
	}
}

// A file edited after the failed restore belongs to someone else: the rollback
// resolves the apply, leaves that file exactly as it is and names it.
func TestAdaptiveRollbackAfterFailedRestoreLeavesAForeignEdit(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	recover := failPostArmRestore(t, env)
	env.do(t, "POST", "/apply", nil)
	recover()
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	edited := readAdaptiveFile(t, peerPath) + "\n# edited after the failed restore\n"
	writeAdaptiveFile(t, peerPath, edited)
	setAdaptiveArmed(t, env, true)

	rec := env.do(t, "POST", "/apply/rollback", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("rollback: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := readAdaptiveFile(t, peerPath); got != edited {
		t.Error("rollback must not write over a file someone else edited")
	}
	if flash := flashOf(rec); !strings.Contains(flash, "WARNING") || !strings.Contains(flash, "bgp.d/verizon.conf") {
		t.Errorf("the operator should be told which file was left alone, flash=%q", flash)
	}
	resolved, err := env.store.GetConfigVersion(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Status != store.ConfigReverted {
		t.Errorf("version is %q, want the rollback recorded", resolved.Status)
	}
}

// dropCandidateDigests rewrites the pending payload into the shape a version
// recorded before applies stored candidate digests has: a manifest and a draft, and
// no bytes it can attribute to its own write.
func dropCandidateDigests(t *testing.T, env *testEnv, pending store.ConfigVersion) {
	t.Helper()
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		t.Fatalf("decode pending payload: %v", err)
	}
	payload.CandidateFiles = nil
	raw, err := encodeAdaptivePending(payload)
	if err != nil {
		t.Fatalf("encode pending payload: %v", err)
	}
	sabotageDBArgs(t, env, "UPDATE config_versions SET config_files = ? WHERE id = ?", raw, pending.ID)
}

// dropConfirmedBaseline rewrites the pending payload into the shape a version
// recorded before applies carried their own baseline has: the store row is then the
// only state a confirm can compare the files against.
func dropConfirmedBaseline(t *testing.T, env *testEnv, pending store.ConfigVersion) {
	t.Helper()
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		t.Fatalf("decode pending payload: %v", err)
	}
	payload.ConfirmedBaseline = nil
	raw, err := encodeAdaptivePending(payload)
	if err != nil {
		t.Fatalf("encode pending payload: %v", err)
	}
	sabotageDBArgs(t, env, "UPDATE config_versions SET config_files = ? WHERE id = ?", raw, pending.ID)
}

// A pending apply without candidate digests cannot prove anything about the files on
// disk, and its confirm still writes the candidate. A confirm BIRD answers with
// "nothing to do" must therefore put the confirmed files back from the plan that write
// used; otherwise the version is recorded as reverted while the candidate stays on
// disk, a split no later check can see.
func TestAdaptiveConfirmNothingToDoRestoresALegacyApply(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saved := saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	env.do(t, "POST", "/apply", nil)
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	dropCandidateDigests(t, env, pending)
	env.fc.cfgConfirmNothing = true

	if rec := env.do(t, "POST", "/apply/confirm", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := readAdaptiveFile(t, peerPath); got != adaptivePeerConf {
		t.Errorf("the confirmed file must be back on disk, file=%q", got)
	}
	reverted, err := env.store.GetConfigVersion(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reverted.Status != store.ConfigReverted {
		t.Errorf("version is %q, want it recorded as reverted", reverted.Status)
	}
	current, ok, err := drafts.CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want the draft back in front of the operator", ok, err)
	}
	if current.State != store.AdaptiveDraftPending || current.Revision != saved.Revision {
		t.Errorf("draft = revision %d state %q, want revision %d pending", current.Revision, current.State, saved.Revision)
	}
}

// A timeout reconcile runs without a page that waits on it, so the warning a failed
// restore produces has to survive in the recorded message: otherwise the operator only
// learns from a BIRD restart that the confirmed files were never put back.
func TestAdaptiveAutoRevertRecordsTheRestoreWarning(t *testing.T) {
	env, drafts := newAdaptiveEnv(t)
	saveTestDraft(t, env, drafts, neighborDraft("10.77.3.4"))
	peerPath := filepath.Join(filepath.Dir(env.confPath), "bgp.d", "verizon.conf")

	recover := failPostArmRestore(t, env)
	env.do(t, "POST", "/apply", nil)
	recover()
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: %v %v", ok, err)
	}
	edited := readAdaptiveFile(t, peerPath) + "\n# edited after the failed restore\n"
	writeAdaptiveFile(t, peerPath, edited)
	setAdaptiveArmed(t, env, false) // BIRD's own timeout fired
	sabotageDB(t, env, "UPDATE config_versions SET timeout_deadline = '"+time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)+"'")

	env.do(t, "GET", "/changes", nil)

	reverted, err := env.store.GetConfigVersion(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reverted.Message, "WARNING") || !strings.Contains(reverted.Message, "bgp.d/verizon.conf") {
		t.Errorf("the recorded message must keep the restore warning, message=%q", reverted.Message)
	}
	if got := readAdaptiveFile(t, peerPath); got != edited {
		t.Error("the restore must leave the file it cannot attribute as it is")
	}
}
