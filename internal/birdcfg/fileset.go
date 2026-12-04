package birdcfg

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

var ErrPathOutsideConfigDir = errors.New("path outside the config directory")

// FileSet is one candidate for a whole config directory: every file the parsed
// config consists of, in logical order, each with the bytes a write would put on
// disk.
//
// ConfigDir is the directory writes are relative to; the parser's paths are the
// ones an operator can open through its reader root, so a parsed file outside
// ConfigDir is refused instead of guessed at. Building a set reads nothing.
type FileSet struct {
	// ConfigDir is the absolute directory every Path is relative to and the only one a write may touch.
	ConfigDir string

	// Files is in the same order as ParsedConfig.Files.
	Files []FileSetFile

	// includes resolves one include directive to the files it pulled in, so a candidate expands without reading the file system again.
	includes map[includeSite][]string
}

// FileSetFile is one file of a candidate set: both paths a caller needs and the bytes before and after the edits.
type FileSetFile struct {
	// Path is slash separated and relative to ConfigDir: the path a diff shows.
	Path string

	// SourcePath is the parser's path through the reader root: the file a diagnostic or an operator opens.
	SourcePath string

	// Source is the parsed text, the baseline a change is diffed against.
	Source string

	Content string
}

func (f FileSetFile) Changed() bool {
	return f.Content != f.Source
}

// BuildFileSet returns the candidate set of a parsed config with edits applied.
// Every parsed file is part of the set; one that no edit touches keeps its source
// bytes, so writing the set back reproduces the config.
//
// An edit names its file through Span.File, the parser's path, so a caller builds
// edits straight from node spans. The config directory must be absolute and every
// parsed file must lie below it, otherwise ErrPathOutsideConfigDir is returned. A
// config with diagnostics yields no set: it is not a baseline to write from.
func BuildFileSet(parsed *ParsedConfig, configDir string, edits []Edit) (*FileSet, error) {
	if parsed == nil || parsed.Root == nil || len(parsed.Files) == 0 {
		return nil, errors.New("file set error: no parsed config")
	}
	if len(parsed.Diagnostics) != 0 {
		return nil, fmt.Errorf("file set error: the config has %d diagnostics, first at %s",
			len(parsed.Diagnostics), parsed.Diagnostics[0].String())
	}
	if !filepath.IsAbs(configDir) {
		return nil, fmt.Errorf("file set error: config directory %q is not absolute", configDir)
	}
	editsByFile, err := groupEdits(parsed.Files, edits)
	if err != nil {
		return nil, err
	}
	set := &FileSet{
		ConfigDir: filepath.Clean(configDir),
		includes:  make(map[includeSite][]string),
	}
	paths, err := set.addFiles(parsed.Files, editsByFile)
	if err != nil {
		return nil, err
	}
	set.collectIncludes(parsed.Files, paths)
	return set, nil
}

func (s *FileSet) addFiles(files []*File, editsByFile map[string][]Edit) (map[*File]string, error) {
	s.Files = make([]FileSetFile, 0, len(files))
	paths := make(map[*File]string, len(files))
	for _, file := range files {
		if file == nil || file.Source == nil {
			return nil, errors.New("file set error: parsed file without source")
		}
		path, err := ConfigRelativePath(s.ConfigDir, file.Source.Path)
		if err != nil {
			return nil, err
		}
		content, err := ApplyEdits(file, editsByFile[file.Source.Path])
		if err != nil {
			return nil, err
		}
		paths[file] = path
		s.Files = append(s.Files, FileSetFile{
			Path:       path,
			SourcePath: file.Source.Path,
			Source:     file.Source.Text,
			Content:    content,
		})
	}
	return paths, nil
}

// groupEdits refuses an edit that names a file the config does not have; it would
// otherwise be dropped silently.
func groupEdits(files []*File, edits []Edit) (map[string][]Edit, error) {
	byFile := make(map[string][]Edit, len(files))
	for _, edit := range edits {
		byFile[edit.Span.File] = append(byFile[edit.Span.File], edit)
	}
	for path := range byFile {
		if !slices.ContainsFunc(files, func(file *File) bool {
			return file != nil && file.Source != nil && file.Source.Path == path
		}) {
			return nil, fmt.Errorf("file set error: edit in %q, which is not part of the parsed config", path)
		}
	}
	return byFile, nil
}

// collectIncludes keys by including file and directive text: a re-parsed candidate
// carries no pointer to the files the loader resolved, only their own text.
func (s *FileSet) collectIncludes(files []*File, paths map[*File]string) {
	for _, file := range files {
		s.collectFileIncludes(file.Nodes, paths[file], paths)
	}
}

func (s *FileSet) collectFileIncludes(nodes []*Node, owner string, paths map[*File]string) {
	for _, node := range nodes {
		if node.Kind == NodeInclude {
			targets := make([]string, 0, len(node.Include))
			for _, included := range node.Include {
				targets = append(targets, paths[included])
			}
			s.includes[includeSite{file: owner, pattern: includePattern(node)}] = targets
			continue
		}
		s.collectFileIncludes(node.Body, owner, paths)
	}
}

