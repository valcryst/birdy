package web

import (
	"net/http"

	"github.com/floreabogdan/birdy/internal/buildinfo"
	birdconf "github.com/floreabogdan/birdy/internal/render"
)

type remoteCapabilities struct {
	Version      string              `json:"version"`
	BirdMode     string              `json:"birdMode"`
	ReadOnly     bool                `json:"readOnly"`
	ConfigMode   string              `json:"configMode"`
	PendingApply *remotePendingApply `json:"pendingApply"`
}

const remotePendingMessage = "Apply pending. Confirm it before the safety timeout to keep it."

type remotePendingApply struct {
	ID      int64  `json:"id"`
	Secs    int    `json:"secs"`
	Message string `json:"message"`
}

// CandidateHash binds the redacted diff to the actual, unmasked candidate.
type remotePreview struct {
	ConfigMode    string               `json:"configMode"`
	Ownership     string               `json:"ownership"`
	InSync        bool                 `json:"inSync"`
	RenderErr     string               `json:"renderErr"`
	DraftErrs     []string             `json:"draftErrs"`
	CandidateHash string               `json:"candidateHash"`
	RunningHash   string               `json:"runningHash"`
	Added         int                  `json:"added"`
	Removed       int                  `json:"removed"`
	Identical     bool                 `json:"identical"`
	Hunks         []birdconf.Hunk      `json:"hunks"`
	Check         birdconf.CheckResult `json:"check"`
	Warnings      []birdconf.Warning   `json:"warnings"`
	WouldRemove   []protoRow           `json:"wouldRemove"`
}

func (p remotePreview) Dangers() int {
	count := 0
	for _, warning := range p.Warnings {
		if warning.Severity == birdconf.SeverityDanger {
			count++
		}
	}
	return count
}

// birdMode names the control-socket dialect this instance drives, in the terms
// the --bird-mode flag uses. The central shows it so a BIRD 2 target is not
// mistaken for one that can run adaptive mode.
func (s *Server) birdMode() string {
	if s.bird3Writer() != nil {
		return "bird3"
	}
	return "bird2"
}

// apiCapabilities answers GET /api/capabilities. It reads the stored apply state
// without reconciling it: this is a read, and a confirm or rollback reconciles
// the deadline under the apply lock before acting on it.
func (s *Server) apiCapabilities(w http.ResponseWriter, _ *http.Request) {
	mode, err := s.configMode()
	if err != nil {
		s.serverError(w, "read the config mode", err)
		return
	}
	pending, ok, err := s.store.PendingConfigVersion()
	if err != nil {
		s.serverError(w, "read the pending apply", err)
		return
	}
	caps := remoteCapabilities{
		Version:    buildinfo.Version,
		BirdMode:   s.birdMode(),
		ReadOnly:   s.readOnly,
		ConfigMode: mode,
	}
	if ok {
		caps.PendingApply = &remotePendingApply{ID: pending.ID, Secs: pendingSeconds(pending), Message: remotePendingMessage}
	}
	writeJSON(w, caps)
}

// apiChangesPreview answers GET /api/changes/preview with the target's own
// change state, redacted for the wire.
func (s *Server) apiChangesPreview(w http.ResponseWriter, r *http.Request) {
	v, err := s.buildChangesView(r)
	if err != nil {
		s.serverError(w, "build the change preview", err)
		return
	}
	writeJSON(w, redactedPreview(v))
}

// Diagnostics can quote values without their config keywords, so only the
// verdict and fixed descriptions cross the federation boundary.
func (v *changesView) withholdLocalDiagnostics() {
	v.RenderErr = remoteDiagnostic(v.RenderErr, "Could not build the config. See Changes on the target.")
	if len(v.DraftErrs) > 0 {
		v.DraftErrs = []string{"The target refused the draft. See Changes on the target."}
	}
	if v.Check.OK {
		if v.Check.Output != "Configuration OK" {
			v.Check.Output = remoteDiagnostic(v.Check.Output, "BIRD accepted the config with output. See Changes on the target.")
		}
	} else {
		v.Check.Output = remoteDiagnostic(v.Check.Output, "BIRD rejected the config. See Changes on the target.")
	}
	v.Check.Skipped = remoteDiagnostic(v.Check.Skipped, "BIRD syntax check did not run. See Changes on the target.")
	v.LiveErr = remoteDiagnostic(v.LiveErr, "Could not read the running config. See Changes on the target.")
	v.PendingMessage = remoteDiagnostic(v.PendingMessage, remotePendingMessage)
}

func remoteDiagnostic(detail, message string) string {
	if detail == "" {
		return ""
	}
	return message
}

func redactedPreview(v changesView) remotePreview {
	v.withholdLocalDiagnostics()
	if !v.remoteDiffSafe {
		if v.CandidateHash != "" || len(v.Hunks) != 0 {
			v.RenderErr = "Could not safely show the diff. See Changes on the target."
		}
		v.CandidateHash = ""
		v.Hunks = nil
	}
	return remotePreview{
		ConfigMode:    v.ConfigMode,
		Ownership:     v.Ownership,
		InSync:        v.InSync,
		RenderErr:     v.RenderErr,
		DraftErrs:     v.DraftErrs,
		CandidateHash: v.CandidateHash,
		RunningHash:   v.RunningHash,
		Added:         v.Added,
		Removed:       v.Removed,
		Identical:     v.Identical,
		Hunks:         v.Hunks,
		Check:         v.Check,
		Warnings:      v.Warnings,
		WouldRemove:   v.WouldRemove,
	}
}
