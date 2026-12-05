package configmap

import (
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// insertAnchor is the place one or more new statements go: a byte offset in one
// file plus the bytes written before the first statement, between two, and after
// the last. Statements inserted at the same anchor keep the order the draft gave
// them.
type insertAnchor struct {
	file    *birdcfg.File
	offset  int
	before  string
	between string
	after   string
}

// edit turns the statements of one anchor into the single edit that writes them,
// so two statements at one offset never become two edits that meet there.
func (a insertAnchor) edit(statements []string) birdcfg.Edit {
	text := a.before + strings.Join(statements, a.between) + a.after
	return birdcfg.Edit{Span: editSpan(a.file.Source.Path, a.offset, a.offset), Text: text}
}

// insertPlan holds the statements one anchor writes, definitions first: BIRD binds
// the names of a filter body where the block stands, so a define read after it would
// not exist.
type insertPlan struct {
	definitions []string
	statements  []string
}

func (p *insertPlan) addDefinition(statement string) {
	p.definitions = append(p.definitions, statement)
}

func (p *insertPlan) addStatement(statement string) {
	p.statements = append(p.statements, statement)
}

func (p insertPlan) ordered() []string {
	return slices.Concat(p.definitions, p.statements)
}

func editSpan(path string, start, end int) birdcfg.Span {
	return birdcfg.Span{
		File:  path,
		Start: birdcfg.Position{Offset: start},
		End:   birdcfg.Position{Offset: end},
	}
}

// deleteStatement returns the edit that removes one statement.
func deleteStatement(ref blockRef) birdcfg.Edit {
	start, end := deleteSpan(ref.source(), ref.node.Span)
	return birdcfg.Edit{Span: editSpan(ref.file.Source.Path, start, end)}
}

// deleteSpan is the byte range that removing one statement takes. When nothing but
// blanks stands on the statement's first and last line, those lines and their line break
// go too, so deleting a block does not leave an empty line behind. A comment or another
// statement on either line is not part of this one, so those bytes stay: widening the
// range to whole lines would drop bytes the draft never asked about.
func deleteSpan(src string, span birdcfg.Span) (int, int) {
	start, end := span.Start.Offset, span.End.Offset
	lineStart, lineEnd := lineStartOffset(src, start), lineEndOffset(src, end)
	if strings.TrimSpace(src[lineStart:start]) != "" {
		return start, end
	}
	if strings.TrimSpace(src[end:lineEnd]) != "" {
		return start, skipLineBlanks(src, end)
	}
	if followsBlankLine(src, lineStart) {
		// The blank line that separated the statement from its neighbor would
		// otherwise double up where the statement stood.
		if blank, ok := blankLineAt(src, lineEnd); ok {
			lineEnd = blank
		}
	}
	return lineStart, lineEnd
}

// followsBlankLine reports whether the line in front of offset is empty, or offset
// is where the file starts.
func followsBlankLine(src string, offset int) bool {
	if offset == 0 {
		return true
	}
	return strings.TrimSpace(src[lineStartOffset(src, offset-1):offset]) == ""
}

// blankLineAt reports whether the line starting at offset is empty and where that
// line ends.
func blankLineAt(src string, offset int) (int, bool) {
	if offset >= len(src) {
		return offset, false
	}
	end := lineEndOffset(src, offset)
	return end, strings.TrimSpace(src[offset:end]) == ""
}

// bodyInsertAnchor returns where a statement goes inside a block: on the line of its
// closing brace, which keeps it clear of the bytes of any statement the same draft
// removes. A block whose closing brace shares a line with its statements takes the
// statement behind its last one, separated by a space.
func bodyInsertAnchor(ref blockRef) (insertAnchor, bool) {
	src := ref.source()
	closeAt := closingBraceOffset(src, ref.node)
	if closeAt < 0 {
		return insertAnchor{}, false
	}
	lineStart := lineStartOffset(src, closeAt)
	if strings.TrimSpace(src[lineStart:closeAt]) == "" {
		indent := statementIndent(ref, lineStart)
		return insertAnchor{file: ref.file, offset: lineStart, before: indent, between: "\n" + indent, after: "\n"}, true
	}
	last := lastBodyNode(ref.node)
	if last == nil {
		return insertAnchor{}, false
	}
	return insertAnchor{file: ref.file, offset: last.Span.End.Offset, before: " ", between: " "}, true
}

// statementIndent is the indentation a new statement of a block gets: the one the
// block's own statements use, or the closing brace's plus one level.
func statementIndent(ref blockRef, lineStart int) string {
	if last := lastBodyNode(ref.node); last != nil {
		return lineIndent(ref.source(), last.Span.Start.Offset)
	}
	return lineIndent(ref.source(), lineStart) + "  "
}

// bodyIndent is the indentation of a block's own statements, which a statement that
// spans several lines indents its continuation lines by.
func bodyIndent(ref blockRef) string {
	if last := lastBodyNode(ref.node); last != nil {
		return lineIndent(ref.source(), last.Span.Start.Offset)
	}
	closeAt := closingBraceOffset(ref.source(), ref.node)
	if closeAt < 0 {
		return ""
	}
	return statementIndent(ref, lineStartOffset(ref.source(), closeAt))
}

// beforeStatement is where a block goes in front of one top-level statement; two
// inserts that target the same statement share this anchor.
func beforeStatement(file *birdcfg.File, node *birdcfg.Node) insertAnchor {
	return insertAnchor{file: file, offset: node.Span.Start.Offset, between: "\n", after: "\n"}
}

// beforeFirstStatement is where a global statement goes when a file has nothing to
// append to: the start of its first statement, which leaves a leading comment block
// where it is.
func beforeFirstStatement(file *birdcfg.File) insertAnchor {
	if len(file.Nodes) == 0 {
		return insertAnchor{file: file, between: "\n", after: "\n"}
	}
	return beforeStatement(file, file.Nodes[0])
}

// beforeFirstBGPSession is the anchor in front of the first BGP protocol or template
// of a file, the latest point in front of the sessions a structured filter is named
// by. An earlier anchor would precede the route sources the filter reads: BIRD
// refuses a roa_check() on a table declared further down. A file without a BGP block
// yields no anchor.
func beforeFirstBGPSession(file *birdcfg.File) (insertAnchor, bool) {
	for _, node := range file.Nodes {
		if isBGPSessionBlock(node) {
			return beforeStatement(file, node), true
		}
	}
	return insertAnchor{}, false
}

func isBGPSessionBlock(node *birdcfg.Node) bool {
	if node.Kind != birdcfg.NodeProtocol && node.Kind != birdcfg.NodeTemplate {
		return false
	}
	words := statementWords(node)
	return len(words) >= 2 && words[1] == "bgp"
}

// renderConfigBlock renders a block at the top level of its file, in the two-space
// style the configs of the corpus use.
func renderConfigBlock(header string, lines []string) string {
	var out strings.Builder
	out.WriteString(header + " {\n")
	for _, line := range lines {
		out.WriteString("  " + line + "\n")
	}
	out.WriteString("}")
	return out.String()
}

// appendAtEnd returns the edit that appends blocks to the end of a file with one
// blank line between them. A file that already ends with a blank line keeps it,
// because the alternative would rewrite bytes the draft never asked about.
func appendAtEnd(file *birdcfg.File, blocks []string) birdcfg.Edit {
	src := file.Source.Text
	joined := strings.Join(blocks, "\n\n")
	if src == "" {
		return birdcfg.Edit{Span: editSpan(file.Source.Path, 0, 0), Text: joined + "\n"}
	}
	text := "\n" + joined
	if !strings.HasSuffix(src, "\n") {
		text = "\n" + text
	}
	return birdcfg.Edit{
		Span: editSpan(file.Source.Path, len(src), len(src)),
		Text: text + "\n",
	}
}

// carriesComment reports whether a span holds a comment. A comment inside a
// replaced span belongs to no statement of its own, so a rewrite would drop it
// instead of moving it; the updater refuses such a change rather than losing it.
func carriesComment(src string, span birdcfg.Span) bool {
	if span.Start.Offset < 0 || span.End.Offset > len(src) || span.End.Offset < span.Start.Offset {
		return false
	}
	text := src[span.Start.Offset:span.End.Offset]
	return strings.Contains(text, "#") || strings.Contains(text, "/*")
}

func lastBodyNode(node *birdcfg.Node) *birdcfg.Node {
	if len(node.Body) == 0 {
		return nil
	}
	return node.Body[len(node.Body)-1]
}

// closingBraceOffset is where the closing brace of a statement stands, or -1 when
// the statement does not end in one. It reads the statement's tokens instead of
// searching the bytes, because a brace inside a trailing comment or string would
// otherwise be taken for the real one and a new statement written into the comment.
func closingBraceOffset(src string, node *birdcfg.Node) int {
	start, end := node.Span.Start.Offset, node.Span.End.Offset
	if start < 0 || end > len(src) || end < start {
		return -1
	}
	tokens, _ := birdcfg.LexConfigText(node.Span.File, src[start:end])
	tokens = withoutTrailing(tokens, func(token birdcfg.Token) bool {
		return token.Kind == birdcfg.TokenEOF || isTerminator(token)
	})
	if len(tokens) == 0 {
		return -1
	}
	last := tokens[len(tokens)-1]
	if last.Kind != birdcfg.TokenPunctuation || last.Text != "}" {
		return -1
	}
	return start + last.Span.Start.Offset
}

func isTerminator(token birdcfg.Token) bool {
	return token.Kind == birdcfg.TokenPunctuation && token.Text == ";"
}

func withoutTrailing(tokens []birdcfg.Token, drop func(birdcfg.Token) bool) []birdcfg.Token {
	for len(tokens) > 0 && drop(tokens[len(tokens)-1]) {
		tokens = tokens[:len(tokens)-1]
	}
	return tokens
}

func lineStartOffset(src string, offset int) int {
	if at := strings.LastIndexByte(src[:offset], '\n'); at >= 0 {
		return at + 1
	}
	return 0
}

func lineEndOffset(src string, offset int) int {
	if at := strings.IndexByte(src[offset:], '\n'); at >= 0 {
		return offset + at + 1
	}
	return len(src)
}

// skipLineBlanks is where the first byte of the same line stands that is neither a
// space nor a tab, so what follows a removed statement takes its place instead of
// keeping the blank that separated the two.
func skipLineBlanks(src string, offset int) int {
	for offset < len(src) && (src[offset] == ' ' || src[offset] == '\t') {
		offset++
	}
	return offset
}

func lineIndent(src string, offset int) string {
	start := lineStartOffset(src, offset)
	end := start
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	return src[start:end]
}
