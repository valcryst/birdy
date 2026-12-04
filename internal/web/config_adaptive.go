package web

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// adaptiveRoot is where the parser anchors absolute include paths. A running BIRD
// resolves them against "/", and the config files it loads are the ones under the
// config directory birdy writes to.
const adaptiveRoot = "/"

// adaptiveConfig is the operator's config as it stands on disk: the parsed tree,
// the logical config those files add up to, the digests a baseline compares
// against, and what this instance stores for it.
type adaptiveConfig struct {
	parsed *birdcfg.ParsedConfig
	root   string
	// entry is the path the parser reported for the entry file. A baseline records
	// it, so it must be the parser's spelling and not the caller's.
	entry      string
	logical    string
	current    store.ConfigBaseline
	stored     store.ConfigBaseline
	socketPath string
}

// AdaptiveConfigBaseline parses the config below configDir and returns the baseline
// an adaptive adoption records: the loader root, the entry file, every resolved
// include in the order BIRD reads them, each file's SHA-256, and the digest of the
// logical config they form. root anchors absolute include paths ("/" in
// production); configDir is the directory writes are relative to. The entry is
// normalized, so a baseline taken here compares equal to the state readAdaptiveConfig
// reads later whatever spelling the caller used.
//
// It reads more than it must for no one: an adoption records exactly the state the
// next page would compare against, which is why it comes from the same reader.
func AdaptiveConfigBaseline(root, configDir, entry string) (store.ConfigBaseline, error) {
	entry = filepath.Clean(entry)
	parsed := birdcfg.ParseConfigTree(root, entry)
	if len(parsed.Diagnostics) != 0 {
		return store.ConfigBaseline{}, fmt.Errorf("parse %s: %s", entry, parsed.Diagnostics[0].String())
	}
	candidate, err := buildAdaptiveCandidate(parsed, filepath.Clean(configDir), nil)
	if err != nil {
		return store.ConfigBaseline{}, err
	}
	baseline := adaptiveBaselineFromFiles(candidate.set.Files, candidate.parsed.Logical, root, parsedEntryPath(parsed, entry), false)
	if msg := baseline.Validate(); msg != "" {
		return store.ConfigBaseline{}, errors.New(msg)
	}
	return baseline, nil
}

// adaptiveBaselineFromFiles is the baseline of one file set: every file's digest in
// include order and the logical hash of the config they form. byContent picks the
// candidate bytes over the parsed bytes, which is what a confirm records.
func adaptiveBaselineFromFiles(files []birdcfg.FileSetFile, logical, root, entry string, byContent bool) store.ConfigBaseline {
	baseline := store.ConfigBaseline{Root: root, Entry: filepath.Clean(entry), LogicalHash: hashBytes([]byte(logical))}
	for _, file := range files {
		text := file.Source
		if byContent {
			text = file.Content
		}
		baseline.Files = append(baseline.Files, store.ConfigBaselineFile{
			Path:   file.SourcePath,
			SHA256: hashBytes([]byte(text)),
		})
	}
	return baseline
}

// matchesConfigBaseline reports whether the files just read are the ones a stored
// baseline describes. Order matters: it is the include order, so a reordered slice
// describes a config BIRD never reads.
func matchesConfigBaseline(stored, current store.ConfigBaseline) bool {
	if stored.Empty() || stored.Root != current.Root || stored.Entry != current.Entry ||
		stored.LogicalHash != current.LogicalHash || len(stored.Files) != len(current.Files) {
		return false
	}
	for i, file := range stored.Files {
		if file != current.Files[i] {
			return false
		}
	}
	return true
}

// readAdaptiveConfig parses the files birdy edits in adaptive mode and digests them
// the way a baseline does. Stored baseline paths are absolute and rooted at the
// parse root, so an unadopted install is parsed with adaptiveRoot.
func (s *Server) readAdaptiveConfig() (adaptiveConfig, error) {
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return adaptiveConfig{}, fmt.Errorf("read the config baseline: %w", err)
	}
	root := settings.ConfigBaseline.Root
	if root == "" {
		root = adaptiveRoot
	}
	entry := filepath.Clean(s.birdConfPath)
	parsed := birdcfg.ParseConfigTree(root, entry)
	if len(parsed.Diagnostics) != 0 {
		return adaptiveConfig{}, fmt.Errorf("parse %s: %s", entry, parsed.Diagnostics[0].String())
	}
	candidate, err := buildAdaptiveCandidate(parsed, s.configDir(), nil)
	if err != nil {
		return adaptiveConfig{}, err
	}
	entry = parsedEntryPath(parsed, entry)
	return adaptiveConfig{
		parsed:     parsed,
		root:       root,
		entry:      entry,
		logical:    candidate.parsed.Logical,
		current:    adaptiveBaselineFromFiles(candidate.set.Files, candidate.parsed.Logical, root, entry, false),
		stored:     settings.ConfigBaseline,
		socketPath: s.controlSocketPath(settings.BirdSocketPath),
	}, nil
}

