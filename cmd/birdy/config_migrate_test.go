//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// The migration report is the only place an operator sees the candidate, so it
// must name the file a change belongs to, never print a session secret and keep
// its hands off the source tree.
func TestConfigMigrateDiffsRealSourcePathsAndMasksSecrets(t *testing.T) {
	root := t.TempDir()
	writeConfigFile(t, root, "bird.conf", "include \"/bgp.d/peer.conf\";\n")
	peerPath := writeConfigFile(t, root, "bgp.d/peer.conf", `protocol bgp PEER {
  local as 65000;
  neighbor 192.0.2.1 as 65001;
  password "s3cret-value";
  ipv4 { import all; export all; };
}
protocol bgp AO {
  local as 65000;
  neighbor 192.0.2.3 as 65001;
  authentication ao;
  keys { key { send id 1; recv id 2; secret "ao-secret"; }; };
  ipv4 {
    import filter { if otc = 1 then accept; reject; };
    export all;
  };
}
protocol bgp LEGACY {
  local as 65000;
  neighbor 192.0.2.2 as 65001;
  authentication sha1;
  password "another-secret";
  ipv4 { import all; export all; };
}
`)
	flags := configTargetFlags{
		Target: configTarget{Root: root, Entry: "bird.conf"},
		Binary: fakeBirdBinary(t, "3.3.4", "exit 0"),
	}

	var out bytes.Buffer
	if err := runConfigMigrate(context.Background(), flags, &out); err != nil {
		t.Fatalf("config migrate: %v", err)
	}

	got := out.String()
	for _, want := range []string{
		"migrate: 2 changes, 1 left unchanged\n",
		"--- " + peerPath + "\n",
		"+++ " + peerPath + " (migrated)\n",
		"+  authentication md5;\n",
		" password \"********\";\n",
		" keys { key { send id 1; recv id 2; secret \"********\"; }; };\n",
		"left unchanged: " + peerPath + ":",
		"protocol bgp LEGACY sets authentication sha1 next to password; left unchanged",
		"check: ok\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("migration output misses %q", want)
		}
	}
	for _, secret := range []string{"s3cret-value", "ao-secret", "another-secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("migration output prints the secret %q", secret)
		}
	}
	if strings.Contains(got, "warning: ") {
		t.Errorf("migration output reports a warning for a clean candidate")
	}

	onDisk, err := os.ReadFile(peerPath)
	if err != nil {
		t.Fatalf("read source file: %v", err)
	}
	if !strings.Contains(string(onDisk), `password "s3cret-value"`) || strings.Contains(string(onDisk), "authentication md5") {
		t.Errorf("migration wrote to the source file: %q", onDisk)
	}
}

// A migration nobody checked is not a migration. The report is printed, but the
// command fails instead of handing out an unverified candidate as a success.
func TestConfigMigrateDoesNotReportSuccessWithoutMatchingChecker(t *testing.T) {
	root := t.TempDir()
	writeConfigFile(t, root, "bird.conf", `protocol bgp PEER {
  local as 65000;
  neighbor 192.0.2.1 as 65001;
  password "s3cret-value";
  ipv4 { import all; export all; };
}
`)
	flags := configTargetFlags{
		Target: configTarget{Root: root, Entry: "bird.conf"},
		Binary: fakeBirdBinary(t, "2.0.7", "exit 0"),
	}

	var out bytes.Buffer
	err := runConfigMigrate(context.Background(), flags, &out)

	if err == nil || !strings.Contains(err.Error(), "unverified") {
		t.Fatalf("config migrate error = %v, want an unverified error", err)
	}
	got := out.String()
	if !strings.Contains(got, "check: skipped (") {
		t.Errorf("output = %q, want a skipped verdict", got)
	}
	if strings.Contains(got, "check: ok") {
		t.Errorf("output = %q, want no ok verdict for a candidate the checker did not read", got)
	}
	if !strings.Contains(got, "migrate: 1 change, 0 left unchanged\n") {
		t.Errorf("output = %q, want the rewrites reported despite the skipped check", got)
	}
}
