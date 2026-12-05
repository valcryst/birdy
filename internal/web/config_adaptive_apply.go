package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configfs"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// adaptivePendingFormat marks the pending payload an adaptive apply writes. A row
// claiming another format is refused rather than decoded loosely.
const adaptivePendingFormat = "source"

// adaptivePendingConfig is what a pending adaptive apply keeps beside its candidate
// text: the draft that reproduces the candidate from the confirmed files, the read
// that draft was built on, and the manifest that puts those files back. The
// candidate alone names no source file, so without them a restart could neither
// confirm nor roll back.
type adaptivePendingConfig struct {
	Format   string             `json:"format"`
	Draft    configmap.Draft    `json:"draft"`
	Manifest *configfs.Manifest `json:"manifest"`

	// ConfirmedBaseline is the file set the apply read before it wrote anything. A
	// confirm puts those files back and compares them against this snapshot, so the
	// original base travels with the apply instead of depending on the settings row,
	// which a later confirm may already have advanced. A version recorded before
	// applies carried one has none and falls back to that row.
	ConfirmedBaseline *store.ConfigBaseline `json:"confirmedBaseline,omitempty"`

	// CandidateFiles is what the candidate wrote into every file it changed. A
	// recovery restores a file only while it still holds that digest, so an edit
	// made outside birdy is left alone instead of overwritten. A version from
	// before applies recorded this carries none, and then nothing is attributed.
	CandidateFiles []adaptiveCandidateFile `json:"candidateFiles,omitempty"`

	// DraftInstance, DraftRevision and DraftTargetHash name the stored draft this
	// apply wrote. A confirm consumes exactly that row and a revert returns exactly
	// that row to pending; a version recorded before applies bound their draft
	// carries none.
	DraftInstance   string `json:"draftInstance,omitempty"`
	DraftRevision   int64  `json:"draftRevision,omitempty"`
	DraftTargetHash string `json:"draftTargetHash,omitempty"`
}

// adaptiveCandidateFile is one file the candidate wrote and the digest it left
// there, so a later recovery can prove the file still holds this apply's bytes.
// The path is relative to the config directory, the same spelling a manifest
// entry uses.
type adaptiveCandidateFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// draftRow is the applied draft row this version wrote, or zero when the version
// predates bound drafts.
func (p adaptivePendingConfig) draftRow() store.AdaptiveDraft {
	if p.DraftRevision <= 0 {
		return store.AdaptiveDraft{}
	}
	return store.AdaptiveDraft{
		Instance:   p.DraftInstance,
		Revision:   p.DraftRevision,
		TargetHash: p.DraftTargetHash,
		State:      store.AdaptiveDraftApplied,
	}
}

func encodeAdaptivePending(payload adaptivePendingConfig) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode the pending adaptive apply: %w", err)
	}
	return string(raw), nil
}

// decodeAdaptivePending reads a pending payload back. It is data from the database
// and it decides which paths a confirm writes, so a missing manifest or a foreign
// format is an error, never an empty default.
func decodeAdaptivePending(raw string) (adaptivePendingConfig, error) {
	var payload adaptivePendingConfig
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return adaptivePendingConfig{}, fmt.Errorf("decode the pending adaptive apply: %w", err)
	}
	if payload.Format != adaptivePendingFormat {
		return adaptivePendingConfig{}, fmt.Errorf("pending adaptive apply has format %q, want %q",
			payload.Format, adaptivePendingFormat)
	}
	if payload.Manifest == nil {
		return adaptivePendingConfig{}, errors.New("pending adaptive apply has no file manifest")
	}
	bound := payload.DraftInstance != "" || payload.DraftRevision != 0 || payload.DraftTargetHash != ""
	complete := strings.TrimSpace(payload.DraftInstance) != "" && payload.DraftRevision > 0 &&
		strings.TrimSpace(payload.DraftTargetHash) != ""
	if bound && !complete {
		return adaptivePendingConfig{}, errors.New("pending adaptive apply names an incomplete draft reference")
	}
	if payload.ConfirmedBaseline != nil {
		if msg := payload.ConfirmedBaseline.Validate(); msg != "" {
			return adaptivePendingConfig{}, fmt.Errorf("pending adaptive apply records an invalid confirmed baseline: %s", msg)
		}
	}
	return payload, nil
}

