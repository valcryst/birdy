package web

import (
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// buildAdaptiveChangesView shows the config a pending draft would write into the
// operator's own files: the diff per source file, the logical config bird -p
// checks, and how far the files are from the baseline birdy adopted.
func (s *Server) buildAdaptiveChangesView(r *http.Request) (changesView, error) {
	v := changesView{
		Active:       "changes",
		ReadOnly:     s.readOnly,
		LivePath:     s.birdConfPath,
		Tab:          tabParam(r, "config", "diff"),
		ApplyTimeout: s.applyTimeout,
		ConfigMode:   store.ConfigModeAdaptive,
	}
	// An apply claims its draft before it records the version, so this must run
	// under the lock the apply holds; otherwise that claim looks abandoned.
	s.applyMu.Lock()
	reconcileErr := s.reconcileAdaptiveDraftLocked()
	s.applyMu.Unlock()
	if reconcileErr != nil {
		s.log.Error("reconcile the config draft", "error", reconcileErr)
	}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.LiveErr = err.Error()
		v.RenderErr = err.Error()
		v.Ownership = "unknown"
		s.fillPendingState(&v)
		return v, nil
	}
	v.Ownership = adaptiveAuthorship(source).String()
	v.RunningHash = source.current.LogicalHash
	s.fillPendingState(&v)

	candidate, blockers, err := s.adaptiveViewCandidate(source)
	if err != nil {
		v.RenderErr = err.Error()
		return v, nil
	}
	v.DraftErrs = blockers
	s.fillAdaptiveCandidate(r, &v, source, candidate)
	return v, nil
}

// adaptiveViewCandidate is the candidate the page shows: the draft's, the armed
// apply's, or the files as they stand when nothing is pending. A draft the updater
// refuses, or one written against other files, also falls back to the files on
// disk, with the refusals beside it, so the page never shows a candidate no apply
// would write.
func (s *Server) adaptiveViewCandidate(source adaptiveConfig) (adaptiveCandidate, []string, error) {
	current, err := buildAdaptiveCandidate(source.parsed, s.configDir(), nil)
	if err != nil {
		return adaptiveCandidate{}, nil, err
	}
	draft, ok, err := s.pendingConfigDraft()
	if err != nil {
		return current, nil, err
	}
	if !ok {
		return s.appliedViewCandidate(source, current)
	}
	if refusal := s.staleDraftRefusal(source.current.LogicalHash); refusal != "" {
		return current, []string{refusal}, nil
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, draft)
	if err != nil {
		return adaptiveCandidate{}, nil, err
	}
	if len(blockers) != 0 {
		return current, blockers, nil
	}
	return candidate, nil, nil
}

// staleDraftRefusal names a pending draft that was authored against other files
// than the ones on disk. An apply refuses it, so the preview must too.
func (s *Server) staleDraftRefusal(baseHash string) string {
	drafts, err := s.draftLifecycle()
	if err != nil || drafts == nil {
		return ""
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || !draft.Pending() {
		return ""
	}
	if draft.BaseHash == baseHash {
		return ""
	}
	return "The pending config draft was written against other config files, so it can only be applied to the files it describes."
}

// appliedViewCandidate is the candidate of an armed adaptive apply. Its draft is
// applied, so it is not offered for another write, but the page must still show
// what BIRD is running and what the operator is deciding to keep.
func (s *Server) appliedViewCandidate(source adaptiveConfig, current adaptiveCandidate) (adaptiveCandidate, []string, error) {
	pending, ok, err := s.store.PendingConfigVersion()
	if err != nil || !ok || pending.Mode != store.ConfigModeAdaptive {
		return current, nil, err
	}
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		return adaptiveCandidate{}, nil, err
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, payload.Draft)
	if err != nil {
		return adaptiveCandidate{}, nil, err
	}
	if len(blockers) != 0 {
		return current, blockers, nil
	}
	return candidate, nil, nil
}

// fillAdaptiveCandidate fills the diff, syntax check and counts from a candidate.
// Every text that reaches the view or the browser is masked: the source files hold
// the real session passwords.
func (s *Server) fillAdaptiveCandidate(r *http.Request, v *changesView, source adaptiveConfig, candidate adaptiveCandidate) {
	liveText := birdconf.MaskPasswords(source.logical)
	masked := birdconf.MaskPasswords(candidate.parsed.Logical)
	v.Candidate = masked
	v.CandidateLines = strings.Split(strings.TrimSuffix(masked, "\n"), "\n")
	v.CandidateHash = hashBytes([]byte(candidate.parsed.Logical))
	v.InSync = v.CandidateHash == v.RunningHash
	v.Hunks = birdconf.Diff(liveText, masked, 3)
	v.Added, v.Removed = birdconf.Stat(v.Hunks)
	v.Identical = len(v.Hunks) == 0
	_, liveMaskErr := birdcfg.MaskConfigSecrets(source.logical)
	_, candidateMaskErr := birdcfg.MaskConfigSecrets(candidate.parsed.Logical)
	v.remoteDiffSafe = liveMaskErr == nil && candidateMaskErr == nil
	v.Files = candidate.files
	v.Check = birdconf.Check(r.Context(), s.birdBinary, masked)
	v.WouldRemove = s.sessionsMissingFrom(peerNamesOf(candidate))

	projection := configmap.ProjectConfig(&birdcfg.ParsedConfig{Files: candidate.parsed.Files})
	v.PeerCount, v.SetCount, v.PolicyCount = len(projection.Peers), len(projection.PrefixSets), len(projection.Policies)
}
