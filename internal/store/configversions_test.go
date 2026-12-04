package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The config-version lifecycle backs the whole apply pipeline: a pending version
// with an armed deadline, exactly one pending at a time, resolution, and the
// Expired signal the auto-revert reconciler depends on.
func TestConfigVersionLifecycle(t *testing.T) {
	st := openTest(t)

	// Nothing pending on a fresh store.
	if _, ok, err := st.PendingConfigVersion(); err != nil || ok {
		t.Fatalf("fresh store should have no pending version: ok=%v err=%v", ok, err)
	}

	deadline := time.Now().Add(90 * time.Second)
	id, err := st.CreateConfigVersion(ConfigVersion{
		SHA256: "abc123", Size: 42, ConfigText: "# config", Status: ConfigPending,
		Deadline: deadline, Message: "applied", BaselineSessions: "edge_v4",
	})
	if err != nil {
		t.Fatal(err)
	}

	pending, ok, err := st.PendingConfigVersion()
	if err != nil || !ok {
		t.Fatalf("expected a pending version: ok=%v err=%v", ok, err)
	}
	if pending.ID != id || pending.SHA256 != "abc123" || pending.BaselineSessions != "edge_v4" {
		t.Errorf("pending version round-tripped wrong: %+v", pending)
	}

	// Not expired before the deadline; expired after.
	if pending.Expired(deadline.Add(-time.Second)) {
		t.Error("must not be expired before the deadline")
	}
	if !pending.Expired(deadline.Add(time.Second)) {
		t.Error("must be expired after the deadline")
	}

	// Resolving clears the pending state.
	if err := st.ResolveConfigVersion(id, ConfigConfirmed, "confirmed"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.PendingConfigVersion(); ok {
		t.Error("no version should be pending after it resolves")
	}

	// A resolved version is no longer "expired" even past its old deadline.
	versions, err := st.ListConfigVersions(10)
	if err != nil || len(versions) != 1 {
		t.Fatalf("want 1 version, got %d (err %v)", len(versions), err)
	}
	if versions[0].Status != ConfigConfirmed {
		t.Errorf("status = %q, want confirmed", versions[0].Status)
	}
	if versions[0].Expired(deadline.Add(time.Hour)) {
		t.Error("a confirmed version is never 'expired'")
	}
}

// Confirm is the one place an adaptive baseline advances: the applied hash, the
// confirmed file digests and the version resolution land together, and the
// version keeps the mode and format it ran with.
func TestConfirmConfigApplyAdvancesBaselineAndHash(t *testing.T) {
	s := openTest(t)
	if err := s.AdoptConfigBaseline(testConfigBaseline()); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	id, err := s.CreateConfigVersion(ConfigVersion{
		SHA256: "pending-hash", Size: 10, ConfigText: "# candidate", Status: ConfigPending,
		Mode: ConfigModeAdaptive, TargetVersion: "3.3.x", Deadline: time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	confirmed := testConfigBaseline()
	confirmed.Files[1].SHA256 = strings.Repeat("e", 64)
	confirmed.LogicalHash = strings.Repeat("f", 64)

	if err := s.ConfirmConfigApply(ConfigApplyConfirmation{
		VersionID: id, SHA256: "confirmed-hash", Status: ConfigConfirmed, Message: "confirmed", Baseline: confirmed,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	if _, ok, err := s.PendingConfigVersion(); err != nil || ok {
		t.Fatalf("no version should stay pending: ok=%v err=%v", ok, err)
	}
	settings, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.AppliedConfigHash != "confirmed-hash" {
		t.Errorf("applied hash = %q, want the confirmed candidate", settings.AppliedConfigHash)
	}
	if settings.ConfigBaseline.LogicalHash != confirmed.LogicalHash ||
		settings.ConfigBaseline.Files[1].SHA256 != strings.Repeat("e", 64) {
		t.Errorf("baseline = %+v, want the confirmed file state", settings.ConfigBaseline)
	}
	version, err := s.GetConfigVersion(id)
	if err != nil {
		t.Fatal(err)
	}
	if version.Status != ConfigConfirmed || version.Mode != ConfigModeAdaptive ||
		version.FileFormat != ConfigFileFormatSource || version.TargetVersion != "3.3.x" {
		t.Errorf("version = %+v, want confirmed in adaptive/source for 3.3.x", version)
	}
}

// confirmTestDraft stores and applies one draft, the state a confirm finds.
func confirmTestDraft(t *testing.T, s *Store, target string) AdaptiveDraft {
	t.Helper()
	saved, err := s.SaveAdaptiveDraft(AdaptiveDraft{
		Instance: "local", BaseHash: testConfigBaseline().LogicalHash, Payload: `{"format":"test"}`,
	})
	if err != nil {
		t.Fatalf("SaveAdaptiveDraft: %v", err)
	}
	applied, err := s.MarkAdaptiveDraftApplied(AdaptiveDraft{
		Instance: "local", Revision: saved.Revision, BaseHash: saved.BaseHash,
	}, target)
	if err != nil || !applied {
		t.Fatalf("MarkAdaptiveDraftApplied = (%v, %v), want the draft applied", applied, err)
	}
	return saved
}

// A confirm consumes the draft its apply wrote in the same transaction that
// advances the baseline, so it cannot resolve the version while leaving the draft
// behind.
func TestConfirmConfigApplyConsumesTheAppliedDraft(t *testing.T) {
	s := openTest(t)
	if err := s.AdoptConfigBaseline(testConfigBaseline()); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	target := strings.Repeat("d", 64)
	draft := confirmTestDraft(t, s, target)
	id, err := s.CreateConfigVersion(ConfigVersion{
		SHA256: target, Size: 10, ConfigText: "# candidate", Status: ConfigPending,
		Mode: ConfigModeAdaptive, Deadline: time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	confirmed := testConfigBaseline()
	confirmed.Files[1].SHA256 = strings.Repeat("e", 64)
	confirmed.LogicalHash = strings.Repeat("f", 64)

	if err := s.ConfirmConfigApply(ConfigApplyConfirmation{
		VersionID: id, SHA256: target, Status: ConfigConfirmed, Message: "confirmed", Baseline: confirmed,
		Draft: AdaptiveDraft{Instance: "local", Revision: draft.Revision, TargetHash: target, State: AdaptiveDraftApplied},
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if _, ok, err := s.GetAdaptiveDraft("local"); err != nil || ok {
		t.Fatalf("draft after the confirm = (_, %v, %v), want it consumed", ok, err)
	}
	settings, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.AppliedConfigHash != target {
		t.Errorf("applied hash = %q, want the confirmed candidate", settings.AppliedConfigHash)
	}
}

// A draft that moved on fails the whole confirmation: the version stays pending,
// the applied hash and the baseline stay where they were, and the draft survives.
func TestConfirmConfigApplyRollsBackWhenTheDraftMovedOn(t *testing.T) {
	s := openTest(t)
	if err := s.AdoptConfigBaseline(testConfigBaseline()); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	target := strings.Repeat("d", 64)
	draft := confirmTestDraft(t, s, target)
	id, err := s.CreateConfigVersion(ConfigVersion{
		SHA256: target, Size: 10, ConfigText: "# candidate", Status: ConfigPending,
		Mode: ConfigModeAdaptive, Deadline: time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	confirmed := testConfigBaseline()
	confirmed.LogicalHash = strings.Repeat("f", 64)

	err = s.ConfirmConfigApply(ConfigApplyConfirmation{
		VersionID: id, SHA256: target, Status: ConfigConfirmed, Message: "confirmed", Baseline: confirmed,
		Draft: AdaptiveDraft{Instance: "local", Revision: draft.Revision, TargetHash: strings.Repeat("e", 64), State: AdaptiveDraftApplied},
	})
	if err == nil {
		t.Fatal("confirm with a draft that moved on should fail")
	}
	if _, ok, err := s.PendingConfigVersion(); err != nil || !ok {
		t.Fatalf("pending version after the refused confirm = (_, %v, %v), want it still pending", ok, err)
	}
	after, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if after.AppliedConfigHash != before.AppliedConfigHash ||
		after.ConfigBaseline.LogicalHash != before.ConfigBaseline.LogicalHash {
		t.Errorf("settings after the refused confirm = %+v, want the applied hash and baseline unchanged", after)
	}
	current, ok, err := s.GetAdaptiveDraft("local")
	if err != nil || !ok || current.State != AdaptiveDraftApplied || current.TargetHash != target {
		t.Errorf("draft after the refused confirm = (%+v, %v, %v), want it still applied on %s",
			current, ok, err, target)
	}
}

// A save must not replace a draft an apply wrote: that row is resolved by confirm
// or rollback, and replacing it would leave the apply with nothing to resolve.
func TestSaveAdaptiveDraftRefusesAnAppliedDraft(t *testing.T) {
	s := openTest(t)
	target := strings.Repeat("d", 64)
	draft := confirmTestDraft(t, s, target)

	_, err := s.SaveAdaptiveDraft(AdaptiveDraft{
		Instance: "local", BaseHash: testConfigBaseline().LogicalHash, Payload: `{"format":"test","next":true}`,
	})
	if !errors.Is(err, ErrConfigApplyPending) {
		t.Fatalf("SaveAdaptiveDraft over an applied draft = %v, want %v", err, ErrConfigApplyPending)
	}
	current, ok, err := s.GetAdaptiveDraft("local")
	if err != nil || !ok || current.Revision != draft.Revision || current.State != AdaptiveDraftApplied {
		t.Errorf("draft after the refused save = (%+v, %v, %v), want revision %d still applied",
			current, ok, err, draft.Revision)
	}
}