// parsedEntryPath is the entry file as the parser resolved it, which is what BIRD and
// a stored baseline name. It falls back to the caller's path when the parser reported
// none, so a baseline can never be built on an empty entry silently.
func parsedEntryPath(parsed *birdcfg.ParsedConfig, fallback string) string {
	if parsed != nil && parsed.Root != nil && parsed.Root.Source != nil {
		return filepath.Clean(parsed.Root.Source.Path)
	}
	return filepath.Clean(fallback)
}

// adaptiveAuthorship classifies the files against the stored baseline, in the same
// vocabulary the native side uses for bird.conf: owned means unchanged since birdy
// adopted them, edited means someone wrote them out of band, and foreign means no
// baseline was ever recorded.
func adaptiveAuthorship(source adaptiveConfig) authorship {
	if source.stored.Empty() {
		return authForeign
	}
	if !matchesConfigBaseline(source.stored, source.current) {
		return authEdited
	}
	return authOwned
}

// adaptiveCandidate is the file set a draft produces on top of the parsed config,
// re-parsed in memory: the layout a write uses, the config BIRD would read, and
// the diff per source file.
type adaptiveCandidate struct {
	set    *birdcfg.FileSet
	parsed *birdcfg.Candidate
	files  []birdconf.FileChange
}

// buildAdaptiveCandidate applies edits to the parsed config and checks the result
// without reading or writing a file. A candidate the parser rejects is an error: a
// config with diagnostics is not something to write.
func buildAdaptiveCandidate(parsed *birdcfg.ParsedConfig, configDir string, edits []birdcfg.Edit) (adaptiveCandidate, error) {
	set, err := birdcfg.BuildFileSet(parsed, configDir, edits)
	if err != nil {
		return adaptiveCandidate{}, fmt.Errorf("adaptive file set: %w", err)
	}
	candidate := set.Parse()
	if len(candidate.Diagnostics) != 0 {
		return adaptiveCandidate{}, fmt.Errorf("adaptive candidate: %s", candidate.Diagnostics[0].String())
	}
	return adaptiveCandidate{set: set, parsed: candidate, files: adaptiveFileChanges(set)}, nil
}

// adaptiveEdits applies one draft to the parsed config. A draft the updater refuses
// comes back as blockers, one literal per refused change: the draft is applied as a
// whole, so the caller shows why nothing can be written instead of writing the part
// that happened to be unambiguous.
func (s *Server) adaptiveEdits(parsed *birdcfg.ParsedConfig, draft configmap.Draft) (adaptiveCandidate, []string, error) {
	edits, err := configmap.ApplyDraft(parsed, draft)
	if err != nil {
		var refused *configmap.UpdateError
		if errors.As(err, &refused) {
			return adaptiveCandidate{}, draftBlockerMessages(refused), nil
		}
		return adaptiveCandidate{}, nil, fmt.Errorf("apply the config draft: %w", err)
	}
	candidate, err := buildAdaptiveCandidate(parsed, s.configDir(), edits)
	if err != nil {
		return adaptiveCandidate{}, nil, err
	}
	return candidate, nil, nil
}

// draftBlockerMessages renders every refusal of one draft, so a page shows all of
// them rather than the first.
func draftBlockerMessages(refused *configmap.UpdateError) []string {
	out := make([]string, 0, len(refused.Blocked))
	for _, blocker := range refused.Blocked {
		out = append(out, blocker.String())
	}
	return out
}

// adaptiveFileChanges diffs every file of a candidate set against the bytes it
// would write, with secrets masked on both sides: the diff is rendered into a
// browser, and the source files hold the real session passwords.
func adaptiveFileChanges(set *birdcfg.FileSet) []birdconf.FileChange {
	out := make([]birdconf.FileChange, 0, len(set.Files))
	for i, file := range set.Files {
		hunks := birdconf.Diff(birdconf.MaskPasswords(file.Source), birdconf.MaskPasswords(file.Content), 3)
		added, removed := birdconf.Stat(hunks)
		status := "unchanged"
		if file.Changed() {
			status = "modified"
		}
		out = append(out, birdconf.FileChange{
			Path: file.Path, File: file.Path, Title: adaptiveFileTitle(i),
			Status: status, Added: added, Removed: removed, Hunks: hunks,
		})
	}
	return out
}

// adaptiveFileTitle names a file's role in the config, so the diff tree says why a
// file matters rather than repeating its path.
func adaptiveFileTitle(index int) string {
	if index == 0 {
		return "entry file"
	}
	return "included file"
}
