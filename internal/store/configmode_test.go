package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// testConfigBaseline is a two-file baseline whose order matters: the logical
// hash covers the include order, so a round trip that reorders or drops a file
// describes a config BIRD never reads.
func testConfigBaseline() ConfigBaseline {
	return ConfigBaseline{
		Root:  "/etc/bird",
		Entry: "/etc/bird/bird.conf",
		Files: []ConfigBaselineFile{
			{Path: "/etc/bird/bird.conf", SHA256: strings.Repeat("a", 64)},
			{Path: "/etc/bird/bgp.d/edge.conf", SHA256: strings.Repeat("b", 64)},
		},
		LogicalHash: strings.Repeat("c", 64),
	}
}

// An install without a stored mode reads as native; adoption switches to
// adaptive and keeps the include order; switching back drops the baseline, so a
// later adaptive run cannot compare against files it no longer owns.
func TestConfigModeAdoptionAndNativeSwitch(t *testing.T) {
	s := openTest(t)
	if err := s.SaveSettings(Settings{RouterID: "192.0.2.1"}); err != nil {
		t.Fatal(err)
	}
	before, ok, err := s.GetSettings()
	if err != nil || !ok {
		t.Fatalf("get settings: ok=%v err=%v", ok, err)
	}
	if before.ConfigMode != ConfigModeNative || !before.ConfigBaseline.Empty() {
		t.Fatalf("fresh settings: mode=%q baseline=%+v, want native and none", before.ConfigMode, before.ConfigBaseline)
	}

	want := testConfigBaseline()
	if err := s.AdoptConfigBaseline(want); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	adopted, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if adopted.ConfigMode != ConfigModeAdaptive {
		t.Errorf("mode = %q after adoption, want %q", adopted.ConfigMode, ConfigModeAdaptive)
	}
	if adopted.ConfigBaseline.Root != "/etc/bird" || adopted.ConfigBaseline.Entry != "/etc/bird/bird.conf" ||
		adopted.ConfigBaseline.LogicalHash != want.LogicalHash || len(adopted.ConfigBaseline.Files) != 2 ||
		adopted.ConfigBaseline.Files[0].Path != "/etc/bird/bird.conf" ||
		adopted.ConfigBaseline.Files[1].Path != "/etc/bird/bgp.d/edge.conf" {
		t.Errorf("baseline did not round-trip in include order: %+v", adopted.ConfigBaseline)
	}

	if err := s.SwitchToNativeConfigMode(); err != nil {
		t.Fatalf("switch to native: %v", err)
	}
	after, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if after.ConfigMode != ConfigModeNative || !after.ConfigBaseline.Empty() {
		t.Errorf("after the native switch: mode=%q baseline=%+v, want native and no baseline", after.ConfigMode, after.ConfigBaseline)
	}
}

// Switching the mode or adopting a fresh baseline while an apply waits would
// change which writer the live candidate belongs to, so both are refused and
// leave the stored state untouched.
func TestConfigModeChangeRefusedWhileApplyPending(t *testing.T) {
	s := openTest(t)
	adopted := testConfigBaseline()
	if err := s.AdoptConfigBaseline(adopted); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if _, err := s.CreateConfigVersion(ConfigVersion{
		SHA256: "candidate", Size: 7, ConfigText: "# cand", Status: ConfigPending,
		Mode: ConfigModeAdaptive, Deadline: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	if err := s.SwitchToNativeConfigMode(); !errors.Is(err, ErrConfigApplyPending) {
		t.Errorf("switch to native while pending = %v, want ErrConfigApplyPending", err)
	}
	drifted := testConfigBaseline()
	drifted.LogicalHash = strings.Repeat("d", 64)
	if err := s.AdoptConfigBaseline(drifted); !errors.Is(err, ErrConfigApplyPending) {
		t.Errorf("adoption while pending = %v, want ErrConfigApplyPending", err)
	}

	got, _, err := s.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfigMode != ConfigModeAdaptive || got.ConfigBaseline.LogicalHash != adopted.LogicalHash {
		t.Errorf("a refused change still altered the mode path: mode=%q hash=%q", got.ConfigMode, got.ConfigBaseline.LogicalHash)
	}
}
