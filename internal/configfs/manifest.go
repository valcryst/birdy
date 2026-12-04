package configfs

import (
	"errors"
	"fmt"
	"io/fs"
)

// Manifest is the previous state of every file a transaction planned to write,
// in plan order. Restore puts exactly this state back and touches nothing else.
// The fields carry JSON tags because a pending apply keeps its manifest in its
// record; the bytes survive the round trip unchanged.
type Manifest struct {
	Entries []ManifestEntry `json:"entries"`
}

// ManifestEntry is one file as it was before the transaction. Existed separates a
// file that was absent from one that was empty.
type ManifestEntry struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Content []byte      `json:"content,omitempty"`
	Mode    fs.FileMode `json:"mode,omitempty"`
}

// Snapshot captures the current state of every path, so a later Restore can put
// the tree back as it is now. It is a read: a path that fails validation, is a
// symlink or is not a regular file refuses the whole snapshot and nothing is
// written. An empty path list is not an error and yields a manifest with no
// entries.
func (t *Tree) Snapshot(paths []string) (*Manifest, error) {
	manifest := &Manifest{Entries: make([]ManifestEntry, 0, len(paths))}
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		path, err := localConfigPath(raw)
		if err != nil {
			return nil, err
		}
		if _, twice := seen[path]; twice {
			return nil, fmt.Errorf("configfs: plan lists %q twice", path)
		}
		seen[path] = struct{}{}
		entry, err := t.captureFile(path)
		if err != nil {
			return nil, err
		}
		manifest.Entries = append(manifest.Entries, entry)
	}
	return manifest, nil
}

// Restore puts back what a Snapshot captured: every recorded file gets its
// previous bytes and mode, and a file that did not exist before is removed. A
// file that is not in the manifest is never read, written or removed.
//
// A manifest is data from a caller that may have loaded it from a record, so its
// paths are validated again here. Every entry is attempted even when one fails;
// the failures come back joined. A directory the transaction created is not in
// the manifest and stays behind; the manifest records files.
func (t *Tree) Restore(manifest *Manifest) error {
	if manifest == nil {
		return errors.New("configfs: restore without a manifest")
	}
	var failures []error
	for _, entry := range manifest.Entries {
		if err := t.restoreEntry(entry); err != nil {
			failures = append(failures, err)
		}
	}
	if err := errors.Join(failures...); err != nil {
		return fmt.Errorf("configfs: restore %q: %w", t.dir, err)
	}
	return nil
}

// captureFile records one file as it is now, following no symlink.
func (t *Tree) captureFile(path string) (ManifestEntry, error) {
	info, err := t.root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ManifestEntry{Path: path}, nil
	}
	if err != nil {
		return ManifestEntry{}, fmt.Errorf("configfs: stat %q in %q: %w", path, t.dir, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return ManifestEntry{}, fmt.Errorf("configfs: %w: %q", ErrSymlinkFile, path)
	}
	if !info.Mode().IsRegular() {
		return ManifestEntry{}, fmt.Errorf("configfs: planned file %q in %q is not a regular file", path, t.dir)
	}
	content, err := t.root.ReadFile(path)
	if err != nil {
		return ManifestEntry{}, fmt.Errorf("configfs: read %q in %q: %w", path, t.dir, err)
	}
	return ManifestEntry{Path: path, Existed: true, Content: content, Mode: info.Mode().Perm()}, nil
}

func (t *Tree) restoreEntry(entry ManifestEntry) error {
	path, err := localConfigPath(entry.Path)
	if err != nil {
		return err
	}
	if !entry.Existed {
		return t.removeFile(path)
	}
	mode, err := plannedPerm(entry.Mode)
	if err != nil {
		return fmt.Errorf("configfs: restore %q: %w", path, err)
	}
	if err := t.writeFileAtomic(path, entry.Content, mode); err != nil {
		return fmt.Errorf("configfs: restore %q: %w", path, err)
	}
	return nil
}
