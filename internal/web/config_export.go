package web

import (
	"net/http"

	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// handleConfigExport serves the candidate configuration with passwords masked.
// It is intentionally read-only and uses the same source as Changes, so an
// exported file cannot diverge from what the panel presents before apply: the
// renderer in native mode, the pending draft on the operator's files in adaptive
// mode.
func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	mode, err := s.configMode()
	if err != nil {
		s.serverError(w, "read the config mode", err)
		return
	}
	if mode == store.ConfigModeAdaptive {
		s.exportAdaptiveCandidate(w, r)
		return
	}
	in, reason, err := s.renderInput(true)
	if err != nil {
		s.serverError(w, "build config export", err)
		return
	}
	if reason != "" {
		http.Error(w, reason, http.StatusConflict)
		return
	}
	config, err := birdconf.Config(in)
	if err != nil {
		s.serverError(w, "render config export", err)
		return
	}
	writeCandidateDownload(w, config)
}

// exportAdaptiveCandidate serves the logical config the pending draft would write.
// Without a draft it is the config already on disk, which is the truthful candidate
// in a mode whose source of truth is the files.
func (s *Server) exportAdaptiveCandidate(w http.ResponseWriter, r *http.Request) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		http.Error(w, "the config files cannot be read: "+err.Error(), http.StatusConflict)
		return
	}
	logical := source.logical
	draft, ok, err := s.pendingConfigDraft()
	if err != nil {
		s.serverError(w, "read the config draft", err)
		return
	}
	if ok {
		candidate, blockers, err := s.adaptiveEdits(source.parsed, draft)
		if err != nil {
			http.Error(w, "the candidate cannot be built: "+err.Error(), http.StatusConflict)
			return
		}
		if len(blockers) != 0 {
			http.Error(w, "the draft cannot be written: "+blockers[0], http.StatusConflict)
			return
		}
		logical = candidate.parsed.Logical
	}
	writeCandidateDownload(w, birdconf.MaskPasswords(logical))
}

func writeCandidateDownload(w http.ResponseWriter, maskedConfig string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="birdy-candidate.conf"`)
	_, _ = w.Write([]byte(maskedConfig))
}
