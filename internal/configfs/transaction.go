package configfs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
)

// Commit writes every change as one transaction and returns the manifest of what
// the tree looked like before it. All paths are validated and captured before
// the first byte is written; if a write fails anyway, the captured state is put
// back, including removing the files this transaction created, and the returned
// error says whether that restore succeeded. The manifest comes back even when
// the write failed, so a caller can persist it or retry the restore.
func (t *Tree) Commit(changes []FileChange) (*Manifest, error) {
	return t.CommitIfUnchanged(changes, nil)
}

// CommitIfUnchanged guards each file separately. The check and rename are not atomic.
// On failure, rollback leaves files that no longer hold the planned bytes alone.
func (t *Tree) CommitIfUnchanged(changes []FileChange, unchanged func(current ManifestEntry) bool) (*Manifest, error) {
	paths := make([]string, len(changes))
	for i, change := range changes {
		paths[i] = change.Path
	}
	manifest, err := t.Snapshot(paths)
	if err != nil {
		return nil, err
	}
	written, err := t.writeChanges(changes, unchanged)
	if err != nil {
		return manifest, t.rollback(changes, manifest, written, err)
	}
	return manifest, nil
}

func (t *Tree) rollback(changes []FileChange, manifest *Manifest, written int, cause error) error {
	if written == 0 {
		return fmt.Errorf("configfs: write %q stopped before touching the tree: %w", t.dir, cause)
	}
	skipped, err := t.RestoreIfUnchanged(&Manifest{Entries: manifest.Entries[:written]}, writtenByPlan(changes[:written]))
	if err != nil {
		if len(skipped) != 0 {
			return fmt.Errorf("configfs: write %q failed (%w) and its previous state could not be restored: %w; left alone: %s",
				t.dir, cause, err, strings.Join(skipped, ", "))
		}
		return fmt.Errorf("configfs: write %q failed (%w) and its previous state could not be restored: %w", t.dir, cause, err)
	}
	if len(skipped) != 0 {
		return fmt.Errorf("configfs: write %q failed, previous state restored except %s, which changed after this write: %w",
			t.dir, strings.Join(skipped, ", "), cause)
	}
	return fmt.Errorf("configfs: write %q failed, previous state restored: %w", t.dir, cause)
}

func writtenByPlan(changes []FileChange) func(current ManifestEntry) bool {
	written := make(map[string][]byte, len(changes))
	for _, change := range changes {
		written[change.Path] = change.Content
	}
	return func(current ManifestEntry) bool {
		content, planned := written[current.Path]
		return planned && current.Existed && bytes.Equal(content, current.Content)
	}
}

// writeChanges writes the changes in plan order; the first failure stops it and
// reports how many entries reached the tree, the failed one included when its rename
// already replaced the file. Snapshot has already validated the paths.
func (t *Tree) writeChanges(changes []FileChange, unchanged func(ManifestEntry) bool) (int, error) {
	for i, change := range changes {
		if unchanged != nil {
			if err := t.checkUnchanged(change.Path, unchanged); err != nil {
				return i, err
			}
		}
		mode, err := plannedPerm(change.Mode)
		if err != nil {
			return i, fmt.Errorf("configfs: plan %q: %w", change.Path, err)
		}
		replaced, err := t.writeFileAtomic(change.Path, change.Content, mode)
		if err != nil {
			if replaced {
				return i + 1, err
			}
			return i, err
		}
	}
	return len(changes), nil
}

func (t *Tree) checkUnchanged(path string, unchanged func(ManifestEntry) bool) error {
	current, err := t.captureFile(path)
	if err != nil {
		return err
	}
	if unchanged(current) {
		return nil
	}
	return fmt.Errorf("configfs: %q in %q: %w", path, t.dir, ErrFileChanged)
}

// writeFileAtomic writes content to path so that a crash leaves either the
// previous file or the new one, never a half-written one. A missing parent
// directory is created first. replaced reports that the path now holds the new
// content, which a failed directory sync does not undo: the rename is done, only its
// durability is in doubt.
func (t *Tree) writeFileAtomic(path string, content []byte, mode fs.FileMode) (replaced bool, err error) {
	dir := filepath.Dir(path)
	if dir != "." {
		if err := t.root.MkdirAll(dir, 0o750); err != nil {
			return false, fmt.Errorf("configfs: create directory %q in %q: %w", dir, t.dir, err)
		}
	}
	tempName, err := t.writeTemporaryFile(dir, content, mode)
	if err != nil {
		return false, err
	}
	if err := t.root.Rename(tempName, path); err != nil {
		if removeErr := t.root.Remove(tempName); removeErr != nil {
			return false, fmt.Errorf("configfs: rename %q into place in %q (%w) and drop the temporary file: %w",
				path, t.dir, err, removeErr)
		}
		return false, fmt.Errorf("configfs: rename %q into place in %q: %w", path, t.dir, err)
	}
	if err := t.syncDirectory(dir); err != nil {
		return true, err
	}
	return true, nil
}

// removeFile deletes path and makes the deletion durable. A path that is already
// gone is not an error: the transaction's own write may never have reached it.
func (t *Tree) removeFile(path string) error {
	err := t.root.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("configfs: remove %q in %q: %w", path, t.dir, err)
	}
	return t.syncDirectory(filepath.Dir(path))
}

// writeTemporaryFile creates the temporary file the rename needs and returns its
// name inside dir. It stays readable by nobody else until it gets its final mode
// before the rename.
func (t *Tree) writeTemporaryFile(dir string, content []byte, mode fs.FileMode) (string, error) {
	file, name, err := t.createTemporaryFile(dir)
	if err != nil {
		return "", err
	}
	if err := writeAndSync(file, content, mode); err != nil {
		if removeErr := t.root.Remove(name); removeErr != nil {
			return "", fmt.Errorf("configfs: fill temporary file in %q (%w) and drop it: %w", t.dir, err, removeErr)
		}
		return "", fmt.Errorf("configfs: fill temporary file in %q: %w", t.dir, err)
	}
	return name, nil
}

func (t *Tree) createTemporaryFile(dir string) (*os.File, string, error) {
	for range tempFileAttempts {
		name := filepath.Join(dir, fmt.Sprintf(".configfs-tmp-%016x", rand.Uint64()))
		file, err := t.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return file, name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", fmt.Errorf("configfs: create temporary file in %q: %w", dir, err)
		}
	}
	return nil, "", fmt.Errorf("configfs: create temporary file in %q: every name taken", dir)
}

// writeAndSync fills a fresh temporary file and closes it; a failure leaves the
// file behind for the caller to remove.
func writeAndSync(file *os.File, content []byte, mode fs.FileMode) error {
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// syncDirectory flushes a directory so a rename or removal inside it survives a
// crash. Unlike a best-effort flush after a completed write, a failure here is
// reported: it means the change may not be on disk.
func (t *Tree) syncDirectory(dir string) error {
	handle, err := t.root.Open(dir)
	if err != nil {
		return fmt.Errorf("configfs: open directory %q in %q to sync: %w", dir, t.dir, err)
	}
	syncErr := handle.Sync()
	closeErr := handle.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		return fmt.Errorf("configfs: sync directory %q in %q: %w", dir, t.dir, err)
	}
	return nil
}
