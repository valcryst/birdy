package main

import (
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
)

func TestParseBirdMode(t *testing.T) {
	for _, tc := range []struct {
		flag string
		mode birdc.Mode
	}{
		{"2", birdc.Mode2},
		{"3", birdc.Mode3},
		{"", 0},
		{"0", 0},
		{"03", 0},
		{"auto", 0},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			mode, err := parseBirdMode(tc.flag)
			if mode != tc.mode || (err != nil) != (tc.mode == 0) {
				t.Fatalf("parseBirdMode(%q) = %v, %v; want %v", tc.flag, mode, err, tc.mode)
			}
		})
	}
}

func TestInvalidBirdModeRejectedBeforeOpeningDatabase(t *testing.T) {
	for name, cmd := range map[string]func([]string) error{"server": cmdServer, "doctor": cmdDoctor} {
		t.Run(name, func(t *testing.T) {
			err := cmd([]string{"--bird-mode=4", "--db=/nonexistent-test-dir/birdy.db"})
			if err == nil || !strings.Contains(err.Error(), "invalid --bird-mode") {
				t.Fatalf("got %v, want invalid --bird-mode", err)
			}
		})
	}
}
