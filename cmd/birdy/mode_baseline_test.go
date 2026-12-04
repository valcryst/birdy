package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

// A baseline records the bytes each file has and the order BIRD loads them in.
// Trailing spaces and a blank include line stay in the digests: a normalization
// would let a whitespace edit pass as the state birdy adopted.
func TestReadDiskConfigHashesRawBytesInIncludeOrder(t *testing.T) {
	root := t.TempDir()
	entry := writeTestFile(t, root, "etc/bird/bird.conf",
		"router id 192.0.2.1;   \ninclude \"/etc/bird/peers.conf\";\n")
	included := writeTestFile(t, root, "etc/bird/peers.conf", "protocol bgp edge1 {\n}\n")

	disk, err := readDiskConfig(root, entry)
	if err != nil {
		t.Fatalf("readDiskConfig: %v", err)
	}

	wantFiles := []store.ConfigBaselineFile{
		{Path: entry, SHA256: wantDigest("router id 192.0.2.1;   \ninclude \"/etc/bird/peers.conf\";\n")},
		{Path: included, SHA256: wantDigest("protocol bgp edge1 {\n}\n")},
	}
	if disk.baseline.Root != root || disk.baseline.Entry != entry {
		t.Errorf("root=%q entry=%q, want %q and %q", disk.baseline.Root, disk.baseline.Entry, root, entry)
	}
	if len(disk.baseline.Files) != len(wantFiles) {
		t.Fatalf("%d files in the baseline, want %d: %+v", len(disk.baseline.Files), len(wantFiles), disk.baseline.Files)
	}
	for i, want := range wantFiles {
		if disk.baseline.Files[i] != want {
			t.Errorf("file %d = %+v, want %+v", i, disk.baseline.Files[i], want)
		}
	}

	// BIRD reads the entry file with the include replaced by its content; the
	// newline that followed the include statement stays.
	wantLogical := "router id 192.0.2.1;   \nprotocol bgp edge1 {\n}\n\n"
	if disk.logical != wantLogical {
		t.Errorf("logical config = %q, want %q", disk.logical, wantLogical)
	}
	if got, want := disk.baseline.LogicalHash, wantDigest(wantLogical); got != want {
		t.Errorf("logical hash = %q, want %q", got, want)
	}
}

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// wantDigest is the expected digest of exactly these bytes, computed without
// the code under test so a normalization there cannot agree with the test.
func wantDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}
