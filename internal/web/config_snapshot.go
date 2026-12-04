package web

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	birdconf "github.com/floreabogdan/birdy/internal/render"
)

// snapshotConfig copies the current config — bird.conf plus every birdy.d/*.conf
// — into a timestamped backup directory and returns its path, or "" when there is
// nothing to back up (no bird.conf yet).
func (s *Server) snapshotConfig(now time.Time) (string, error) {
	if _, err := os.Stat(s.birdConfPath); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	dest := filepath.Join(s.birdBackupDir, "bird."+now.UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(dest, 0o750); err != nil {
		return "", err
	}
	if err := copyFile(s.birdConfPath, filepath.Join(dest, "bird.conf"), 0o640); err != nil {
		return "", err
	}
	if err := s.snapshotIncludes(dest); err != nil {
		return "", err
	}
	return dest, nil
}

// snapshotIncludes copies every birdy.d/*.conf into a snapshot directory. A
// missing include directory is not an error: the snapshot then simply holds none.
func (s *Server) snapshotIncludes(dest string) error {
	entries, err := os.ReadDir(s.birdyIncludeDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dest, birdconf.IncludeDir), 0o750); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		if err := copyFile(filepath.Join(s.birdyIncludeDir(), e.Name()),
			filepath.Join(dest, birdconf.IncludeDir, e.Name()), 0o640); err != nil {
			return err
		}
	}
	return nil
}

// checkBackupPath refuses a backup path that is not one snapshotConfig could
// have returned. The path of a pending apply's backup is stored in the database
// and later read from and copied over bird.conf, so a database restored from a
// crafted backup could otherwise point it at any file birdy can read. Every
// backup birdy has ever made sits directly in the backup directory under a name
// starting "bird.": a snapshot directory "bird.<time>" today, a single file
// "bird.conf.<time>.bak" before the split layout. Empty is valid and means
// there was no config to back up.
//
// The comparison is on cleaned paths, so "<backup dir>/../x" does not pass, and
// it is lexical on purpose: the directory is birdy's own, and what is being
// kept out is a path from the database, not a symlink planted on the router.
func (s *Server) checkBackupPath(backup string) error {
	if backup == "" {
		return nil
	}
	clean := filepath.Clean(backup)
	if filepath.Dir(clean) != filepath.Clean(s.birdBackupDir) || !strings.HasPrefix(filepath.Base(clean), "bird.") {
		return fmt.Errorf("backup path %q is not one of birdy's backups in %s", backup, s.birdBackupDir)
	}
	return nil
}

// restoreConfig makes the live config match a backup, undoing a write. It handles
// both new-style snapshot directories (bird.conf + birdy.d/) and older single
// .bak files. An empty path means the backed-up state was "no config", so
// bird.conf and birdy.d are removed. A path that is not one of birdy's own
// backups is refused before anything is read or written.
func (s *Server) restoreConfig(backup string) error {
	if err := s.checkBackupPath(backup); err != nil {
		return err
	}
	if backup == "" {
		return s.restoreAbsentConfig()
	}
	backup = filepath.Clean(backup) // the path that was checked
	info, err := os.Stat(backup)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return s.restoreLegacyConfig(backup)
	}
	return s.restoreSnapshotDir(backup)
}

// restoreAbsentConfig restores what an empty backup path stands for: there was no
// config before, so bird.conf is gone and birdy.d is empty.
func (s *Server) restoreAbsentConfig() error {
	if err := os.Remove(s.birdConfPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.pruneIncludeDir(nil)
}

// restoreLegacyConfig puts an older single-file .bak back as bird.conf and clears
// the split files, which that layout never had.
func (s *Server) restoreLegacyConfig(backup string) error {
	data, err := os.ReadFile(backup)
	if err != nil {
		return err
	}
	if err := atomicWriteFile(s.birdConfPath, string(data), 0o640); err != nil {
		return err
	}
	return s.pruneIncludeDir(nil)
}

// restoreSnapshotDir puts a snapshot directory back on disk and prunes every
// birdy.d file the snapshot did not hold.
func (s *Server) restoreSnapshotDir(backup string) error {
	data, err := os.ReadFile(filepath.Join(backup, "bird.conf"))
	if err != nil {
		return err
	}
	if err := atomicWriteFile(s.birdConfPath, string(data), 0o640); err != nil {
		return err
	}
	keep, err := s.restoreSnapshotIncludes(backup)
	if err != nil {
		return err
	}
	return s.pruneIncludeDir(keep)
}

// restoreSnapshotIncludes writes a snapshot's include files back into birdy.d and
// returns the set to keep. A snapshot without a birdy.d directory keeps nothing.
func (s *Server) restoreSnapshotIncludes(backup string) (map[string]bool, error) {
	keep := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(backup, birdconf.IncludeDir))
	if errors.Is(err, fs.ErrNotExist) {
		return keep, nil
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.birdyIncludeDir(), 0o750); err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		if err := copyFile(filepath.Join(backup, birdconf.IncludeDir, e.Name()),
			filepath.Join(s.birdyIncludeDir(), e.Name()), 0o640); err != nil {
			return nil, err
		}
		keep[e.Name()] = true
	}
	return keep, nil
}

// rollbackConfig undoes a partial config write. If the undo itself fails, the
// files on disk may no longer match what BIRD is running, so it logs loudly and
// returns a suffix the caller appends to the operator-facing message. An empty
// suffix means the rollback succeeded.
func (s *Server) rollbackConfig(backup string) string {
	if err := s.restoreConfig(backup); err != nil {
		s.log.Error("config rollback failed; bird.conf on disk may not match the running config", "error", err)
		return " WARNING: rolling the config files back also failed, so bird.conf on disk may not match what BIRD is running; check it before retrying."
	}
	return ""
}
