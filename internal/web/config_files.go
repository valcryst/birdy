package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// configDir is the directory bird.conf lives in; birdy.d/ sits beside it.
func (s *Server) configDir() string { return filepath.Dir(s.birdConfPath) }

// birdyIncludeDir is the directory birdy writes its per-section files into and
// owns exclusively.
func (s *Server) birdyIncludeDir() string { return filepath.Join(s.configDir(), birdconf.IncludeDir) }

// syncFile flushes an open file or directory to stable storage. A variable so a
// test can see what is synced, and in which order.
var syncFile = func(f *os.File) error { return f.Sync() }

// syncDir flushes a directory, making a rename inside it durable. Best-effort:
// some filesystems cannot sync a directory and say so with an error, and by
// then the rename has happened and the file's own content is already flushed.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = syncFile(d)
}

// atomicWriteFile writes content to path via a temp file in the same directory
// and a rename, so a reader never sees a half-written file. 0640 keeps session
// passwords readable only by birdy and BIRD's group.
//
// The temp file is synced before the rename and the directory after it. Without
// the first, a power cut shortly after the rename can leave the new name
// pointing at an empty or truncated file; without the second, the rename itself
// may not have reached the disk. Either way BIRD would come back up on a config
// nobody applied, or fail to start.
func atomicWriteFile(path, content string, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".birdy-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := syncFile(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

func copyFile(src, dst string, perm os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return atomicWriteFile(dst, string(data), perm)
}

// writeFileSet writes bird.conf and its birdy.d/ includes. Includes are written
// first (each atomically) so bird.conf never references a file that is not yet
// there, then bird.conf, then any stale birdy.d/*.conf the set no longer includes
// is removed. birdy owns birdy.d exclusively, so pruning only ever touches its
// own files. A set with no includes is the single-file layout: bird.conf is
// written and birdy.d is cleared.
//
// The write is not atomic across the whole set, but nothing reads it until birdy
// itself asks BIRD to reconfigure, which happens only after this returns.
//
// Include names are paths relative to the config directory, and a set can come
// from the database (a stored version, a pending apply), so every name is
// checked against what the renderer produces before the first file is written:
// one bad name refuses the whole set. Stored sets are verified more thoroughly
// where they are read (fileSetFor); this is the check at the point of the write,
// which holds whatever path a set took to get here.
func (s *Server) writeFileSet(set birdconf.FileSet) error {
	for _, f := range set.Includes {
		if err := birdconf.ValidIncludeName(f.Name); err != nil {
			return err
		}
	}
	keep := make(map[string]bool, len(set.Includes))
	for _, f := range set.Includes {
		abs := filepath.Join(s.configDir(), filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
			return err
		}
		if err := atomicWriteFile(abs, f.Body, 0o640); err != nil {
			return err
		}
		keep[filepath.Base(abs)] = true
	}
	if err := atomicWriteFile(s.birdConfPath, set.Entry, 0o640); err != nil {
		return err
	}
	return s.pruneIncludeDir(keep)
}

// pruneIncludeDir removes every *.conf in birdy.d that is not in keep. A nil or
// empty keep clears the directory. A missing directory is fine.
func (s *Server) pruneIncludeDir(keep map[string]bool) error {
	entries, err := os.ReadDir(s.birdyIncludeDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		if keep[e.Name()] {
			continue
		}
		if err := os.Remove(filepath.Join(s.birdyIncludeDir(), e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// fileSetFor reconstructs the on-disk layout a stored version should write. A
// version saved with the split layout carries the exact set; an older
// single-file version falls back to writing its text as bird.conf alone. A
// version recorded in adaptive mode has neither and is refused: its files are the
// operator's own, and only the adaptive writer may touch them.
//
// The set is data from the database, and it is about to become file names and
// file contents, so it is verified here: its names are ones the renderer
// produces, and it says the same thing as the version's config text, the text
// `bird -p` checks and the operator sees. See FileSet.Verify.
func (s *Server) fileSetFor(v store.ConfigVersion) (birdconf.FileSet, error) {
	// An adaptive version holds source files and a draft, not a rendered set. Handing
	// it to the native writer would write what bird -p checked as bird.conf, so it is
	// refused before anything is read out of the row.
	if v.FileFormat == store.ConfigFileFormatSource || versionModeOf(v) == store.ConfigModeAdaptive {
		return birdconf.FileSet{}, errors.New("the version was written in adaptive mode and holds no rendered file set")
	}
	if v.ConfigFiles == "" {
		return birdconf.FileSet{Entry: v.ConfigText}, nil
	}
	var set birdconf.FileSet
	if err := json.Unmarshal([]byte(v.ConfigFiles), &set); err != nil {
		return birdconf.FileSet{}, fmt.Errorf("decode the stored file set: %w", err)
	}
	if err := set.Verify(v.ConfigText, s.configDir()); err != nil {
		return birdconf.FileSet{}, err
	}
	return set, nil
}
