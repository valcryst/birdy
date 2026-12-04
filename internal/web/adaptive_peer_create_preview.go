package web

import (
	"net/http"
	"strings"

	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// handleAdaptivePeerCreatePreview answers the live pane of the new-peer form: the block
// and the file a stage would write. It runs the validation and the writer the save runs
// and stores nothing, so the pane never shows a block an apply would not write.
func (s *Server) handleAdaptivePeerCreatePreview(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, previewResp{Err: "bad form"})
		return
	}
	mode, err := s.configMode()
	if err != nil {
		s.log.Error("read the config mode for the peer preview", "error", err)
		writeJSON(w, previewResp{Err: "The config mode cannot be read, so the block cannot be previewed."})
		return
	}
	if mode != store.ConfigModeAdaptive {
		writeJSON(w, previewResp{Err: "This form stages a block only in adaptive mode."})
		return
	}
	preview, err := s.adaptivePeerCreatePreview(r)
	if err != nil {
		s.log.Error("preview the new peer block", "error", err)
		writeJSON(w, previewResp{Err: "The block cannot be previewed: the config cannot be read."})
		return
	}
	writeJSON(w, preview)
}

// adaptivePeerCreatePreview is the candidate a save of the create form would stage. The
// field checks, the merge into the pending draft and the updater are the save's own, so
// the pane and the stage never disagree about a value.
func (s *Server) adaptivePeerCreatePreview(r *http.Request) (previewResp, error) {
	v := s.adaptivePeerNewForm()
	switch {
	case v.Err != "":
		return previewResp{Err: v.Err}, nil
	case !v.CanSave:
		return previewResp{Err: v.Why}, nil
	}
	shown, valid := adaptiveShownView(r)
	if !valid {
		return previewResp{Err: "Reload the page: the form does not name the draft view it was loaded with."}, nil
	}
	change, valid := adaptiveNewPeerChangeFromForm(&v, r)
	if !valid {
		return previewResp{Err: adaptiveNewPeerFirstFieldError(v)}, nil
	}
	staged, outcome, err := s.stagedPeerChange(change, &shown)
	if err != nil {
		return previewResp{}, err
	}
	switch {
	case outcome.Err != "":
		return previewResp{Err: outcome.Err}, nil
	case outcome.Why != "":
		return previewResp{Err: outcome.Why}, nil
	case len(outcome.Blockers) != 0:
		return previewResp{Err: "The updater refuses this block: " + strings.Join(outcome.Blockers, "; ") + "."}, nil
	}
	file, block, ok := adaptiveCreatedBlock(staged.candidate)
	if !ok {
		return previewResp{Err: "The updater would add no block for these values."}, nil
	}
	return previewResp{Preview: block, File: file}, nil
}

// adaptiveCreatedBlock is the file the created block goes to and the block itself. The
// form adds one block and rewrites nothing, so the added lines of the candidate's diff
// are exactly that block. The diff is masked, so a password the block carries never
// reaches the browser.
func adaptiveCreatedBlock(candidate adaptiveCandidate) (string, string, bool) {
	for _, file := range candidate.files {
		block := diffAddedLines(file.Hunks)
		if len(block) == 0 {
			continue
		}
		return file.File, strings.Join(block, "\n"), true
	}
	return "", "", false
}

func diffAddedLines(hunks []birdconf.Hunk) []string {
	var lines []string
	for _, hunk := range hunks {
		for _, line := range hunk.Lines {
			if line.Op == '+' {
				lines = append(lines, line.Text)
			}
		}
	}
	return lines
}
