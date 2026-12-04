package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/store"
)

// authorship is birdy's relationship to the bird.conf on disk. Apply is allowed
// only when birdy owns the file (or there is none); a config birdy did not write
// must be adopted first, so a hand-managed router is never silently clobbered.
type authorship int

const (
	authOwned   authorship = iota // on-disk hash matches what birdy last wrote
	authAbsent                    // no bird.conf, and birdy never wrote one
	authForeign                   // a file exists that birdy has never written
	authEdited                    // birdy wrote it, but it has changed since
)

func (a authorship) canApply() bool { return a == authOwned || a == authAbsent }

func (a authorship) String() string {
	switch a {
	case authOwned:
		return "owned"
	case authAbsent:
		return "absent"
	case authForeign:
		return "foreign"
	case authEdited:
		return "edited"
	default:
		return "unknown"
	}
}

var includeRe = regexp.MustCompile(`(?m)^\s*include\s+"([^"]+)"\s*;`)

// birdyIncludes returns, in order, the absolute include paths in a bird.conf
// that point into birdy's own include directory. An operator's own includes,
// pointing elsewhere, are ignored — so a hand-managed file still reads as one.
func (s *Server) birdyIncludes(conf string) []string {
	want := filepath.Clean(s.birdyIncludeDir())
	var out []string
	for _, m := range includeRe.FindAllStringSubmatch(conf, -1) {
		p := filepath.Clean(filepath.FromSlash(m[1]))
		if filepath.Dir(p) == want {
			out = append(out, p)
		}
	}
	return out
}

// includeLineRe matches a line that is nothing but an include statement — the
// only kind birdy writes into bird.conf.
var includeLineRe = regexp.MustCompile(`^include\s+"([^"]+)"\s*;$`)

// readLogicalConfig returns the effective config text on disk: for a split
// layout, bird.conf with each birdy.d include spliced in where it is included;
// for a single file, bird.conf itself. The bool is false when there is no
// bird.conf at all. This is the text birdy hashes and diffs, so how the config is
// split on disk is invisible to ownership detection and diffing — and an existing
// single-file install stays "owned" across the upgrade to the split layout.
//
// Comments and blank lines in a split bird.conf drop out: they are all birdy
// writes there besides the includes, and its banner names the birdy version,
// which an upgrade changes. Every other line is kept where it stands, because
// BIRD parses it: a protocol an operator added to bird.conf is part of the
// running config, so it must read as an edit (and show in the diff as what the
// next apply would remove), not stay invisible behind an unchanged include list.
func (s *Server) readLogicalConfig() (string, bool, error) {
	data, err := os.ReadFile(s.birdConfPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(s.birdyIncludes(string(data))) == 0 {
		return string(data), true, nil // single file: legacy birdy, or foreign
	}
	want := filepath.Clean(s.birdyIncludeDir())
	var b strings.Builder
	for _, line := range strings.SplitAfter(string(data), "\n") {
		part, err := logicalConfigLine(line, want)
		if err != nil {
			return "", true, err
		}
		b.WriteString(part)
	}
	return b.String(), true, nil
}

// logicalConfigLine returns what a logical-config reconstruction keeps from one
// bird.conf line: one of birdy's own includes is replaced by the file it includes,
// its comments and blank lines are dropped, and every other line stands where it
// is. An include that vanished out of band adds nothing, so the reconstruction is
// incomplete and reads as edited.
func logicalConfigLine(line, includeDir string) (string, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", nil
	}
	m := includeLineRe.FindStringSubmatch(trimmed)
	if m == nil || filepath.Dir(filepath.Clean(filepath.FromSlash(m[1]))) != includeDir {
		return line, nil
	}
	part, err := os.ReadFile(filepath.Clean(filepath.FromSlash(m[1])))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(part), nil
}

// birdConfState reads the on-disk config and classifies birdy's ownership of it.
func (s *Server) birdConfState(storedHash string) (authorship, string, error) {
	text, exists, err := s.readLogicalConfig()
	if err != nil {
		return 0, "", err
	}
	if !exists {
		if storedHash == "" {
			return authAbsent, "", nil
		}
		return authEdited, "", nil // birdy wrote a config, something deleted it
	}
	onDisk := hashBytes([]byte(text))
	switch {
	case storedHash == "":
		return authForeign, onDisk, nil
	case onDisk == storedHash:
		return authOwned, onDisk, nil
	default:
		return authEdited, onDisk, nil
	}
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// handleAdopt takes ownership of a config birdy did not write. It snapshots the
// current config and records its logical hash as the baseline birdy now manages,
// so the next apply diffs against it and replaces it cleanly. Nothing about the
// running daemon changes.
func (s *Server) handleAdopt(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if !s.writeGuard(w) {
		return
	}
	release, ok := s.lockConfigOperation(w, r)
	if !ok {
		return
	}
	defer release()
	mode, err := s.configMode()
	if err != nil {
		s.serverError(w, "read the config mode", err)
		return
	}
	if mode == store.ConfigModeAdaptive {
		s.adoptAdaptiveBaseline(w, r)
		return
	}
	backup, err := s.snapshotConfig(time.Now())
	if err != nil {
		s.serverError(w, "back up config", err)
		return
	}
	text, exists, err := s.readLogicalConfig()
	if err != nil {
		s.serverError(w, "read config", err)
		return
	}
	hash := ""
	if exists {
		hash = hashBytes([]byte(text))
	}
	if err := s.store.SetAppliedConfigHash(hash); err != nil {
		s.serverError(w, "set applied hash", err)
		return
	}
	s.auditAs(r, store.EventConfigApply, "Adopted the existing config")
	msg := "Adopted. birdy now manages this config; the previous config is backed up."
	if backup != "" {
		msg = "Adopted. The existing config is backed up to " + filepath.Base(backup) + "."
	}
	s.redirectChanges(w, r, msg)
}

// adoptAdaptiveBaseline records the files birdy just read as the state adaptive
// mode compares against, which is how an edit made outside birdy is accepted. It
// writes no config file and reloads nothing; the mode stays adaptive.
func (s *Server) adoptAdaptiveBaseline(w http.ResponseWriter, r *http.Request) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.redirectChanges(w, r, "The config files cannot be read; nothing was adopted: "+err.Error())
		return
	}
	if err := s.store.AdoptConfigBaseline(source.current); err != nil {
		if errors.Is(err, store.ErrConfigApplyPending) {
			s.redirectChanges(w, r, "There is a pending apply; confirm or roll it back before adopting the files.")
			return
		}
		s.serverError(w, "adopt the config baseline", err)
		return
	}
	if err := s.store.SetAppliedConfigHash(source.current.LogicalHash); err != nil {
		s.serverError(w, "set applied hash", err)
		return
	}
	s.auditAs(r, store.EventConfigApply, "Adopted the existing config files")
	s.redirectChanges(w, r, "Adopted. birdy compares your config files against this state from now on; nothing was"+
		" written and BIRD was not reloaded.")
}
