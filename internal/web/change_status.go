package web

import (
	"net/http"

	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// apiChangeStatus gives the global navigation a cheap, explicit signal that
// the model differs from the last confirmed configuration. It is requested
// once per page load rather than folding config rendering into the fast BIRD
// status poll.
func (s *Server) apiChangeStatus(w http.ResponseWriter, _ *http.Request) {
	pending, _, err := s.store.PendingConfigVersion()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not read apply state")
		return
	}
	changed, blocked := s.configChanged()
	writeJSON(w, map[string]any{"changed": changed, "pending": pending.ID != 0, "blocked": blocked})
}

// configChanged reports whether what birdy would write differs from the config in
// force, and whether that comparison could not be made at all.
func (s *Server) configChanged() (changed, blocked bool) {
	mode, err := s.configMode()
	if err != nil {
		s.log.Error("read the config mode for the change signal", "error", err)
		return true, true
	}
	if mode == store.ConfigModeAdaptive {
		return s.adaptiveConfigChanged()
	}
	return s.nativeConfigChanged()
}

// nativeConfigChanged compares the rendered candidate with the hash of what birdy
// last applied.
func (s *Server) nativeConfigChanged() (changed, blocked bool) {
	settings, _, err := s.store.GetSettings()
	if err != nil {
		s.log.Error("read settings for the change signal", "error", err)
		return true, true
	}
	in, reason, err := s.renderInput(false)
	if err != nil {
		s.log.Error("build the render input for the change signal", "error", err)
		return true, true
	}
	if reason != "" {
		return true, true
	}
	candidate, err := birdconf.Config(in)
	if err != nil {
		s.log.Error("render the change signal candidate", "error", err)
		return true, true
	}
	return settings.AppliedConfigHash == "" || hashBytes([]byte(candidate)) != settings.AppliedConfigHash, false
}

// adaptiveConfigChanged compares the pending draft's logical config with the files
// on disk. Without a draft, or with one the updater refuses, the files are the
// candidate: no change, and a refusal is surfaced on Changes rather than in a
// navigation dot.
func (s *Server) adaptiveConfigChanged() (changed, blocked bool) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.log.Error("read the config files for the change signal", "error", err)
		return true, true
	}
	draft, ok, err := s.pendingConfigDraft()
	if err != nil {
		s.log.Error("read the config draft for the change signal", "error", err)
		return true, true
	}
	if !ok {
		return false, false
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, draft)
	if err != nil || len(blockers) != 0 {
		return true, false
	}
	return hashBytes([]byte(candidate.parsed.Logical)) != source.current.LogicalHash, false
}
