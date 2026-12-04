package birdcfg

import (
	"cmp"
	"slices"
	"strconv"
)

// ParseFile never returns nil: a broken file still yields the statements the parser
// could read, so one run shows the whole damage instead of only the first error.
func ParseFile(path, src string) (*File, []Diagnostic) {
	tokens, diags := LexConfigText(path, src)
	p := &configParser{path: path, tokens: tokens}
	nodes := p.parseStatementList(listToFileEnd, blockContext{kind: kindGlobal})
	diags = append(diags, p.diagnostics...)
	slices.SortStableFunc(diags, func(a, b Diagnostic) int {
		return cmp.Compare(a.Span.Start.Offset, b.Span.Start.Offset)
	})
	return &File{Source: &SourceFile{Path: path, Text: src}, Nodes: nodes}, diags
}

// tokens always ends with an EOF token and the parser never steps past it, so peek
// and next need no bounds check.
type configParser struct {
	path        string
	tokens      []Token
	index       int
	diagnostics []Diagnostic
}

type listEnd uint8

const (
	listToBlockEnd listEnd = iota + 1

	listToFileEnd

	// BIRD 2 allowed an arm to hold several commands without braces, so the arm's
	// end is its label, not a brace.
	listToCaseLabel
)

func (p *configParser) peek() Token { return p.tokens[p.index] }

// Past the end it keeps answering with the EOF token, so callers never index out
// of the stream.
func (p *configParser) peekAt(n int) Token {
	if p.index+n >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.index+n]
}

func (p *configParser) next() Token {
	t := p.tokens[p.index]
	if t.Kind != TokenEOF {
		p.index++
	}
	return t
}

func (p *configParser) lastEnd() Position {
	if p.index == 0 {
		return Position{}
	}
	return p.tokens[p.index-1].Span.End
}

func (p *configParser) report(span Span, message string) {
	p.diagnostics = append(p.diagnostics, Diagnostic{Span: span, Message: message})
}

// Leading holds the bytes before the first token, which Head cannot when the
// statement turns out to be an expression.
func (p *configParser) newNode(kind NodeKind, first Token) *Node {
	return &Node{Kind: kind, Span: Span{File: p.path, Start: first.Span.Start}, Leading: first.Leading}
}

func (p *configParser) finishNode(node *Node) *Node {
	node.Span.End = p.lastEnd()
	return node
}

func (p *configParser) parseStatementList(end listEnd, ctx blockContext) []*Node {
	var nodes []*Node
	for {
		t := p.peek()
		switch {
		case t.Kind == TokenEOF:
			return nodes
		case end == listToCaseLabel && p.atCaseArmLabel():
			return nodes
		case t.Kind == TokenInvalid:
			p.next() // the lexer already reported this byte
		case isSymbol(t, "}"):
			if end != listToFileEnd {
				return nodes
			}
			p.report(t.Span, `syntax error: unexpected "}"`)
			p.next()
		case isSymbol(t, ";"):
			// BIRD reads a stray ';' between top-level entries as an empty
			// entry; inside a block a command needs its own statement.
			if end != listToFileEnd {
				p.report(t.Span, `syntax error: unexpected ";"`)
			}
			p.next()
		default:
			if node := p.parseStatement(ctx); node != nil {
				nodes = append(nodes, node)
			}
		}
	}
}

// Filter bodies hold commands, so they may carry expressions; every other block
// holds option statements.
func (p *configParser) parseStatement(ctx blockContext) *Node {
	if ctx.kind == kindFilter {
		return p.parseFilterCommand()
	}
	return p.parseWordStatement(ctx)
}

// BIRD binds an `else` to the enclosing `if` even when the then-branch is a simple
// statement closed by ';', so an if chain stays one statement here as well.
func (p *configParser) parseWordStatement(ctx blockContext) *Node {
	node := p.newNode(NodeStatement, p.peek())
	head := make([]Token, 0, 8)
	var body []*Node
	sawBlock := false
	for {
		t := p.peek()
		switch {
		case t.Kind == TokenInvalid:
			p.next()
			continue
		case isSymbol(t, "{"):
			p.next()
			nodes, closed := p.parseBlock(t.Span, childContext(ctx, head))
			body = nodes
			sawBlock = true
			if !closed {
				return p.finishStatement(node, head, body, sawBlock, ctx)
			}
			if next := p.peek(); isSymbol(next, ";") {
				p.next()
			}
		case isSymbol(t, ";"):
			p.next()
		case t.Kind == TokenEOF || isSymbol(t, "}"):
			p.reportMissingTerminator(head, sawBlock, ctx, t)
			return p.finishStatement(node, head, body, sawBlock, ctx)
		default:
			head = append(head, p.next())
			sawBlock = false
			continue
		}
		if !p.continuesIfChain(head) {
			return p.finishStatement(node, head, body, sawBlock, ctx)
		}
	}
}

func (p *configParser) finishStatement(node *Node, head []Token, body []*Node, sawBlock bool, ctx blockContext) *Node {
	if len(head) == 0 && !sawBlock {
		return nil
	}
	node.Body = body
	node.Braced = sawBlock
	shape := NodeStatement
	if sawBlock {
		shape = NodeBlock
	}
	node.Kind = classifyNodeKind(shape, head)
	node.Head = head
	p.finishNode(node)
	if len(head) == 0 {
		return node
	}
	p.splitOptionKey(node, ctx)
	p.checkIncludeShape(node)
	return node
}

