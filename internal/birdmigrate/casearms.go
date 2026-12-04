package birdmigrate

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// BIRD 2 read an unbraced arm's commands up to the next label; BIRD 3 rejects more
// than one without braces. An arm with one command stays as written.
func (p *planner) planCaseArms() {
	p.walk(func(file *birdcfg.File, node *birdcfg.Node) {
		if node.Kind != birdcfg.NodeCaseArm || node.Braced || len(node.Body) <= 1 {
			return
		}
		colon, ok := caseArmColon(node.Head)
		if !ok {
			p.report.addDiagnostic(node.Span,
				"migration: case arm has no closing colon; left unchanged")
			return
		}
		indent := lineIndent(file.Source.Text, node.Span.Start.Offset)
		p.addEdit(insertAt(file.Source.Path, colon.Span.End.Offset), " {")
		p.addEdit(insertAt(file.Source.Path, node.Span.End.Offset), "\n"+indent+"}")
		p.report.addChange(RuleCaseBraces, node.Span,
			fmt.Sprintf("brace case arm %s with %d commands", labelText(node.Head), len(node.Body)))
	})
}

func caseArmColon(head []birdcfg.Token) (birdcfg.Token, bool) {
	if len(head) == 0 {
		return birdcfg.Token{}, false
	}
	last := head[len(head)-1]
	return last, last.Text == ":"
}

func labelText(head []birdcfg.Token) string {
	if len(head) == 0 {
		return ""
	}
	label := strings.TrimSpace(strings.TrimSuffix(tokenText(head), ":"))
	if label == "" {
		return "else"
	}
	return label
}

func tokenText(tokens []birdcfg.Token) string {
	texts := make([]string, 0, len(tokens))
	for _, token := range tokens {
		texts = append(texts, token.Text)
	}
	return strings.Join(texts, " ")
}

// A prefix that is not pure indentation becomes spaces of the same width, so an
// insertion keeps the column.
func lineIndent(src string, offset int) string {
	if offset < 0 || offset > len(src) {
		return ""
	}
	start := strings.LastIndexByte(src[:offset], '\n') + 1
	prefix := src[start:offset]
	for i := 0; i < len(prefix); i++ {
		if prefix[i] != ' ' && prefix[i] != '\t' {
			return strings.Repeat(" ", len(prefix))
		}
	}
	return prefix
}
