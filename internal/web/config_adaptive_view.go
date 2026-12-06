package web

import (
	"net/http"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
	"github.com/valcryst/birdy-ng/internal/configmap"
	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/store"
)

// buildAdaptiveChangesView shows the config a pending draft would write into the
// operator's own files: the diff per source file, the logical config bird -p
// checks, and the apply state the page offers.
func (s *Server) buildAdaptiveChangesView(r *http.Request) (changesView, error) {
	v := changesView{
		Active:       "changes/candidate",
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
	source, readErr := s.readAdaptiveConfig()
	filesHash := ""
	if readErr != nil {
		v.LiveErr = readErr.Error()
		v.RenderErr = readErr.Error()
		v.Ownership = "unknown"
		s.fillPendingState(&v)
	} else {
		filesHash = source.current.LogicalHash
		// Adaptive has no adoption step: the files on disk are the reference every
		// draft and apply is built from, so ownership never gates this page.
		v.Ownership = authOwned.String()
		v.RunningHash = filesHash
		s.fillPendingState(&v)
	}
	if err := s.fillPendingDraftControl(&v, filesHash); err != nil {
		s.log.Warn("read the pending config draft for the discard control", "error", err)
	}
	if readErr != nil {
		return v, nil
	}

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
	v.CandidateLines = candidateLines(masked)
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
	findings := unmodeledStructures(source.parsed, s.configDir())
	linkStructuresToCandidate(findings, source.parsed, s.configDir(), masked)
	v.Structures = groupStructures(findings)
}

type unmodeledStructure struct {
	Type string
	Name string
	// Category and Subtype split the construct the way the inventory row reads
	// it: a `protocol kernel` is kind protocol, subtype kernel, while a function
	// has no subtype of its own in the grammar.
	Category string
	Subtype  string
	// File is relative to the config directory.
	File string
	Line int
	// Code is the construct as the file on disk carries it, secrets masked.
	Code string
	// Rubric is the page the projection's anchor places the construct on; its own
	// kind decides when the anchor names no page.
	Rubric string
	// CandidateLine is the line in the rendered masked candidate where the
	// construct starts; 0 when its statement is not unique there.
	CandidateLine int
}

// unmodeledStructures lists what configmap.ProjectConfig cannot carry, anchored
// in the files just read: a pending draft may add lines.
func unmodeledStructures(parsed *birdcfg.ParsedConfig, configDir string) []unmodeledStructure {
	if parsed == nil {
		return nil
	}
	anchors := unmodeledAnchors(configmap.ProjectConfig(parsed))
	var out []unmodeledStructure
	for _, file := range parsed.Files {
		path, err := birdcfg.ConfigRelativePath(configDir, file.Source.Path)
		if err != nil {
			// The adaptive view built a candidate from this tree already, so every
			// path resolved then; a wrong location is worse than no card.
			return nil
		}
		matched := anchoredNodes(file.Nodes, anchors)
		out = append(out, fileStructures(file.Source.Text, path, file.Nodes, matched)...)
	}
	return out
}

// unmodeledAnchors lists the spans the projection cannot carry: the constructs
// it reports unsupported, the body of a named filter, and a static route's
// table. The last two are values stamped OriginUnsupported, so Unsupported alone
// would drop them. The static table carries its rubric, because the statement on
// its own reads as a top-level table.
func unmodeledAnchors(projection *configmap.Projection) []structureAnchor {
	anchors := make([]structureAnchor, 0, len(projection.Unsupported)+len(projection.Policies)+len(projection.StaticRoutes))
	for _, entry := range projection.Unsupported {
		anchors = append(anchors, structureAnchor{Span: entry.Span})
	}
	for _, policy := range projection.Policies {
		anchors = append(anchors, structureAnchor{Span: policy.Body.Span})
	}
	for _, route := range projection.StaticRoutes {
		if route.Table.Origin == configmap.OriginUnsupported {
			anchors = append(anchors, structureAnchor{Span: route.Table.Span, Rubric: rubricStatic})
		}
	}
	return anchors
}

type structureAnchor struct {
	Span   birdcfg.Span
	Rubric string
}

// anchoredNodes resolves each anchor to the innermost node that holds it: a
// projected value spans only its token, while the card quotes the statement.
func anchoredNodes(nodes []*birdcfg.Node, anchors []structureAnchor) map[*birdcfg.Node]string {
	matched := make(map[*birdcfg.Node]string, len(anchors))
	for _, anchor := range anchors {
		node := innermostNode(nodes, anchor.Span)
		if node == nil {
			continue
		}
		if _, ok := matched[node]; !ok || anchor.Rubric != "" {
			matched[node] = anchor.Rubric
		}
	}
	return matched
}

func innermostNode(nodes []*birdcfg.Node, anchor birdcfg.Span) *birdcfg.Node {
	for _, node := range nodes {
		if !nodeHoldsSpan(node, anchor) {
			continue
		}
		if inner := innermostNode(node.Body, anchor); inner != nil {
			return inner
		}
		return node
	}
	return nil
}

func nodeHoldsSpan(node *birdcfg.Node, span birdcfg.Span) bool {
	return node.Span.File == span.File &&
		node.Span.Start.Offset <= span.Start.Offset &&
		span.End.Offset <= node.Span.End.Offset
}

// fileStructures lists the matched nodes in the order the file writes them. A
// matched block is quoted whole, so its children need no finding of their own.
func fileStructures(source, file string, nodes []*birdcfg.Node, matched map[*birdcfg.Node]string) []unmodeledStructure {
	var out []unmodeledStructure
	for _, node := range nodes {
		rubric, ok := matched[node]
		if !ok {
			out = append(out, fileStructures(source, file, node.Body, matched)...)
			continue
		}
		entry := structureEntry(node, file)
		entry.Rubric = rubric
		entry.Code = maskedStructureCode(source, node.Span)
		out = append(out, entry)
	}
	return out
}

// structureStatementTypes lists the leading words the card may quote. Anything
// else is one generic "statement": the next word may be an option value.
var structureStatementTypes = map[string]struct{}{
	"cli":        {},
	"log":        {},
	"mrtdump":    {},
	"persist":    {},
	"scan time":  {},
	"timeformat": {},
}

func structureEntry(node *birdcfg.Node, file string) unmodeledStructure {
	entry := unmodeledStructure{File: file, Line: node.Span.Start.Line}
	words := structureWords(node)
	switch {
	case len(words) == 0:
		entry.Type = "statement"
		entry.Category = entry.Type
	case words[0] == "protocol" || words[0] == "template":
		entry = protocolStructure(entry, words)
	case (words[0] == "ipv4" || words[0] == "ipv6" || words[0] == "roa4" || words[0] == "roa6") &&
		len(words) > 1 && words[1] == "table":
		entry.Type = words[0] + " table"
		entry.Category = "table"
		entry.Subtype = words[0]
		entry.Name = wordAt(words, 2)
	case words[0] == "table" || words[0] == "filter" || words[0] == "function":
		entry.Type = words[0]
		entry.Category = words[0]
		entry.Name = wordAt(words, 1)
	default:
		entry.Type = structureStatementLabel(words)
		entry.Category = entry.Type
	}
	return entry
}

func protocolStructure(entry unmodeledStructure, words []string) unmodeledStructure {
	entry.Type = words[0]
	entry.Category = words[0]
	if len(words) > 1 {
		entry.Type += " " + words[1]
		entry.Subtype = words[1]
	}
	if len(words) > 2 && words[2] != "from" {
		entry.Name = words[2]
	}
	return entry
}

func structureStatementLabel(words []string) string {
	if _, ok := structureStatementTypes[words[0]]; ok {
		return words[0]
	}
	if len(words) > 1 {
		key := words[0] + " " + words[1]
		if _, ok := structureStatementTypes[key]; ok {
			return key
		}
	}
	return "statement"
}

func wordAt(words []string, at int) string {
	if at >= len(words) {
		return ""
	}
	return words[at]
}

// structureWords reads the leading words of a statement across the parser's
// key/value split, so a channel's "table T" still yields the name. A string,
// address or prefix is a value, so reading stops there.
func structureWords(node *birdcfg.Node) []string {
	words := make([]string, 0, 3)
	for _, tokens := range [][]birdcfg.Token{node.Head, node.Values} {
		for _, token := range tokens {
			if token.Kind != birdcfg.TokenIdentifier && token.Kind != birdcfg.TokenKeyword {
				return words
			}
			words = append(words, token.Text)
		}
	}
	return words
}
