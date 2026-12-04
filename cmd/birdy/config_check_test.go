//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	birdconf "github.com/floreabogdan/birdy/internal/render"
)

func TestCheckVerdictSeparatesWarningsFromErrors(t *testing.T) {
	const (
		warnLine = `2026-12-04 10:00:00.123456 [0001] <WARN> bird.conf:12:3: password option is deprecated`
		errLine  = `2026-12-04 10:00:00.123456 [0001] <FATAL> bird.conf:12:3 syntax error`
	)
	for _, tc := range []struct {
		name         string
		result       birdconf.CheckResult
		wantErrors   []string
		wantWarnings []string
		wantFailed   bool
	}{
		{
			name:         "a warning beside a successful check is not an error",
			result:       birdconf.CheckResult{OK: true, Output: warnLine + "\n"},
			wantWarnings: []string{warnLine},
		},
		{
			name:       "a rejected config reports its error",
			result:     birdconf.CheckResult{Output: errLine + "\n"},
			wantErrors: []string{errLine},
			wantFailed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verdict := newCheckVerdict(tc.result)
			if !slices.Equal(verdict.Errors, tc.wantErrors) {
				t.Errorf("errors = %q, want %q", verdict.Errors, tc.wantErrors)
			}
			if !slices.Equal(verdict.Warnings, tc.wantWarnings) {
				t.Errorf("warnings = %q, want %q", verdict.Warnings, tc.wantWarnings)
			}
			if verdict.Failed() != tc.wantFailed {
				t.Errorf("Failed() = %v, want %v", verdict.Failed(), tc.wantFailed)
			}
		})
	}
}

// A checker of the wrong version cannot answer the question the command asks.
// Reporting "ok" there would hand out a BIRD 2 verdict for a BIRD 3 config.
func TestConfigCheckSkipsCheckerThatIsNotBird3(t *testing.T) {
	root := t.TempDir()
	writeConfigFile(t, root, "bird.conf", "protocol device {\n  scan time 10;\n}\n")
	flags := configTargetFlags{
		Target: configTarget{Root: root, Entry: "bird.conf"},
		Binary: fakeBirdBinary(t, "2.0.7", "exit 0"),
	}

	var out bytes.Buffer
	err := runConfigCheck(context.Background(), flags, &out)

	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Fatalf("config check error = %v, want a skipped error", err)
	}
	got := out.String()
	if !strings.Contains(got, "check: skipped (") || !strings.Contains(got, "BIRD version 2.0.7") {
		t.Errorf("output = %q, want a skipped verdict naming BIRD 2.0.7", got)
	}
	if strings.Contains(got, "check: ok") {
		t.Errorf("output = %q, want no ok verdict for a config the checker did not read", got)
	}
}

// checkCaptureEnv names the file the fake bird executable copies the candidate
// it was asked to check to.
const checkCaptureEnv = "BIRDY_TEST_CHECK_CAPTURE"

// The gate only means something when it sees the config birdy would write. A
// redacted copy would pass here while the candidate itself is rejected, so the
// checker has to receive the secrets too.
func TestConfigCheckValidatesTheUnredactedCandidate(t *testing.T) {
	const peers = `protocol bgp PEER {
  local as 65000;
  neighbor 192.0.2.1 as 65001;
  password "s3cret-value";
  ipv4 { import all; export all; };
}
protocol bgp AO {
  local as 65000;
  neighbor 192.0.2.2 as 65001;
  authentication ao;
  keys { key { send id 1; recv id 2; secret "ao-secret"; }; };
  ipv4 { import all; export all; };
}
`
	root := t.TempDir()
	writeConfigFile(t, root, "bird.conf", "router id 192.0.2.1;\ninclude \"/peers.conf\";")
	writeConfigFile(t, root, "peers.conf", peers)
	capturePath := filepath.Join(t.TempDir(), "checked.conf")
	t.Setenv(checkCaptureEnv, capturePath)
	checkScript := `while [ $# -gt 0 ]; do
  if [ "$1" = "-c" ]; then cp "$2" "$` + checkCaptureEnv + `"; fi
  shift
done
exit 0`
	flags := configTargetFlags{
		Target: configTarget{Root: root, Entry: "bird.conf"},
		Binary: fakeBirdBinary(t, "3.3.4", checkScript),
	}

	var out bytes.Buffer
	if err := runConfigCheck(context.Background(), flags, &out); err != nil {
		t.Fatalf("config check: %v", err)
	}

	checked, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read the config the checker got: %v", err)
	}
	if want := "router id 192.0.2.1;\n" + peers; string(checked) != want {
		t.Errorf("the checker got %q, want the candidate as written %q", checked, want)
	}
}

