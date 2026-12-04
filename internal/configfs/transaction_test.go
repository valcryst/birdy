package configfs_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configfs"
)

// A write that fails after earlier files were already replaced must leave the
// tree byte-identical to what it was, and must not leave the files it created.
func TestCommitRestoresPreviousTreeWhenAWriteFails(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "entry.conf", "entry v1\n", 0o600)
	writeTestFile(t, dir, "keep.conf", "untouched\n", 0o640)
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Errorf("make %s writable again: %v", locked, err)
		}
	})
	tree := openTestTree(t, dir)

	// fresh.conf is created and entry.conf is replaced before the third write
	// hits a directory the process cannot write, so both earlier writes stand on
	// disk when the failure happens.
	manifest, err := tree.Commit([]configfs.FileChange{
		{Path: "fresh.conf", Content: []byte("created\n")},
		{Path: "entry.conf", Content: []byte("entry v2\n")},
		{Path: "locked/late.conf", Content: []byte("never\n")},
	})

	if err == nil {
		t.Fatalf("Commit into an unwritable directory error = nil, want the write to fail")
	}
	if manifest == nil {
		t.Fatal("Commit returned no manifest, so the caller cannot restore or retry")
	}
	assertFileContent(t, dir, "entry.conf", "entry v1\n")
	assertFileMode(t, dir, "entry.conf", 0o600)
	assertNoFile(t, dir, "fresh.conf")
	assertNoFile(t, dir, "locked/late.conf")
	assertFileContent(t, dir, "keep.conf", "untouched\n")
}

// A planned path outside the tree is refused before anything is read or written.
func TestCommitRefusesPathsOutsideTheTree(t *testing.T) {
	paths := map[string]string{
		"parent traversal": "../outside.conf",
		"absolute path":    "/etc/bird.conf",
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			dir := newTestTreeDir(t)
			tree := openTestTree(t, dir)

			manifest, err := tree.Commit([]configfs.FileChange{{Path: path, Content: []byte("x\n")}})

			if !errors.Is(err, configfs.ErrPathOutsideTree) {
				t.Fatalf("Commit(%q) error = %v, want ErrPathOutsideTree", path, err)
			}
			if manifest != nil {
				t.Errorf("Commit(%q) returned a manifest, want none: nothing was read", path)
			}
			assertDirEmpty(t, dir)
			assertNoFile(t, filepath.Dir(dir), "outside.conf")
		})
	}
}

// A planned file that is a symlink is refused: a snapshot would read the link's
// target while the rename replaces the link itself.
func TestCommitRefusesASymlinkedFile(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "real.conf", "real\n", 0o640)
	if err := os.Symlink("real.conf", filepath.Join(dir, "link.conf")); err != nil {
		t.Fatal(err)
	}
	tree := openTestTree(t, dir)

	_, err := tree.Commit([]configfs.FileChange{{Path: "link.conf", Content: []byte("through the link\n")}})

	if !errors.Is(err, configfs.ErrSymlinkFile) {
		t.Fatalf("Commit(link.conf) error = %v, want ErrSymlinkFile", err)
	}
	info, err := os.Lstat(filepath.Join(dir, "link.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Error("link.conf is a regular file now, want the symlink left as it was")
	}
	assertFileContent(t, dir, "real.conf", "real\n")
}

// The tree is bounded by the kernel, not only by the path syntax: a symlinked
// directory cannot carry a write out of the tree.
func TestCommitRefusesASymlinkedDirectoryThatLeavesTheTree(t *testing.T) {
	dir := newTestTreeDir(t)
	outside := filepath.Join(filepath.Dir(dir), "outside")
	if err := os.Mkdir(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	tree := openTestTree(t, dir)

	manifest, err := tree.Commit([]configfs.FileChange{{Path: "escape/late.conf", Content: []byte("outside the tree\n")}})

	if err == nil {
		t.Fatal("Commit through a symlinked directory outside the tree error = nil, want a refusal")
	}
	if manifest != nil {
		t.Errorf("Commit returned a manifest, want none: nothing was read")
	}
	assertNoFile(t, outside, "late.conf")
}

// The pending flow: capture the confirmed state, write the candidate, and put the
// confirmed state back when the candidate is not confirmed. The restore must use
// only the manifest's own files.
func TestRestoreAfterPendingWritePutsBackTheConfirmedState(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "bird.conf", "confirmed\n", 0o640)
	tree := openTestTree(t, dir)

	confirmed, err := tree.Snapshot([]string{"bird.conf", "bgp.d/pending.conf"})
	if err != nil {
		t.Fatalf("Snapshot of the confirmed state: %v", err)
	}
	if _, err := tree.Commit([]configfs.FileChange{
		{Path: "bird.conf", Content: []byte("candidate\n")},
		{Path: "bgp.d/pending.conf", Content: []byte("new peer\n")},
	}); err != nil {
		t.Fatalf("Commit of the candidate: %v", err)
	}
	writeTestFile(t, dir, "bgp.d/operator.conf", "created after the snapshot\n", 0o640)

	if err := tree.Restore(confirmed); err != nil {
		t.Fatalf("Restore of the confirmed state: %v", err)
	}

	assertFileContent(t, dir, "bird.conf", "confirmed\n")
	assertNoFile(t, dir, "bgp.d/pending.conf")
	assertFileContent(t, dir, "bgp.d/operator.conf", "created after the snapshot\n")
}

func newTestTreeDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "config")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openTestTree(t *testing.T, dir string) *configfs.Tree {
	t.Helper()
	tree, err := configfs.OpenTree(dir)
	if err != nil {
		t.Fatalf("OpenTree(%q): %v", dir, err)
	}
	t.Cleanup(func() {
		if err := tree.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return tree
}

func writeTestFile(t *testing.T, dir, name, content string, mode fs.FileMode) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertFileContent(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if string(got) != want {
		t.Errorf("%s content = %q, want %q", name, got, want)
	}
}

func assertFileMode(t *testing.T, dir, name string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("stat %s: %v", name, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %v, want %v", name, got, want)
	}
}

func assertNoFile(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists (lstat error = %v), want it absent", name, err)
	}
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 0 {
		t.Errorf("%s entries = %v, want none", dir, names)
	}
}

// A file that changed after the caller read it is not written and the files written
// before it are put back, so a plan built on another state leaves none of itself behind.
func TestCommitIfUnchangedStopsAtAFileThatChangedUnderThePlan(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "first.conf", "first v1\n", 0o640)
	writeTestFile(t, dir, "second.conf", "second v1\n", 0o640)
	tree := openTestTree(t, dir)

	manifest, err := tree.CommitIfUnchanged([]configfs.FileChange{
		{Path: "first.conf", Content: []byte("first v2\n")},
		{Path: "second.conf", Content: []byte("second v2\n")},
	}, func(current configfs.ManifestEntry) bool {
		if current.Path == "second.conf" {
			// The guard is where another writer can land between the snapshot and
			// this check, which is the window this test is about.
			writeTestFile(t, dir, "second.conf", "second edited elsewhere\n", 0o640)
			return false
		}
		return string(current.Content) == "first v1\n"
	})

	if !errors.Is(err, configfs.ErrFileChanged) {
		t.Fatalf("CommitIfUnchanged error = %v, want ErrFileChanged", err)
	}
	if manifest == nil {
		t.Fatal("CommitIfUnchanged returned no manifest, so the caller cannot restore")
	}
	assertFileContent(t, dir, "first.conf", "first v1\n")
	assertFileContent(t, dir, "second.conf", "second edited elsewhere\n")
}

// A rename that lands before the directory sync fails has still replaced the file, so
// the rollback has to put that file back, not only the entries before it.
func TestCommitRestoresTheFileWhoseDirectorySyncFailedAfterTheRename(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "bird.conf", "bird v1\n", 0o640)
	writeTestFile(t, dir, "bgp.d/peer.conf", "peer v1\n", 0o640)
	tree := openTestTree(t, dir)
	// Write and execute let the temporary file and the rename through; opening a
	// directory to flush it needs read permission, which the root loses only after
	// the snapshot.
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("make %s readable again: %v", dir, err)
		}
	})

	manifest, err := tree.Commit([]configfs.FileChange{
		{Path: "bgp.d/peer.conf", Content: []byte("peer v2\n")},
		{Path: "bird.conf", Content: []byte("bird v2\n")},
	})

	if err == nil {
		t.Fatal("Commit into a directory it cannot sync error = nil, want the sync to fail")
	}
	if manifest == nil {
		t.Fatal("Commit returned no manifest, so the caller cannot restore")
	}
	assertFileContent(t, dir, "bgp.d/peer.conf", "peer v1\n")
	assertFileContent(t, dir, "bird.conf", "bird v1\n")
}