// newAdaptiveCandidate builds the candidate an adaptive apply would write and runs
// every gate that needs nothing written. A refusal writes its own response and
// returns nil; only an internal failure comes back as an error.
func (s *Server) newAdaptiveCandidate(w http.ResponseWriter, r *http.Request, soft bool) (*applyCandidate, error) {
	strict := s.bird3Writer()
	if strict == nil {
		s.redirectChanges(w, r, "Adaptive mode needs BIRD 3.3.x: the control socket in use is not a verified 3.3.x"+
			" client. Nothing was written.")
		return nil, nil
	}
	if err := s.checkBird3Write(r.Context(), strict); err != nil {
		s.redirectChanges(w, r, "BIRD write blocked; nothing was written: "+err.Error())
		return nil, nil
	}
	candidate, draft, snapshot, ok := s.adaptiveCandidateForApply(w, r)
	if !ok {
		return nil, nil
	}
	if !s.checkCandidateHash(w, r, candidate.parsed.Logical) {
		return nil, nil
	}
	if !s.adaptiveRisksAcknowledged(w, r, candidate) {
		return nil, nil
	}
	if !s.checkApplyCandidate(w, r, candidate.parsed.Logical, strict) {
		return nil, nil
	}
	payload := adaptivePendingConfig{
		Format:            adaptivePendingFormat,
		Draft:             draft.Changes,
		DraftInstance:     draft.Instance,
		DraftRevision:     draft.Revision,
		DraftTargetHash:   hashBytes([]byte(candidate.parsed.Logical)),
		ConfirmedBaseline: &snapshot,
	}
	return &applyCandidate{
		logical: candidate.parsed.Logical,
		soft:    soft,
		mode:    store.ConfigModeAdaptive,
		format:  store.ConfigFileFormatSource,
		prepare: s.prepareAdaptiveCandidate(candidate, draft, snapshot, payload),
	}, nil
}

// adaptiveApplyDraft is the stored draft an apply writes: the changes, the revision
// it binds to, and the row that revision belongs to.
type adaptiveApplyDraft struct {
	Instance string
	configdraft.Draft
}

// errAdaptiveDraftMoved reports a draft a save replaced between the candidate read
// and its claim; the apply stops before writing a candidate the stored draft no
// longer describes.
var errAdaptiveDraftMoved = errors.New("the config draft moved on while the apply was prepared")