// bird quotes the token it choked on in some errors. A session password or a
// TCP-AO key secret in that text would end up in a terminal, a log or a ticket.
func TestConfigCheckMasksEverySecretInCheckerOutput(t *testing.T) {
	root := t.TempDir()
	writeConfigFile(t, root, "bird.conf", `router id 192.0.2.1;
protocol bgp PEER {
  local as 65000;
  neighbor 192.0.2.1 as 65001;
  password "s3cret-value";
  ipv4 { import all; export all; };
}
protocol bgp AO {
  local as 65000;
  neighbor 192.0.2.2 as 65001;
  authentication ao;
  keys { key { send id 1; recv id 2; secret "ao-secret"; }; };
  ipv4 { import all; export all; };
}
`)
	checkScript := `echo 'bird: <FATAL> bird.conf:5:3 syntax error near "s3cret-value"'
echo 'bird: <FATAL> bird.conf:12:14 syntax error near "ao-secret"'
exit 1`
	flags := configTargetFlags{
		Target: configTarget{Root: root, Entry: "bird.conf"},
		Binary: fakeBirdBinary(t, "3.3.4", checkScript),
	}

	var out bytes.Buffer
	err := runConfigCheck(context.Background(), flags, &out)

	if err == nil || !strings.Contains(err.Error(), "2 errors") {
		t.Fatalf("config check error = %v, want two errors", err)
	}
	got := out.String()
	for _, secret := range []string{"s3cret-value", "ao-secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("output prints the secret %q: %q", secret, got)
		}
	}
	if masked := strings.Count(got, `"********"`); masked != 2 {
		t.Errorf("output = %q, want both quoted secrets replaced by the mask", got)
	}
	if !strings.Contains(got, "check: failed (2 errors)") {
		t.Errorf("output = %q, want a failed verdict", got)
	}
}

// Without the secrets to remove, bird's words are not printed at all: an
// unterminated literal leaves the extent of a secret unknown, so the command
// falls back to the class of the result.
func TestConfigCheckWithholdsOutputItCannotMask(t *testing.T) {
	logical := "protocol bgp PEER {\n  password \"s3cret-value;\n}\n"
	checkScript := `echo 'bird: <FATAL> bird.conf:2:3 syntax error near s3cret-value'
exit 1`

	verdict := checkConfigCandidate(context.Background(), fakeBirdBinary(t, "3.3.4", checkScript), logical)
	var out bytes.Buffer
	writeCheckVerdict(&out, verdict)

	if len(verdict.Errors) != 1 || verdict.Errors[0] != "bird -p rejected the config" {
		t.Fatalf("errors = %q, want the generic rejection line", verdict.Errors)
	}
	got := out.String()
	if strings.Contains(got, "s3cret-value") {
		t.Errorf("output prints the partial secret: %q", got)
	}
	if !strings.Contains(got, "note: bird output withheld: ") {
		t.Errorf("output = %q, want a note naming the withheld output", got)
	}
	if !strings.Contains(got, "check: failed (1 error)\n") {
		t.Errorf("output = %q, want a failed verdict", got)
	}
}

// fakeBirdBinary writes a stand-in for the bird executable that reports version
// for --version and otherwise runs checkScript, so a test can accept, reject or
// capture the candidate.
func fakeBirdBinary(t *testing.T, version, checkScript string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird")
	script := "#!/bin/sh\ncase \"$1\" in\n--version) echo \"BIRD version " + version + "\"; exit 0 ;;\nesac\n" + checkScript + "\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake bird binary: %v", err)
	}
	return path
}

// writeConfigFile writes one file of a config tree and returns its path.
func writeConfigFile(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create directory for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}
