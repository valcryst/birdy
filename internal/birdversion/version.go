// Package birdversion verifies the BIRD 3 release line supported by birdy.
package birdversion

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const Supported3 = "3.3.x"

var stable3 = regexp.MustCompile(`^3[.]3[.](0|[1-9][0-9]*)$`)

// CheckDaemon checks the version returned by show status, not the banner.
func CheckDaemon(version string) error {
	if !stable3.MatchString(version) {
		return fmt.Errorf("BIRD control socket: --bird-mode=3 requires BIRD %s, show status reported %q", Supported3, version)
	}
	return nil
}

// CheckBinary checks the local executable independently from the socket.
func CheckBinary(ctx context.Context, binary string) error {
	if binary == "" {
		binary = "bird"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("BIRD syntax checker %q: cannot verify --version: %w", binary, err)
	}
	version := strings.TrimSpace(string(out))
	if v, ok := strings.CutPrefix(version, "BIRD version "); !ok || !stable3.MatchString(v) {
		return fmt.Errorf("BIRD syntax checker %q: --bird-mode=3 requires BIRD %s, --version reported %q", binary, Supported3, version)
	}
	return nil
}