// adaptiveCandidateForApply parses the files, applies the pending draft and runs the
// draft-refusal and control-socket gates. It returns the file set it read, which the
// write must still find on disk. It writes its own response and reports false when
// the apply must stop.
func (s *Server) adaptiveCandidateForApply(w http.ResponseWriter, r *http.Request) (adaptiveCandidate, adaptiveApplyDraft, store.ConfigBaseline, bool) {
	if err := s.reconcileAdaptiveDraftLocked(); err != nil {
		s.serverError(w, "reconcile the config draft", err)
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		s.redirectChanges(w, r, "The config files cannot be read; nothing was written: "+err.Error())
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	draft, refusal, err := s.adaptiveDraftForApply(source.current.LogicalHash)
	if err != nil {
		s.serverError(w, "read the config draft", err)
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	if refusal != "" {
		s.redirectChanges(w, r, refusal)
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, draft.Changes)
	if err != nil {
		s.redirectChanges(w, r, "The candidate cannot be built; nothing was written: "+err.Error())
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	if len(blockers) != 0 {
		s.redirectChanges(w, r, "The draft cannot be written: "+blockers[0])
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	if err := s.adaptiveControlSocketCheck(source, candidate); err != nil {
		s.redirectChanges(w, r, "This config would cut birdy off the router, so nothing was written: "+err.Error()+".")
		return adaptiveCandidate{}, adaptiveApplyDraft{}, store.ConfigBaseline{}, false
	}
	return candidate, draft, source.current, true
}

// adaptiveDraftForApply is the stored draft an apply writes, bound to the config
// files on disk. baseHash is their logical hash; a draft authored against another
// config is refused instead of written onto files it never described.
func (s *Server) adaptiveDraftForApply(baseHash string) (adaptiveApplyDraft, string, error) {
	drafts, err := s.draftLifecycle()
	if err != nil {
		return adaptiveApplyDraft{}, "", err
	}
	if drafts == nil {
		return adaptiveApplyDraft{}, "Nothing to apply: no config draft is pending.", nil
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil {
		return adaptiveApplyDraft{}, "", err
	}
	if !ok {
		return adaptiveApplyDraft{}, "Nothing to apply: no config draft is pending.", nil
	}
	if !draft.Pending() {
		return adaptiveApplyDraft{}, "Nothing to apply: this config draft is already applied; confirm or roll back that apply first.", nil
	}
	if draft.BaseHash != baseHash {
		return adaptiveApplyDraft{}, "The pending config draft was written against other config files, so it can only be applied to the files it describes. Nothing was written.", nil
	}
	return adaptiveApplyDraft{Instance: drafts.Instance(), Draft: draft}, "", nil
}

// adaptiveRisksAcknowledged enforces the ackRisks gate for adaptive mode: a draft
// that would remove a live BGP session goes out only after the operator ticked the
// box. The renderer's linter has nothing to say about hand-written files, so the
// sessions are the whole risk signal here.
func (s *Server) adaptiveRisksAcknowledged(w http.ResponseWriter, r *http.Request, candidate adaptiveCandidate) bool {
	if len(s.sessionsMissingFrom(peerNamesOf(candidate))) == 0 || r.FormValue("ackRisks") == "on" {
		return true
	}
	s.redirectChangesPublic(w, r, "Review the live sessions this draft would remove, then explicitly acknowledge them before applying.")
	return false
}

// Recheck disk after bird -p, and claim the revision before writing so a peer
// save cannot replace the draft this apply will record.
func (s *Server) prepareAdaptiveCandidate(candidate adaptiveCandidate, draft adaptiveApplyDraft, snapshot store.ConfigBaseline, payload adaptivePendingConfig) func(*applyCandidate) (string, error) {
	return func(c *applyCandidate) (string, error) {
		if err := s.checkAdaptiveSnapshot(snapshot); err != nil {
			return "Config changed before writing; review Changes and try again: " + err.Error(), err
		}
		drafts, err := s.draftLifecycle()
		if err != nil {
			return "Could not read the config draft store: " + err.Error(), err
		}
		if drafts == nil {
			return "Could not read the config draft store: no source is wired.", errors.New("no config draft source")
		}
		claimed, err := drafts.MarkApplied(draft.Draft, payload.DraftTargetHash)
		if err != nil {
			return "Could not record the config draft as applied: " + err.Error(), err
		}
		if !claimed {
			return "The config draft changed while this apply was prepared; nothing was written. Review the draft" +
				" under Changes and apply again.", errAdaptiveDraftMoved
		}
		plan := adaptiveFileChangesForWrite(candidate.set)
		manifest, err := s.commitAdaptiveFiles(candidate.set)
		if err != nil {
			s.releaseClaimedDraft(draft.Draft, payload.DraftTargetHash)
			return "Could not write the config files: " + err.Error(), err
		}
		payload.Manifest = manifest
		payload.CandidateFiles = adaptiveCandidateFiles(plan)
		c.undo = func() string { return s.restorePendingAdaptive(payload) }
		raw, err := encodeAdaptivePending(payload)
		if err != nil {
			// Nothing may be written with the files in this state, and BIRD is
			// untouched: put the confirmed files back and say why.
			s.releaseClaimedDraft(draft.Draft, payload.DraftTargetHash)
			return "Could not record the candidate: " + err.Error() + c.undo(), err
		}
		c.filesJSON = raw
		return "", nil
	}
}

// checkAdaptiveSnapshot refuses to write a candidate whose files changed since the
// apply read them. The apply reads the files, checks them and writes them later, so
// the read the candidate was built on must still describe them; the stored baseline
// says nothing about that window and may be older than the read.
func (s *Server) checkAdaptiveSnapshot(snapshot store.ConfigBaseline) error {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return err
	}
	if !matchesConfigBaseline(snapshot, source.current) {
		return errors.New("the config files no longer match the read this candidate was built from")
	}
	return nil
}

// releaseClaimedDraft returns a draft to pending after a prepare that never reached
// BIRD. Its claim would otherwise wait for a confirm or rollback that no version
// can resolve.
func (s *Server) releaseClaimedDraft(draft configdraft.Draft, targetHash string) {
	drafts, err := s.draftLifecycle()
	if err != nil || drafts == nil {
		s.log.Error("release the claimed config draft", "revision", draft.Revision, "error", err)
		return
	}
	applied := configdraft.Draft{Revision: draft.Revision, TargetHash: targetHash, State: store.AdaptiveDraftApplied}
	returned, err := drafts.ReturnToPending(applied)
	if err != nil || !returned {
		s.log.Error("release the claimed config draft", "revision", draft.Revision, "error", err)
	}
}

// commitAdaptiveFiles writes a candidate's file set and returns the manifest of what
// was there before. A file the plan does not name is not touched; a file that changed
// since the candidate was built is refused instead of overwritten, because the gates
// that read the files ran before this write.
func (s *Server) commitAdaptiveFiles(set *birdcfg.FileSet) (*configfs.Manifest, error) {
	tree, err := configfs.OpenTree(s.configDir())
	if err != nil {
		return nil, err
	}
	manifest, err := tree.CommitIfUnchanged(adaptiveFileChangesForWrite(set), unchangedSinceCandidate(set))
	closeErr := tree.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		s.log.Warn("close the config tree after writing", "error", closeErr)
	}
	return manifest, nil
}

// unchangedSinceCandidate compares a file with the parsed text its change was built
// from, so a write refuses a file someone else has written since that read.
func unchangedSinceCandidate(set *birdcfg.FileSet) func(configfs.ManifestEntry) bool {
	parsed := make(map[string]string, len(set.Files))
	for _, file := range set.Files {
		parsed[file.Path] = file.Source
	}
	return func(current configfs.ManifestEntry) bool {
		source, known := parsed[current.Path]
		return known && current.Existed && string(current.Content) == source
	}
}

// adaptiveFileChangesForWrite is the write plan of a candidate: only the files whose
// bytes change, in the order the config reads them.
func adaptiveFileChangesForWrite(set *birdcfg.FileSet) []configfs.FileChange {
	var changes []configfs.FileChange
	for _, file := range set.Files {
		if !file.Changed() {
			continue
		}
		changes = append(changes, configfs.FileChange{Path: file.Path, Content: []byte(file.Content)})
	}
	return changes
}

// adaptiveCandidateFiles is the digest the candidate leaves in every file of a write
// plan, in plan order, so a recovery can attribute a file on disk to this apply.
func adaptiveCandidateFiles(plan []configfs.FileChange) []adaptiveCandidateFile {
	files := make([]adaptiveCandidateFile, 0, len(plan))
	for _, change := range plan {
		files = append(files, adaptiveCandidateFile{Path: change.Path, SHA256: hashBytes(change.Content)})
	}
	return files
}

// restoreAdaptiveFiles puts the confirmed files of an adaptive apply back on disk and
// reports the paths it had to leave alone. A file is restored only while it still
// holds the bytes this apply wrote there; one path birdy cannot read is named instead
// of stopping the files it can still verify.
func (s *Server) restoreAdaptiveFiles(payload adaptivePendingConfig) ([]string, error) {
	tree, err := configfs.OpenTree(s.configDir())
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := tree.Close(); err != nil {
			s.log.Warn("close the config tree after restoring", "error", err)
		}
	}()
	return tree.RestoreIfUnchanged(payload.Manifest, writtenByCandidate(payload.CandidateFiles))
}

// writtenByCandidate reports whether the content found at a path is the one the
// candidate of this apply wrote there, which is the proof a restore needs before it
// overwrites a file.
func writtenByCandidate(files []adaptiveCandidateFile) func(configfs.ManifestEntry) bool {
	written := make(map[string]string, len(files))
	for _, file := range files {
		written[file.Path] = file.SHA256
	}
	return func(current configfs.ManifestEntry) bool {
		sha, known := written[current.Path]
		return known && sha == hashBytes(current.Content)
	}
}

// pendingAdaptiveForeignError refuses an operation whose files hold bytes birdy
// cannot attribute to the pending apply: writing the candidate would build on a
// config birdy never read.
func pendingAdaptiveForeignError(foreign []string) error {
	if len(foreign) == 0 {
		return nil
	}
	return fmt.Errorf("the config files changed outside birdy (%s); birdy left them untouched",
		strings.Join(foreign, ", "))
}

// recoverAdaptivePendingFiles returns the confirmed files to disk before a confirm
// rebuilds the candidate from them, which is what the restore right after arming
// should have left there. Neither a file the apply did not write nor a file that no
// longer holds its bytes is touched; a file birdy cannot attribute stops the confirm.
func (s *Server) recoverAdaptivePendingFiles(payload adaptivePendingConfig) error {
	skipped, err := s.restoreAdaptiveFiles(payload)
	if err != nil {
		return err
	}
	return pendingAdaptiveForeignError(skipped)
}

// restorePendingAdaptive puts the confirmed files of an adaptive apply back on disk
// wherever its flow needs them: the restore right after arming, a rollback or a
// timeout, and a confirm BIRD had nothing to do for. It returns the warning suffix
// for the operator. A file that holds neither the confirmed nor the candidate bytes
// is left as it is: birdy cannot prove it wrote it.
func (s *Server) restorePendingAdaptive(payload adaptivePendingConfig) string {
	skipped, err := s.restoreAdaptiveFiles(payload)
	var warnings string
	if err != nil {
		s.log.Error("restore the confirmed config files", "error", err)
		warnings += " WARNING: birdy could not put every confirmed config file back on disk (" + err.Error() +
			"), so a BIRD restart would load the unconfirmed files."
	}
	if len(skipped) != 0 {
		s.log.Error("pending adaptive apply left files birdy cannot attribute", "files", strings.Join(skipped, ", "))
		warnings += " WARNING: birdy left " + strings.Join(skipped, ", ") + " untouched because they no longer" +
			" hold what this apply wrote; check them before restarting BIRD."
	}
	return warnings
}

// restorePendingConfig puts the config the operator confirmed back on disk for a
// pending apply, with the writer that mode writes, and returns the draft its apply
// wrote to pending. The returned suffix warns the operator when either step failed.
// An adaptive apply restores only the files it can prove it left behind, and leaves
// every other file as it is.
func (s *Server) restorePendingConfig(pending store.ConfigVersion) string {
	if pending.Mode != store.ConfigModeAdaptive {
		return s.rollbackConfig(pending.BackupPath)
	}
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		s.log.Error("pending adaptive apply cannot be restored", "version", pending.ID, "error", err)
		return " WARNING: birdy cannot restore the confirmed files for this pending apply (" + err.Error() +
			"); check " + s.birdConfPath + " before restarting BIRD."
	}
	return s.revertPendingAdaptive(payload)
}

// revertPendingAdaptive returns a pending adaptive apply to the config the operator
// confirmed: the files go back, and so does the draft its apply consumed, which the
// restored files describe again exactly.
func (s *Server) revertPendingAdaptive(payload adaptivePendingConfig) string {
	return s.restorePendingAdaptive(payload) + s.returnAppliedDraft(payload)
}

// returnAppliedDraft puts the changes an apply wrote back in front of the operator
// after its config was reverted: the files carry the confirmed state again, so the
// draft is again exactly what an apply would write.
func (s *Server) returnAppliedDraft(payload adaptivePendingConfig) string {
	if payload.DraftRevision <= 0 {
		return ""
	}
	drafts, err := s.draftLifecycle()
	if err != nil || drafts == nil {
		s.log.Error("return the applied config draft to pending", "revision", payload.DraftRevision, "error", err)
		return " The pending config draft stays locked until the next changes page."
	}
	applied := configdraft.Draft{Revision: payload.DraftRevision, TargetHash: payload.DraftTargetHash, State: store.AdaptiveDraftApplied}
	returned, err := drafts.ReturnToPending(applied)
	if err != nil || !returned {
		s.log.Error("return the applied config draft to pending", "revision", payload.DraftRevision, "error", err)
		return " The pending config draft stays locked until the next changes page."
	}
	return ""
}

// confirmedAdaptiveDraft is the draft a confirmed adaptive version consumes. The
// confirm path passes it to store.ConfirmConfigApply, so the baseline and the draft
// resolve in one transaction. Native versions consume none, and a version recorded
// before applies bound their draft carries no reference.
func (s *Server) confirmedAdaptiveDraft(pending store.ConfigVersion) (store.AdaptiveDraft, error) {
	if pending.Mode != store.ConfigModeAdaptive {
		return store.AdaptiveDraft{}, nil
	}
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		return store.AdaptiveDraft{}, fmt.Errorf("read the confirmed config draft: %w", err)
	}
	return payload.draftRow(), nil
}