// The pending flow restores from a manifest kept in a record, so an entry birdy cannot
// read back is reported and the entries it can verify still go back.
func TestRestoreIfUnchangedPutsBackTheFilesItCanStillVerify(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "bird.conf", "candidate\n", 0o640)
	// A directory where the manifest expects a file cannot be read back.
	if err := os.MkdirAll(filepath.Join(dir, "bgp.d", "peer.conf"), 0o750); err != nil {
		t.Fatal(err)
	}
	tree := openTestTree(t, dir)
	confirmed := &configfs.Manifest{Entries: []configfs.ManifestEntry{
		{Path: "bgp.d/peer.conf", Existed: true, Content: []byte("confirmed peer\n"), Mode: 0o640},
		{Path: "bird.conf", Existed: true, Content: []byte("confirmed\n"), Mode: 0o640},
	}}

	skipped, err := tree.RestoreIfUnchanged(confirmed, func(current configfs.ManifestEntry) bool {
		return string(current.Content) == "candidate\n"
	})

	if err == nil {
		t.Fatal("RestoreIfUnchanged error = nil, want the unreadable entry reported")
	}
	if len(skipped) != 0 {
		t.Errorf("skipped = %v, want none: the unreadable entry is a failure, not an edit", skipped)
	}
	assertFileContent(t, dir, "bird.conf", "confirmed\n")
}

// A file that holds neither the confirmed nor the candidate bytes belongs to someone
// else. The restore leaves it as it is, names it, and still puts the others back.
func TestRestoreIfUnchangedLeavesAFileItCannotAttribute(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "bird.conf", "candidate\n", 0o640)
	writeTestFile(t, dir, "bgp.d/peer.conf", "written outside birdy\n", 0o640)
	tree := openTestTree(t, dir)
	confirmed := &configfs.Manifest{Entries: []configfs.ManifestEntry{
		{Path: "bird.conf", Existed: true, Content: []byte("confirmed\n"), Mode: 0o640},
		{Path: "bgp.d/peer.conf", Existed: true, Content: []byte("confirmed peer\n"), Mode: 0o640},
	}}

	skipped, err := tree.RestoreIfUnchanged(confirmed, func(current configfs.ManifestEntry) bool {
		return string(current.Content) == "candidate\n"
	})

	if err != nil {
		t.Fatalf("RestoreIfUnchanged error = %v, want the attributable file restored", err)
	}
	if len(skipped) != 1 || skipped[0] != "bgp.d/peer.conf" {
		t.Errorf("skipped = %v, want [bgp.d/peer.conf]", skipped)
	}
	assertFileContent(t, dir, "bird.conf", "confirmed\n")
	assertFileContent(t, dir, "bgp.d/peer.conf", "written outside birdy\n")
}

// A rollback may only replace a file that still holds what this plan wrote there. An
// edit someone else made to an earlier path while a later one is refused stays.
func TestCommitIfUnchangedKeepsAnEarlierFileEditedDuringTheRollback(t *testing.T) {
	dir := newTestTreeDir(t)
	writeTestFile(t, dir, "first.conf", "first v1\n", 0o640)
	writeTestFile(t, dir, "second.conf", "second v1\n", 0o640)
	tree := openTestTree(t, dir)

	manifest, err := tree.CommitIfUnchanged([]configfs.FileChange{
		{Path: "first.conf", Content: []byte("first v2\n")},
		{Path: "second.conf", Content: []byte("second v2\n")},
	}, func(current configfs.ManifestEntry) bool {
		if current.Path == "second.conf" {
			writeTestFile(t, dir, "first.conf", "first edited elsewhere\n", 0o640)
			return false
		}
		return string(current.Content) == "first v1\n"
	})

	if !errors.Is(err, configfs.ErrFileChanged) {
		t.Fatalf("CommitIfUnchanged error = %v, want ErrFileChanged", err)
	}
	if manifest == nil {
		t.Fatal("CommitIfUnchanged returned no manifest, so the caller cannot restore")
	}
	assertFileContent(t, dir, "first.conf", "first edited elsewhere\n")
	assertFileContent(t, dir, "second.conf", "second v1\n")
	if got := err.Error(); !strings.Contains(got, "first.conf") {
		t.Errorf("error = %q, want it to name the path the rollback left alone", got)
	}
}
