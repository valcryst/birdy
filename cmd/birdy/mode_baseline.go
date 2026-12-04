package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

type diskConfig struct {
	baseline store.ConfigBaseline
	logical  string
}

// readDiskConfig reads the tree the way BIRD does and writes nothing.
//
// birdConf must be absolute: the parser anchors absolute include paths at root,
// so a relative entry would resolve against root instead of the working
// directory. A config with diagnostics is refused, because one the parser
// cannot read is no baseline to adopt and no state to diff against.
func readDiskConfig(root, birdConf string) (diskConfig, error) {
	if !filepath.IsAbs(birdConf) {
		return diskConfig{}, fmt.Errorf("config file %q must be an absolute path", birdConf)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return diskConfig{}, fmt.Errorf("resolve config root %q: %w", root, err)
	}
	// The parser reads through the anchor, so the entry has to be named as it sits
	// below the root.
	rel, err := configEntryPath(absRoot, birdConf)
	if err != nil {
		return diskConfig{}, err
	}
	parsed := birdcfg.ParseConfigTree(absRoot, rel)
	if len(parsed.Diagnostics) > 0 {
		return diskConfig{}, fmt.Errorf("%s has %d parse diagnostics, first: %s",
			birdConf, len(parsed.Diagnostics), parsed.Diagnostics[0])
	}
	// The file set is the expanded view the writer works from, with the root as
	// its write anchor, so no included file can sit outside it.
	set, err := birdcfg.BuildFileSet(parsed, absRoot, nil)
	if err != nil {
		return diskConfig{}, fmt.Errorf("build config file set: %w", err)
	}
	candidate := set.Parse()
	if len(candidate.Diagnostics) > 0 {
		return diskConfig{}, fmt.Errorf("%s does not expand cleanly: %s", birdConf, candidate.Diagnostics[0])
	}
	files := make([]store.ConfigBaselineFile, 0, len(set.Files))
	for _, file := range set.Files {
		files = append(files, store.ConfigBaselineFile{
			Path:   file.SourcePath,
			SHA256: sha256Hex([]byte(file.Source)),
		})
	}
	return diskConfig{
		baseline: store.ConfigBaseline{
			Root:        absRoot,
			Entry:       parsed.Root.Source.Path,
			Files:       files,
			LogicalHash: sha256Hex([]byte(candidate.Logical)),
		},
		logical: candidate.Logical,
	}, nil
}

// sha256Hex digests exactly these bytes, so a whitespace-only edit still counts
// as an external change.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// countChangedBaselineFiles counts added, dropped and changed files, so a
// re-adoption reports the drift it abandons.
func countChangedBaselineFiles(previous, next store.ConfigBaseline) int {
	before := make(map[string]string, len(previous.Files))
	for _, file := range previous.Files {
		before[file.Path] = file.SHA256
	}
	changed := 0
	for _, file := range next.Files {
		if before[file.Path] != file.SHA256 {
			changed++
		}
		delete(before, file.Path)
	}
	return changed + len(before)
}

func writeConfigBaseline(w io.Writer, baseline store.ConfigBaseline) {
	fmt.Fprintf(w, "root %s, entry %s\n", baseline.Root, baseline.Entry)
	for _, file := range baseline.Files {
		fmt.Fprintf(w, "  %s  %s\n", file.SHA256, file.Path)
	}
	fmt.Fprintf(w, "  logical hash %s\n", baseline.LogicalHash)
}

// writeReplacementDiff prints what a native apply changes on disk; both texts
// must already be masked.
func writeReplacementDiff(w io.Writer, oldText, newText string) (added, removed int) {
	hunks := render.Diff(oldText, newText, 3)
	added, removed = render.Stat(hunks)
	for _, hunk := range hunks {
		fmt.Fprintln(w, hunk.Header())
		for _, line := range hunk.Lines {
			fmt.Fprintf(w, "%c%s\n", line.Op, line.Text)
		}
	}
	return added, removed
}