// pendingAdaptiveWrite rebuilds the candidate of a pending adaptive apply from the
// confirmed files on disk and the draft the apply stored. Only a candidate that is
// still the one the operator saw may be written again.
func (s *Server) pendingAdaptiveWrite(pending store.ConfigVersion) (pendingWrite, error) {
	payload, err := decodeAdaptivePending(pending.ConfigFiles)
	if err != nil {
		return pendingWrite{}, err
	}
	source, candidate, err := s.verifiedAdaptiveCandidate(payload, pending.SHA256)
	if err != nil {
		return pendingWrite{}, err
	}
	baseline, err := s.adaptiveBaselineOfCandidate(source, candidate)
	if err != nil {
		return pendingWrite{}, err
	}
	// The plan of this confirm is also what proves a file holds the candidate
	// afterwards. A version recorded before applies stored candidate digests has none,
	// and its own payload would leave the candidate on disk at a revert.
	plan := adaptiveFileChangesForWrite(candidate.set)
	payload.CandidateFiles = adaptiveCandidateFiles(plan)
	write := func() error {
		manifest, err := s.commitAdaptiveFiles(candidate.set)
		if manifest != nil {
			// Closer to the files than the manifest the apply recorded: this is what
			// stood there when the confirm wrote.
			payload.Manifest = manifest
		}
		return err
	}
	return pendingWrite{
		write:     write,
		restore:   func() string { return s.restorePendingAdaptive(payload) },
		revert:    func() string { return s.revertPendingAdaptive(payload) },
		writeFail: "Could not write the config files: ",
		baseline:  baseline,
	}, nil
}