// Candidate is a FileSet parsed in memory: one AST per file, the config with every
// include expanded, and the problems found on the way. A candidate without
// diagnostics is the gate before a write; one with diagnostics must not be written.
type Candidate struct {
	// Files holds one parsed candidate file per entry of the file set, in the same order.
	Files []*File

	// Logical is the config BIRD reads, every include spliced in. It stays empty when
	// Diagnostics is non-empty: an unresolved include would make BIRD read the live
	// files behind it instead of the candidate.
	Logical string

	// Diagnostics holds the parse problems per file, then the include problems of the expansion.
	Diagnostics []Diagnostic
}

// Parse reads no file and resolves no include against the file system, so a
// candidate is checkable before anything is written.
func (s *FileSet) Parse() *Candidate {
	candidate := &Candidate{Files: make([]*File, 0, len(s.Files))}
	expander := candidateExpander{
		sources:  make(map[string]*File, len(s.Files)),
		relative: make(map[*File]string, len(s.Files)),
		includes: s.includes,
	}
	for _, entry := range s.Files {
		file, diags := ParseFile(entry.SourcePath, entry.Content)
		candidate.Files = append(candidate.Files, file)
		candidate.Diagnostics = append(candidate.Diagnostics, diags...)
		expander.sources[entry.Path] = file
		expander.relative[file] = entry.Path
	}
	if len(s.Files) == 0 {
		return candidate
	}
	expander.expandFile(s.Files[0].Path)
	candidate.Diagnostics = append(candidate.Diagnostics, expander.diagnostics...)
	if len(candidate.Diagnostics) == 0 {
		candidate.Logical = expander.out.String()
	}
	return candidate
}

type candidateExpander struct {
	sources     map[string]*File
	relative    map[*File]string
	includes    map[includeSite][]string
	open        []string
	out         strings.Builder
	diagnostics []Diagnostic
}

// open holds the chain being expanded: a file reached twice ends in a diagnostic
// instead of a loop.
func (e *candidateExpander) expandFile(path string) {
	file, known := e.sources[path]
	if !known {
		e.report(Span{File: path}, fmt.Sprintf("include error: the candidate has no file %q", path))
		return
	}
	if slices.Contains(e.open, path) {
		e.report(Span{File: file.Source.Path}, fmt.Sprintf("include error: include cycle: %q is already open", path))
		return
	}
	e.open = append(e.open, path)
	e.expandStatements(file, file.Nodes, 0, len(file.Source.Text))
	e.open = e.open[:len(e.open)-1]
}

func (e *candidateExpander) expandStatements(file *File, nodes []*Node, from, to int) {
	cursor := from
	for _, node := range nodes {
		e.out.WriteString(file.Source.Text[cursor:node.Span.Start.Offset])
		e.expandStatement(file, node)
		cursor = node.Span.End.Offset
	}
	e.out.WriteString(file.Source.Text[cursor:to])
}

func (e *candidateExpander) expandStatement(file *File, node *Node) {
	if node.Kind == NodeInclude {
		e.expandInclude(file, node)
		return
	}
	e.expandStatements(file, node.Body, node.Span.Start.Offset, node.Span.End.Offset)
}

// An include the parsed config does not know, because an edit rewrote its path, is
// reported and left in place: reading its targets from disk is what a candidate
// check must not do.
func (e *candidateExpander) expandInclude(file *File, node *Node) {
	pattern := includePattern(node)
	targets, known := e.includes[includeSite{file: e.relative[file], pattern: pattern}]
	if !known {
		e.report(node.Span, fmt.Sprintf("include error: no candidate file for %q", pattern))
		e.out.WriteString(file.Source.Text[node.Span.Start.Offset:node.Span.End.Offset])
		return
	}
	for _, target := range targets {
		e.expandFile(target)
	}
}

func (e *candidateExpander) report(span Span, message string) {
	e.diagnostics = append(e.diagnostics, Diagnostic{Span: span, Message: message})
}

// includeSite is what a re-parsed candidate can match an include directive by.
type includeSite struct {
	file    string
	pattern string
}

// ConfigRelativePath returns a parsed file's path relative to the config
// directory, slash separated. It refuses a file outside configDir instead of
// reducing it to something that looks relative: the reader root and the write
// target are separate anchors.
func ConfigRelativePath(configDir, sourcePath string) (string, error) {
	if rel, err := filepath.Rel(configDir, sourcePath); err == nil {
		rel = filepath.ToSlash(rel)
		if rel != "." && fs.ValidPath(rel) {
			return rel, nil
		}
	}
	return "", fmt.Errorf("%w: %q is not below the config directory %q",
		ErrPathOutsideConfigDir, sourcePath, configDir)
}