// The opening brace is already consumed.
func (p *configParser) parseBlock(open Span, ctx blockContext) (nodes []*Node, closed bool) {
	if ctx.kind == kindCommaList {
		return p.parseCommaListBlock(open)
	}
	nodes = p.parseStatementList(listToBlockEnd, ctx)
	symbol := p.peek()
	if !isSymbol(symbol, "}") {
		p.report(open, `syntax error: unclosed block: expected "}", found `+describeToken(symbol))
		return nodes, false
	}
	p.next()
	return nodes, true
}

// A cli block is the one place where BIRD 2 accepted the last command without its ';'.
func (p *configParser) reportMissingTerminator(head []Token, sawBlock bool, ctx blockContext, at Token) {
	if len(head) == 0 || sawBlock || ctx.kind == kindCLI {
		return
	}
	p.report(at.Span, `syntax error: expected ";", found `+describeToken(at))
}

// Only an if continues across a terminator: the `else:` of a case arm starts a
// statement of its own.
func (p *configParser) continuesIfChain(head []Token) bool {
	if len(head) == 0 || head[0].Text != "if" {
		return false
	}
	return p.peek().Text == "else"
}

// Those items are separated by commas and have no terminator, so they cannot be
// statements; they become one child statement that keeps their tokens.
func (p *configParser) parseCommaListBlock(open Span) ([]*Node, bool) {
	var items []Token
	for {
		t := p.peek()
		switch {
		case t.Kind == TokenInvalid:
			p.next()
		case isSymbol(t, "}"):
			p.next()
			return p.mergeListItems(items), true
		case t.Kind == TokenEOF:
			p.report(open, `syntax error: unclosed block: expected "}", found `+describeToken(t))
			return p.mergeListItems(items), false
		default:
			items = append(items, p.next())
		}
	}
}

func (p *configParser) mergeListItems(items []Token) []*Node {
	if len(items) == 0 {
		return nil
	}
	node := &Node{
		Kind:    NodeStatement,
		Head:    items,
		Span:    Span{File: p.path, Start: items[0].Span.Start, End: items[len(items)-1].Span.End},
		Leading: items[0].Leading,
	}
	return []*Node{node}
}

// BIRD's log mask, debug and mrtdump blocks are the only ones; every other block is
// a statement list.
func takesCommaListBlock(head []Token) bool {
	switch firstTokenText(head) {
	case "log", "debug", "mrtdump":
		return true
	}
	return false
}

func classifyNodeKind(base NodeKind, head []Token) NodeKind {
	switch firstTokenText(head) {
	case "protocol":
		return NodeProtocol
	case "template":
		return NodeTemplate
	case "filter":
		return NodeFilter
	case "function":
		return NodeFunction
	case "cli":
		return NodeCLI
	case "log":
		return NodeLog
	}
	return declarationKind(base, head)
}

func declarationKind(base NodeKind, head []Token) NodeKind {
	switch firstTokenText(head) {
	case "define":
		return NodeDefine
	case "table":
		return NodeTable
	case "router":
		if secondTokenIs(head, "id") {
			return NodeRouterID
		}
	case "include":
		if len(head) == 2 && head[1].Kind == TokenString {
			return NodeInclude
		}
	case "ipv4", "ipv6", "roa4", "roa6":
		if secondTokenIs(head, "table") {
			return NodeTable
		}
	}
	return base
}

func secondTokenIs(head []Token, word string) bool {
	return len(head) > 1 && head[1].Text == word
}

// A typo in an include path must not become an unknown top-level statement.
func (p *configParser) checkIncludeShape(node *Node) {
	if firstTokenText(node.Head) != "include" || node.Kind == NodeInclude {
		return
	}
	p.report(node.Span, "syntax error: include expects a quoted path")
}

func (p *configParser) expectSymbol(symbol, expectation string) (Span, bool) {
	t := p.peek()
	if isSymbol(t, symbol) {
		return p.next().Span, true
	}
	p.report(t.Span, `syntax error: expected "`+symbol+`" `+expectation+`, found `+describeToken(t))
	return t.Span, false
}

func (p *configParser) expectName(expectation string) Token {
	t := p.peek()
	if t.Kind == TokenIdentifier || t.Kind == TokenKeyword {
		return p.next()
	}
	p.report(t.Span, "syntax error: expected a name "+expectation+", found "+describeToken(t))
	return Token{Kind: TokenEOF, Span: t.Span}
}

func (p *configParser) acceptSymbol(symbol string) bool {
	if !isSymbol(p.peek(), symbol) {
		return false
	}
	p.next()
	return true
}

// Keywords, identifiers and operators all count, because BIRD reserves few words and
// reads the rest by position.
func (p *configParser) acceptWord(word string) bool {
	if p.peek().Text != word {
		return false
	}
	p.next()
	return true
}

// It stops before '}' so the enclosing block still sees its brace.
func (p *configParser) skipToCommandEnd() {
	for {
		t := p.peek()
		switch {
		case t.Kind == TokenEOF, isSymbol(t, "}"):
			return
		case isSymbol(t, ";"):
			p.next()
			return
		default:
			p.next()
		}
	}
}

// The wording follows BIRD's own error messages, which is what a config author compares against.
func describeToken(t Token) string {
	if t.Kind == TokenEOF {
		return "end of file"
	}
	return strconv.Quote(t.Text)
}

func isSymbol(t Token, symbol string) bool {
	return (t.Kind == TokenPunctuation || t.Kind == TokenOperator) && t.Text == symbol
}

func firstTokenText(head []Token) string {
	if len(head) == 0 {
		return ""
	}
	return head[0].Text
}
