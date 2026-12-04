// Package configfs writes a directory of BIRD config files as one all-or-nothing
// file transaction.
//
// Every path is relative to the config directory and resolved through an
// os.Root, so a transaction cannot reach a file outside it, not even through a
// symlink. Before the first byte is written, a transaction captures the previous
// state of every file it plans to touch in a Manifest, which is what a failed
// write or a later Restore puts back.
//
// Snapshot and Restore are also usable on their own, which is what a pending
// apply needs: capture the confirmed state, write the candidate, and put the
// confirmed state back when the candidate is not confirmed in time.
//
// A Tree is not safe for concurrent use. The caller serializes transactions; a
// lock inside Tree could not cover the gap between Snapshot and Restore.
package configfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// defaultConfigPerm is the mode a written file gets when the change names none.
// It is the mode birdy's native config writer uses: readable by birdy and BIRD's
// group, by nobody else.
const defaultConfigPerm fs.FileMode = 0o640

// tempFileAttempts bounds the retries when a temporary file name is taken. A
// collision needs an existing file with a random 64-bit name; two attempts are
// already beyond coincidence.
const tempFileAttempts = 3

var (
	// ErrPathOutsideTree reports a planned path that is not a normalized
	// relative path inside the config directory.
	ErrPathOutsideTree = errors.New("path outside the config tree")

	// ErrSymlinkFile reports a planned file that is a symbolic link. A snapshot
	// would read the link's target while the rename replaces the link itself, so
	// the transaction would restore the wrong file at the wrong name.
	ErrSymlinkFile = errors.New("planned file is a symlink")

	// ErrFileChanged reports a planned file whose content is no longer the one the
	// caller's change was computed from.
	ErrFileChanged = errors.New("file changed since the caller read it")
)

// Tree is an open config directory. It is the only way this package reaches a
// file: paths are relative to the directory and cannot leave it.
type Tree struct {
	dir  string
	root *os.Root
}

// OpenTree opens dir as the root of a config tree. dir must exist. The returned
// Tree holds the directory open, so it keeps referring to the same directory
// even if its path is renamed, and must be closed when the caller is done.
func OpenTree(dir string) (*Tree, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("configfs: resolve config dir %q: %w", dir, err)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("configfs: open config dir %q: %w", abs, err)
	}
	return &Tree{dir: abs, root: root}, nil
}

// Close releases the directory handle. Transactions on a closed Tree fail.
func (t *Tree) Close() error {
	if err := t.root.Close(); err != nil {
		return fmt.Errorf("configfs: close config dir %q: %w", t.dir, err)
	}
	return nil
}

// FileChange is one planned file write. Path is relative to the tree, slash
// separated and already normalized: no empty element, no ".", no "..", no
// leading slash. Mode applies to the file as a whole; 0 means defaultConfigPerm
// and any bit beyond the permission bits is refused.
type FileChange struct {
	Path    string
	Content []byte
	Mode    fs.FileMode
}

func localConfigPath(path string) (string, error) {
	if path == "." || !fs.ValidPath(path) {
		return "", fmt.Errorf("configfs: %w: %q", ErrPathOutsideTree, path)
	}
	return path, nil
}

func plannedPerm(mode fs.FileMode) (fs.FileMode, error) {
	if mode&^fs.ModePerm != 0 {
		return 0, fmt.Errorf("configfs: mode %v has bits beyond the permission bits", mode)
	}
	if mode == 0 {
		return defaultConfigPerm, nil
	}
	return mode, nil
}
