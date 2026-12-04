package birdcfg

func (p *configParser) parseFilterCommand() *Node {
	switch p.peek().Text {
	case "if":
		return p.parseFilterIf()
	case "case":
		return p.parseFilterCase()
	case "return":
		return p.parseFilterReturn()
	case "accept", "reject":
		return p.parseFilterExit()
	case "error", "print", "printn", "for":
		return p.parseWordStatement(blockContext{kind: kindFilter})
	}
	if isSymbol(p.peek(), "{") {
		return p.parseBracedCommand()
	}
	return p.parseExpressionCommand()
}

func (p *configParser) parseExpressionCommand() *Node {
	node := p.newNode(NodeStatement, p.peek())
	node.Expr = p.parseExpr(0)
	if node.Expr == nil {
		p.skipToCommandEnd()
		return p.finishNode(node)
	}
	return p.endCommand(node)
}

func (p *configParser) parseBracedCommand() *Node {
	open := p.next()
	node := p.newNode(NodeBlock, open)
	node.Braced = true
	node.Body, _ = p.parseBlock(open.Span, blockContext{kind: kindFilter})
	return p.finishNode(node)
}

// Both take an optional explanation that BIRD shows in the log and in birdc.
func (p *configParser) parseFilterExit() *Node {
	keyword := p.next()
	node := p.newNode(NodeStatement, keyword)
	node.Head = []Token{keyword}
	if !atCommandEnd(p.peek()) {
		node.Expr = p.parseExpr(0)
	}
	return p.endCommand(node)
}

func (p *configParser) parseFilterReturn() *Node {
	keyword := p.next()
	node := p.newNode(NodeReturn, keyword)
	node.Head = []Token{keyword}
	if !atCommandEnd(p.peek()) {
		node.Expr = p.parseExpr(0)
	}
	return p.endCommand(node)
}

// The branches are parsed by recursion, which binds an `else` to the nearest open
// `if`, the way BIRD reads it.
func (p *configParser) parseFilterIf() *Node {
	keyword := p.next()
	node := p.newNode(NodeIf, keyword)
	node.Head = []Token{keyword}
	node.Expr = p.parseExpr(0)
	if !p.acceptWord("then") {
		p.report(p.peek().Span, `syntax error: expected "then", found `+describeToken(p.peek()))
		p.skipToCommandEnd()
		return p.finishNode(node)
	}
	node.Body, node.Braced = p.parseBranch()
	if p.peek().Text == "else" {
		p.next()
		node.Else, node.ElseBraced = p.parseBranch()
	}
	return p.finishNode(node)
}

func (p *configParser) parseBranch() ([]*Node, bool) {
	if isSymbol(p.peek(), "{") {
		open := p.next()
		nodes, _ := p.parseBlock(open.Span, blockContext{kind: kindFilter})
		return nodes, true
	}
	if atCommandEnd(p.peek()) {
		p.report(p.peek().Span, `syntax error: expected a command, found `+describeToken(p.peek()))
		return nil, false
	}
	return []*Node{p.parseFilterCommand()}, false
}

func (p *configParser) parseFilterCase() *Node {
	keyword := p.next()
	node := p.newNode(NodeCase, keyword)
	node.Head = []Token{keyword}
	node.Braced = true
	node.Expr = p.parseExpr(0)
	if _, ok := p.expectSymbol("{", "after a case expression"); !ok {
		p.skipToCommandEnd()
		return p.finishNode(node)
	}
	node.Body = p.parseCaseArms()
	return p.finishNode(node)
}

func (p *configParser) parseCaseArms() []*Node {
	var arms []*Node
	for {
		t := p.peek()
		switch {
		case isSymbol(t, "}"):
			p.next()
			return arms
		case t.Kind == TokenEOF:
			p.report(t.Span, `syntax error: unclosed block: expected "}", found end of file`)
			return arms
		case isSymbol(t, ";"):
			p.report(t.Span, `syntax error: unexpected ";"`)
			p.next()
		case p.atCaseArmLabel():
			arms = append(arms, p.parseCaseArm())
		default:
			p.report(t.Span, `syntax error: expected a case label, found `+describeToken(t))
			p.skipToCommandEnd()
		}
	}
}

func (p *configParser) parseCaseArm() *Node {
	first := p.peek()
	arm := p.newNode(NodeCaseArm, first)
	labelStart := p.index
	if first.Text == "else" {
		p.next()
	} else {
		arm.Expr = p.parseExpr(0)
	}
	if _, ok := p.expectSymbol(":", "after a case label"); !ok {
		p.skipToCommandEnd()
		return p.finishNode(arm)
	}
	arm.Head = append([]Token(nil), p.tokens[labelStart:p.index]...)
	arm.Body, arm.Braced = p.parseCaseArmBody()
	return p.finishNode(arm)
}

// BIRD 3 needs braces as soon as an arm holds several commands; BIRD 2 read them
// until the next label, so an unbraced arm ends at the label or at the closing brace.
func (p *configParser) parseCaseArmBody() ([]*Node, bool) {
	if isSymbol(p.peek(), "{") {
		open := p.next()
		nodes, _ := p.parseBlock(open.Span, blockContext{kind: kindFilter})
		return nodes, true
	}
	return p.parseStatementList(listToCaseLabel, blockContext{kind: kindFilter}), false
}

// A filter command has no colon of its own outside a nested block, whose ';', '{'
// or '}' ends the scan first.
func (p *configParser) atCaseArmLabel() bool {
	if p.peek().Text == "else" {
		return isSymbol(p.peekAt(1), ":")
	}
	depth := 0
	for i := 0; ; i++ {
		t := p.peekAt(i)
		switch {
		case t.Kind == TokenEOF:
			return false
		case isSymbol(t, "(") || isSymbol(t, "["):
			depth++
		case isSymbol(t, ")") || isSymbol(t, "]"):
			depth--
		case depth > 0:
		case isSymbol(t, ":"):
			return true
		case isSymbol(t, ";") || isSymbol(t, "{") || isSymbol(t, "}"):
			return false
		}
	}
}

// A missing ';' is reported once and the parser skips to the next command, so one
// broken command does not swallow the rest of the body.
func (p *configParser) endCommand(node *Node) *Node {
	if !p.acceptSymbol(";") {
		p.report(p.peek().Span, `syntax error: expected ";", found `+describeToken(p.peek()))
		p.skipToCommandEnd()
	}
	return p.finishNode(node)
}

func atCommandEnd(t Token) bool {
	return t.Kind == TokenEOF || isSymbol(t, ";") || isSymbol(t, "}")
}
