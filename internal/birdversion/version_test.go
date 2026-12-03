package birdversion

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckDaemon(t *testing.T) {
	for version, valid := range map[string]bool{"3.3.4": true, "3.3.5": true, "3.3.12": true, "3.3.4-dev": false, "3.4.0": false, "3x3x12": false, "2.17.1": false, "": false} {
		if err := CheckDaemon(version); (err == nil) != valid {
			t.Errorf("CheckDaemon(%q) = %v", version, err)
		}
	}
}

func TestCheckBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	for _, tc := range []struct{ name, script, wantErr string }{
		{"supported", `printf 'BIRD version 3.3.12\n' >&2`, ""},
		{"unsupported-line", `echo 'BIRD version 3.4.0'`, "3.4.0"},
		{"wrong-version", `echo 'BIRD version 2.17.1'`, "2.17.1"},
		{"unknown-version", `exit 0`, `reported ""`},
		{"failed", `echo 'BIRD version 3.3.4'; exit 1`, "cannot verify"},
		{"missing", "", "cannot verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bird")
			if tc.script != "" {
				if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			err := CheckBinary(context.Background(), path)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want %q", err, tc.wantErr)
			}
		})
	}
}
