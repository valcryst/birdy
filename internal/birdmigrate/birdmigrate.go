// Package birdmigrate rewrites a parsed BIRD 2 configuration into the forms BIRD
// 3.3 accepts without warnings, as far as the equivalent form is proven. It works
// on the AST and returns edits; only Migrate builds a file set, and nothing here
// reads or writes a file.
//
// The rules cover case-arm braces, bool function results, the MD5 authentication a
// password relied on, the otc attribute rename and kernel/static address-family
// splits. Anything the migration cannot prove equivalent stays unchanged and is
// reported as a diagnostic instead.
package birdmigrate

import (
	"errors"
	"fmt"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// Result is what a run produces: the candidate set a write would use and the report.
type Result struct {
	FileSet *birdcfg.FileSet
	Report  Report
}

// Plan returns the edits that migrate the parsed config and the report of what the
// rules changed or refused. A config with parse diagnostics is refused, because its
// AST is not a baseline to rewrite.
func Plan(parsed *birdcfg.ParsedConfig) ([]birdcfg.Edit, Report, error) {
	if parsed == nil || len(parsed.Files) == 0 {
		return nil, Report{}, errors.New("migration error: no parsed config")
	}
	if len(parsed.Diagnostics) != 0 {
		return nil, Report{}, fmt.Errorf("migration error: the config has %d diagnostics, first at %s",
			len(parsed.Diagnostics), parsed.Diagnostics[0].String())
	}
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			return nil, Report{}, errors.New("migration error: parsed config has a file without source")
		}
	}
	p := &planner{parsed: parsed}
	p.planFunctions()
	p.planCaseArms()
	p.planAuthentication()
	p.planMasterTables()
	p.planOTCAttribute()
	if err := p.planChannelSplits(); err != nil {
		return nil, Report{}, err
	}
	return p.edits, p.report.sorted(), nil
}

// Migrate returns the candidate set for configDir; Plan's refusals and BuildFileSet's
// checks come back as an error.
func Migrate(parsed *birdcfg.ParsedConfig, configDir string) (*Result, error) {
	edits, report, err := Plan(parsed)
	if err != nil {
		return nil, err
	}
	fileSet, err := birdcfg.BuildFileSet(parsed, configDir, edits)
	if err != nil {
		return nil, fmt.Errorf("migration error: %w", err)
	}
	return &Result{FileSet: fileSet, Report: report}, nil
}

type planner struct {
	parsed *birdcfg.ParsedConfig
	edits  []birdcfg.Edit
	report Report
}

func (p *planner) addEdit(span birdcfg.Span, text string) {
	p.edits = append(p.edits, birdcfg.Edit{Span: span, Text: text})
}

func insertAt(path string, offset int) birdcfg.Span {
	pos := birdcfg.Position{Offset: offset}
	return birdcfg.Span{File: path, Start: pos, End: pos}
}

// A split rewrites the whole block, so an edit inside it would overlap the replacement.
func (p *planner) hasEditInside(span birdcfg.Span) bool {
	for _, edit := range p.edits {
		if edit.Span.File != span.File {
			continue
		}
		if edit.Span.Start.Offset >= span.Start.Offset && edit.Span.Start.Offset < span.End.Offset {
			return true
		}
	}
	return false
}

func (p *planner) walk(visit func(file *birdcfg.File, node *birdcfg.Node)) {
	for _, file := range p.parsed.Files {
		walkNodes(file, file.Nodes, visit)
	}
}

func walkNodes(file *birdcfg.File, nodes []*birdcfg.Node, visit func(file *birdcfg.File, node *birdcfg.Node)) {
	for _, node := range nodes {
		visit(file, node)
		walkNodes(file, node.Body, visit)
		walkNodes(file, node.Else, visit)
	}
}

func headKey(node *birdcfg.Node) string {
	if len(node.Head) == 0 {
		return ""
	}
	return node.Head[0].Text
}

func headWords(node *birdcfg.Node) []string {
	words := make([]string, 0, len(node.Head))
	for _, token := range node.Head {
		words = append(words, token.Text)
	}
	return words
}