// verifiedAdaptiveCandidate puts the confirmed files of a pending apply back on disk
// and rebuilds the candidate from them, then proves the rebuild reproduces the config
// the apply recorded.
func (s *Server) verifiedAdaptiveCandidate(payload adaptivePendingConfig, wantHash string) (adaptiveConfig, adaptiveCandidate, error) {
	// The restore right after arming can have failed, leaving the candidate on disk.
	// Confirm rebuilds the candidate from the confirmed files, so those go back first;
	// a file birdy cannot attribute to this apply stops the confirm instead.
	if err := s.recoverAdaptivePendingFiles(payload); err != nil {
		return adaptiveConfig{}, adaptiveCandidate{}, err
	}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return adaptiveConfig{}, adaptiveCandidate{}, err
	}
	if err := adaptiveConfirmedBase(payload, source); err != nil {
		return adaptiveConfig{}, adaptiveCandidate{}, err
	}
	candidate, blockers, err := s.adaptiveEdits(source.parsed, payload.Draft)
	if err != nil {
		return adaptiveConfig{}, adaptiveCandidate{}, err
	}
	if len(blockers) != 0 {
		return adaptiveConfig{}, adaptiveCandidate{}, fmt.Errorf("the stored draft is refused now: %s", blockers[0])
	}
	if got := hashBytes([]byte(candidate.parsed.Logical)); got != wantHash {
		return adaptiveConfig{}, adaptiveCandidate{},
			fmt.Errorf("the stored draft reproduces %s, but the apply recorded %s", got, wantHash)
	}
	return source, candidate, nil
}

