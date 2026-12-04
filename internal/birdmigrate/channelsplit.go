package birdmigrate

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// planChannelSplits copies a kernel or static protocol once per address family,
// because BIRD 3 allows one family per instance, and removes the other family's
// channel and routes from each copy. Common options are duplicated unchanged.
//
// The copy stays plain text built from the block's own spans, which keeps every
// comment and the exact channel body; no table name is edited, since a pipe's table
// option is not a channel declaration.
func (p *planner) planChannelSplits() error {
	for _, file := range p.parsed.Files {
		for _, node := range file.Nodes {
			if err := p.planChannelSplit(file, node); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *planner) planChannelSplit(file *birdcfg.File, node *birdcfg.Node) error {
	if node.Kind != birdcfg.NodeProtocol && node.Kind != birdcfg.NodeTemplate {
		return nil
	}
	split, reason := analyzeChannelSplit(file, node)
	if reason != "" {
		p.report.addDiagnostic(node.Span, reason)
		return nil
	}
	if split == nil {
		return nil
	}
	if node.Kind == birdcfg.NodeTemplate {
		p.report.addDiagnostic(node.Span,
			fmt.Sprintf("migration: %s carries both address families in a template; left unchanged", split.describe()))
		return nil
	}
	if p.hasEditInside(node.Span) {
		p.report.addDiagnostic(node.Span,
			fmt.Sprintf("migration: %s also needs another rewrite inside the block; address families left unchanged",
				split.describe()))
		return nil
	}
	if reason := p.splitNameConflict(split); reason != "" {
		p.report.addDiagnostic(node.Span, reason)
		return nil
	}
	text, err := renderChannelSplit(split)
	if err != nil {
		return err
	}
	p.addEdit(node.Span, text)
	p.report.addChange(RuleChannelSplit, node.Span, split.summary())
	return nil
}

type addressFamily uint8

const (
	afUnknown addressFamily = iota
	afIPv4
	afIPv6
)

func (af addressFamily) String() string {
	switch af {
	case afIPv4:
		return "ipv4"
	case afIPv6:
		return "ipv6"
	}
	return "unknown"
}

type channelSplit struct {
	file      *birdcfg.File
	node      *birdcfg.Node
	proto     string
	name      string
	nameSpan  birdcfg.Span
	channels  []*birdcfg.Node
	routes    []routeAssignment
	hasRoutes bool
	inherits  bool
}

type routeAssignment struct {
	span birdcfg.Span
	af   addressFamily
}

func analyzeChannelSplit(file *birdcfg.File, node *birdcfg.Node) (*channelSplit, string) {
	words := headWords(node)
	if len(words) < 2 || (words[1] != "kernel" && words[1] != "static") {
		return nil, ""
	}
	split := &channelSplit{
		file:      file,
		node:      node,
		proto:     words[1],
		hasRoutes: words[1] == "static",
		inherits:  slices.Contains(words, "from"),
	}
	split.readName(words)
	unsupported, reason := split.collectParts()
	if reason != "" {
		return nil, reason
	}
	if reason := split.checkChannels(unsupported); reason != "" {
		return nil, reason
	}
	if len(split.channels) == 0 {
		return nil, ""
	}
	if split.inherits {
		return nil, fmt.Sprintf("migration: %s inherits from a template; address families left unchanged",
			split.describe())
	}
	if len(split.channels) < 2 {
		return nil, ""
	}
	return split, ""
}

// A route whose prefix cannot be classified makes the split unsafe: moving it to the
// wrong family would change what the protocol exports.
func (s *channelSplit) collectParts() (bool, string) {
	unsupported := false
	for _, child := range s.node.Body {
		af, channel := channelFamily(child)
		switch {
		case channel && af == afUnknown:
			unsupported = true
		case channel:
			s.channels = append(s.channels, child)
		case s.hasRoutes && headKey(child) == "route":
			route, ok := routeFamily(child)
			if !ok {
				return false, fmt.Sprintf("migration: %s has a route without a classifiable prefix; address families left unchanged",
					s.describe())
			}
			s.routes = append(s.routes, routeAssignment{span: child.Span, af: route})
		case s.proto == "kernel" && headKey(child) == "route":
			return false, fmt.Sprintf("migration: %s has a route option the kernel protocol does not take; left unchanged",
				s.describe())
		}
	}
	return unsupported, ""
}

func (s *channelSplit) readName(words []string) {
	if len(words) > 2 && words[2] != "from" {
		s.name = words[2]
		s.nameSpan = s.node.Head[2].Span
	}
}

func (s *channelSplit) checkChannels(unsupported bool) string {
	if len(s.channels) == 0 {
		return ""
	}
	if unsupported {
		return fmt.Sprintf("migration: %s has a channel type that cannot be split; left unchanged", s.describe())
	}
	if len(s.channels) == 1 {
		return ""
	}
	if len(s.channels) > 2 {
		return fmt.Sprintf("migration: %s has %d channels; address families left unchanged",
			s.describe(), len(s.channels))
	}
	first, _ := channelFamily(s.channels[0])
	second, _ := channelFamily(s.channels[1])
	if first == second {
		return fmt.Sprintf("migration: %s has two %s channels; address families left unchanged",
			s.describe(), first)
	}
	return ""
}

func channelFamily(node *birdcfg.Node) (addressFamily, bool) {
	if len(node.Head) == 0 {
		return afUnknown, false
	}
	switch node.Head[0].Text {
	case "ipv4":
		return afIPv4, true
	case "ipv6":
		return afIPv6, true
	case "roa4", "roa6":
		return afUnknown, true
	}
	return afUnknown, false
}

func routeFamily(node *birdcfg.Node) (addressFamily, bool) {
	if len(node.Values) == 0 {
		return afUnknown, false
	}
	prefix := node.Values[0]
	switch prefix.Kind {
	case birdcfg.TokenPrefix, birdcfg.TokenIPv4, birdcfg.TokenIPv6:
	default:
		return afUnknown, false
	}
	if strings.Contains(prefix.Text, ":") {
		return afIPv6, true
	}
	return afIPv4, true
}

func (s *channelSplit) describe() string {
	if s.name == "" {
		return "protocol " + s.proto
	}
	return "protocol " + s.proto + " " + s.name
}

func (s *channelSplit) summary() string {
	if s.name == "" {
		return fmt.Sprintf("split protocol %s into ipv4 and ipv6 instances", s.proto)
	}
	return fmt.Sprintf("split protocol %s %s into %s_v4 and %s_v6", s.proto, s.name, s.name, s.name)
}

func (s *channelSplit) familyName(af addressFamily) string {
	if s.name == "" {
		return s.proto
	}
	return s.name + "_" + af.suffix()
}

func (af addressFamily) suffix() string {
	switch af {
	case afIPv4:
		return "v4"
	case afIPv6:
		return "v6"
	}
	return "unknown"
}

// A renamed protocol would silently move references, so the original name must be
// unreferenced and the generated names unused.
func (p *planner) splitNameConflict(split *channelSplit) string {
	if split.name == "" {
		return ""
	}
	if p.tokenUsedElsewhere(split.name, split.nameSpan) {
		return fmt.Sprintf("migration: %s is referenced outside its declaration; address families left unchanged",
			split.name)
	}
	for _, af := range []addressFamily{afIPv4, afIPv6} {
		name := split.name + "_" + af.suffix()
		if p.tokenUsedElsewhere(name, birdcfg.Span{}) {
			return fmt.Sprintf("migration: generated protocol name %s is already used; address families left unchanged", name)
		}
	}
	return ""
}

func (p *planner) tokenUsedElsewhere(name string, except birdcfg.Span) bool {
	for _, file := range p.parsed.Files {
		// The config already parsed, so lexical diagnostics cannot change which
		// tokens exist; only their spans matter here.
		tokens, _ := birdcfg.LexConfigText(file.Source.Path, file.Source.Text)
		for _, token := range tokens {
			if token.Text != name {
				continue
			}
			if token.Span.File == except.File &&
				token.Span.Start.Offset == except.Start.Offset &&
				token.Span.End.Offset == except.End.Offset {
				continue
			}
			return true
		}
	}
	return false
}

func renderChannelSplit(split *channelSplit) (string, error) {
	src := split.file.Source.Text
	base := split.node.Span.Start.Offset
	orig := src[base:split.node.Span.End.Offset]
	copies := make([]string, 0, len(split.channels))
	for _, channel := range split.channels {
		af, _ := channelFamily(channel)
		copyText, err := renderFamilyCopy(split, channel, af, orig, base)
		if err != nil {
			return "", err
		}
		copies = append(copies, copyText)
	}
	indent := lineIndent(src, base)
	return strings.Join(copies, "\n"+indent), nil
}

func renderFamilyCopy(split *channelSplit, channel *birdcfg.Node, af addressFamily, orig string, base int) (string, error) {
	edits := make([]blockTextEdit, 0, len(split.channels)+len(split.routes))
	for _, other := range split.channels {
		if other != channel {
			edits = append(edits, blockTextEdit{span: statementLineSpan(split.file.Source.Text, other.Span)})
		}
	}
	if split.hasRoutes {
		for _, route := range split.routes {
			if route.af != af {
				edits = append(edits, blockTextEdit{span: statementLineSpan(split.file.Source.Text, route.span)})
			}
		}
	}
	if split.name != "" {
		edits = append(edits, blockTextEdit{span: split.nameSpan, text: split.familyName(af)})
	}
	return spliceBlock(orig, base, edits)
}

type blockTextEdit struct {
	span birdcfg.Span
	text string
}

// An invalid span is a programming error in the migration, not a config problem:
// the spans come from direct children and the block's own head.
func spliceBlock(orig string, base int, edits []blockTextEdit) (string, error) {
	slices.SortStableFunc(edits, func(a, b blockTextEdit) int {
		return cmp.Compare(a.span.Start.Offset, b.span.Start.Offset)
	})
	var out strings.Builder
	cursor := 0
	for _, edit := range edits {
		start := edit.span.Start.Offset - base
		end := edit.span.End.Offset - base
		if start < cursor || end < start || end > len(orig) {
			return "", fmt.Errorf("migration error: split edit [%d,%d) is outside the protocol block", start, end)
		}
		out.WriteString(orig[cursor:start])
		out.WriteString(edit.text)
		cursor = end
	}
	out.WriteString(orig[cursor:])
	return out.String(), nil
}

// Widening to the whole line keeps the split output free of empty indentation; a
// line shared with another statement is left alone.
func statementLineSpan(src string, span birdcfg.Span) birdcfg.Span {
	start := strings.LastIndexByte(src[:span.Start.Offset], '\n') + 1
	if !isIndent(src[start:span.Start.Offset]) {
		return span
	}
	newline := strings.IndexByte(src[span.End.Offset:], '\n')
	end := len(src)
	if newline >= 0 {
		end = span.End.Offset + newline + 1
	}
	rest := strings.TrimSuffix(src[span.End.Offset:end], "\n")
	if !isEmptyOrComment(rest) {
		return span
	}
	return birdcfg.Span{File: span.File, Start: birdcfg.Position{Offset: start}, End: birdcfg.Position{Offset: end}}
}

func isIndent(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] != ' ' && text[i] != '\t' {
			return false
		}
	}
	return true
}

func isEmptyOrComment(text string) bool {
	trimmed := strings.TrimSpace(text)
	return trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "/*")
}
