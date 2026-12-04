package birdcfg

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// maxIncludeDepth is BIRD's include nesting limit (MAX_INCLUDE_DEPTH).
const maxIncludeDepth = 8

// ParseConfigTree parses the config entry file and every file its includes pull in.
//
// root anchors absolute include paths: a running BIRD resolves them against "/",
// while a test passes the directory that stands in for the tree, so
// "/etc/bird/bird.conf" becomes "<root>/etc/bird/bird.conf". entry is the path BIRD
// would be given with -c and is interpreted the same way.
//
// Files are parsed once and listed entry first, depth-first at each include site.
// Wildcards expand in glob order, and as in BIRD an unmatched wildcard is not an
// error while a plain path must exist.
//
// Every read goes through an os.Root, so a path that leaves root through ".." or a
// symlink fails at the read itself; a cycle, a second include of the same file and a
// depth beyond maxIncludeDepth are reported without reading either. os.Root does not
// follow an absolute symlink, even one pointing back into root, so a tree linked
// with absolute targets is reported instead of read.
func ParseConfigTree(root, entry string) *ParsedConfig {
	l := &includeLoader{parsed: make(map[string]*File)}
	if err := l.setRoot(root); err != nil {
		l.report(Span{File: root}, err.Error())
		return &ParsedConfig{Diagnostics: l.diagnostics}
	}
	defer l.close()

	rel, err := resolveIncludePath("", entry)
	if err != nil {
		l.report(Span{File: entry}, err.Error())
		return &ParsedConfig{Diagnostics: l.diagnostics}
	}
	rootFile := l.load(rel, 0, Span{})
	return &ParsedConfig{Files: l.files, Root: rootFile, Diagnostics: l.diagnostics}
}

// resolvedRoot is the root with its symlinks resolved, which a diagnostic compares
// a link target against: a root reached through a symlink would otherwise make
// every link look escaped.
func (l *includeLoader) setRoot(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("include error: cannot resolve the config root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("include error: cannot resolve the config root: %w", err)
	}
	tree, err := os.OpenRoot(abs)
	if err != nil {
		return fmt.Errorf("include error: cannot open the config root: %w", err)
	}
	l.root = abs
	l.resolvedRoot = resolved
	l.tree = tree
	l.dir = tree.FS()
	return nil
}

// The parse has already returned every byte it read, so a close error has nothing left to change.
func (l *includeLoader) close() {
	_ = l.tree.Close()
}

// Paths inside the loader are root-relative slash paths; dir is the os.Root view,
// so no absolute path reaches the file system.
type includeLoader struct {
	root         string
	resolvedRoot string
	tree         *os.Root
	dir          fs.FS
	parsed       map[string]*File
	files        []*File
	open         []string
	diagnostics  []Diagnostic
}

func (l *includeLoader) report(span Span, message string) {
	l.diagnostics = append(l.diagnostics, Diagnostic{Span: span, Message: message})
}

// at is the directive that pulled the file in, empty for the entry file.
func (l *includeLoader) load(rel string, depth int, at Span) *File {
	if depth > maxIncludeDepth {
		l.reportAt(at, rel, fmt.Sprintf("include error: include depth %d exceeds the limit of %d", depth, maxIncludeDepth))
		return nil
	}
	if slices.Contains(l.open, rel) {
		l.reportAt(at, rel, fmt.Sprintf("include error: include cycle: %q is already open", rel))
		return nil
	}
	if file, seen := l.parsed[rel]; seen {
		l.reportAt(at, rel, fmt.Sprintf("include error: %q is included more than once", rel))
		return file
	}
	data, ok := l.readConfigFile(rel, at)
	if !ok {
		return nil
	}
	file, diags := ParseFile(l.displayPath(rel), string(data))
	l.diagnostics = append(l.diagnostics, diags...)
	l.parsed[rel] = file
	l.files = append(l.files, file)
	l.open = append(l.open, rel)
	l.followIncludes(file.Nodes, rel, depth)
	l.open = l.open[:len(l.open)-1]
	return file
}

// BIRD splices an include wherever it stands, so nested blocks are followed too.
func (l *includeLoader) followIncludes(nodes []*Node, from string, depth int) {
	for _, node := range nodes {
		if node.Kind == NodeInclude {
			node.Include = l.expandInclude(includePattern(node), from, depth, node.Span)
			continue
		}
		l.followIncludes(node.Body, from, depth)
	}
}

func (l *includeLoader) expandInclude(pattern, from string, depth int, at Span) []*File {
	rel, err := resolveIncludePath(from, pattern)
	if err != nil {
		l.report(at, err.Error())
		return nil
	}
	if !strings.ContainsAny(rel, "*?[") {
		if file := l.load(rel, depth+1, at); file != nil {
			return []*File{file}
		}
		return nil
	}
	matches, err := fs.Glob(l.dir, rel)
	if err != nil {
		l.report(at, fmt.Sprintf("include error: pattern %q: %v", pattern, err))
		return nil
	}
	var files []*File
	for _, match := range matches {
		info, statErr := fs.Stat(l.dir, match)
		if statErr == nil && info.IsDir() {
			continue // BIRD skips directories a wildcard matched
		}
		// A match that cannot be stat'ed is loaded anyway: the read through the
		// root reports why, and a symlink out of the root fails there.
		if file := l.load(match, depth+1, at); file != nil {
			files = append(files, file)
		}
	}
	return files
}

// os.Root refuses every path that resolves outside it, so this read is the
// containment check and no check-then-read gap remains.
func (l *includeLoader) readConfigFile(rel string, at Span) ([]byte, bool) {
	data, err := fs.ReadFile(l.dir, rel)
	if err != nil {
		l.reportAt(at, rel, l.readErrorMessage(rel, err))
		return nil, false
	}
	return data, true
}

// Root does not say which target it declined to follow, so the diagnostic resolves
// the link for the operator; that lookup is a message aid, not a second
// containment check.
func (l *includeLoader) readErrorMessage(rel string, err error) string {
	full := filepath.Join(l.root, filepath.FromSlash(rel))
	target, resolveErr := filepath.EvalSymlinks(full)
	if resolveErr != nil {
		return fmt.Sprintf("include error: %q cannot be resolved: %v", rel, err)
	}
	inside, relErr := filepath.Rel(l.resolvedRoot, target)
	if relErr != nil || !filepath.IsLocal(inside) {
		return fmt.Sprintf("include error: %q resolves to %q, outside the config root", rel, target)
	}
	return fmt.Sprintf("include error: %q cannot be read: %v", rel, err)
}

func (l *includeLoader) reportAt(at Span, rel, message string) {
	if at.File == "" {
		at = Span{File: l.displayPath(rel)}
	}
	l.report(at, message)
}

func (l *includeLoader) displayPath(rel string) string {
	return filepath.Join(l.root, filepath.FromSlash(rel))
}

// Absolute paths are anchored at the root because a config names the paths BIRD
// sees; relative ones resolve against the directory of the including file, the way
// BIRD does.
func resolveIncludePath(from, includePath string) (string, error) {
	if includePath == "" {
		return "", fmt.Errorf("include error: empty path")
	}
	rel := includePath
	if !strings.HasPrefix(rel, "/") {
		rel = path.Join(path.Dir(from), rel)
	}
	rel = strings.TrimPrefix(path.Clean(rel), "/")
	if !fs.ValidPath(rel) {
		return "", fmt.Errorf("include error: path %q is outside the config root", includePath)
	}
	return rel, nil
}

func includePattern(node *Node) string {
	return strings.TrimSuffix(strings.TrimPrefix(node.Head[1].Text, `"`), `"`)
}