// adaptiveConfirmedBase refuses a confirm whose restored files are not the set the
// apply read. The payload carries that set; a version recorded before applies stored
// one falls back to the settings row its apply compared against then.
func adaptiveConfirmedBase(payload adaptivePendingConfig, source adaptiveConfig) error {
	if payload.ConfirmedBaseline != nil {
		if !matchesConfigBaseline(*payload.ConfirmedBaseline, source.current) {
			return errors.New("the config files on disk are no longer the set this apply read")
		}
		return nil
	}
	if adaptiveAuthorship(source) != authOwned {
		return errors.New("the config files on disk are no longer the confirmed state")
	}
	return nil
}

// adaptiveBaselineOfCandidate is the baseline a confirm records once the candidate
// files are on disk: their digests in include order and the logical config they add
// up to.
func (s *Server) adaptiveBaselineOfCandidate(source adaptiveConfig, candidate adaptiveCandidate) (store.ConfigBaseline, error) {
	baseline := adaptiveBaselineFromFiles(candidate.set.Files, candidate.parsed.Logical, source.root, source.entry, true)
	if msg := baseline.Validate(); msg != "" {
		return store.ConfigBaseline{}, errors.New(msg)
	}
	return baseline, nil
}

// peerNamesOf lists the BGP protocol names a candidate declares, so a draft that
// removes a live session can be flagged before it is written.
func peerNamesOf(candidate adaptiveCandidate) map[string]bool {
	projection := configmap.ProjectConfig(&birdcfg.ParsedConfig{Files: candidate.parsed.Files})
	names := make(map[string]bool, len(projection.Peers))
	for _, peer := range projection.Peers {
		names[peer.Name] = true
	}
	return names
}

// adaptiveControlSocketCheck applies the write block to the cli declarations of the
// files on disk and of the candidate. Both sides are read from their logical text,
// so the check sees the same statements BIRD would load.
func (s *Server) adaptiveControlSocketCheck(source adaptiveConfig, candidate adaptiveCandidate) error {
	current, err := controlSocketDeclsInText(s.birdConfPath, source.logical)
	if err != nil {
		return err
	}
	declared, err := controlSocketDeclsInText(s.birdConfPath, candidate.parsed.Logical)
	if err != nil {
		return err
	}
	return checkControlSocketWrite(source.socketPath, current, declared)
}
