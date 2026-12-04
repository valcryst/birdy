package birdmigrate

import (
	"fmt"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// Only functions whose returns are all provably bool get the type BIRD 3 would
// otherwise infer: a differing inferred type would be a silent semantic change.
func (p *planner) planFunctions() {
	p.walk(func(file *birdcfg.File, node *birdcfg.Node) {
		if node.Kind != birdcfg.NodeFunction {
			return
		}
		p.planFunction(file, node)
	})
}

func (p *planner) planFunction(file *birdcfg.File, function *birdcfg.Node) {
	close, ok := functionHeaderEnd(function.Head)
	if !ok {
		return
	}
	switch classifyReturns(function.Body) {
	case returnsBool:
		p.addEdit(insertAt(file.Source.Path, close.Span.End.Offset), " -> bool")
		p.report.addChange(RuleFunctionResult, function.Span,
			fmt.Sprintf("add -> bool to function %s", nodeName(function)))
	case returnsOther:
		p.report.addDiagnostic(function.Span,
			fmt.Sprintf("migration: function %s has no return type and a return value that is not provably bool; left unchanged",
				nodeName(function)))
	}
}

type returnKind uint8

const (
	returnsNone returnKind = iota
	returnsVoid
	returnsBool
	returnsOther
)

// An already typed function is left alone even when its type is not bool.
func functionHeaderEnd(head []birdcfg.Token) (birdcfg.Token, bool) {
	if len(head) < 3 {
		return birdcfg.Token{}, false
	}
	for _, token := range head {
		if token.Text == "->" {
			return birdcfg.Token{}, false
		}
	}
	depth := 0
	for _, token := range head[2:] {
		switch token.Text {
		case "(":
			depth++
		case ")":
			if depth == 0 {
				return birdcfg.Token{}, false
			}
			depth--
			if depth == 0 {
				return token, true
			}
		}
	}
	return birdcfg.Token{}, false
}

func classifyReturns(nodes []*birdcfg.Node) returnKind {
	returns := collectReturns(nodes, nil)
	if len(returns) == 0 {
		return returnsNone
	}
	allBare := true
	allBool := true
	for _, ret := range returns {
		if ret.Expr == nil {
			allBool = false
			continue
		}
		allBare = false
		if !isBoolExpr(ret.Expr) {
			allBool = false
		}
	}
	switch {
	case allBare:
		return returnsVoid
	case allBool:
		return returnsBool
	}
	return returnsOther
}

func collectReturns(nodes []*birdcfg.Node, returns []*birdcfg.Node) []*birdcfg.Node {
	for _, node := range nodes {
		if node.Kind == birdcfg.NodeReturn {
			returns = append(returns, node)
		}
		returns = collectReturns(node.Body, returns)
		returns = collectReturns(node.Else, returns)
	}
	return returns
}

// Calls are excluded: roa_check and aspa_check return an enum, and a user function
// needs its own header to be classified.
func isBoolExpr(expr birdcfg.Expr) bool {
	switch e := expr.(type) {
	case *birdcfg.ExprIdent:
		return e.Name == "true" || e.Name == "false"
	case *birdcfg.ExprUnary:
		return e.Op == "!"
	case *birdcfg.ExprBinary:
		return isComparison(e.Op) || e.Op == "&&" || e.Op == "||"
	case *birdcfg.ExprGroup:
		return isBoolExpr(e.Inner)
	}
	return false
}

func isComparison(op string) bool {
	switch op {
	case "=", "!=", "<", "<=", ">", ">=", "~", "!~":
		return true
	}
	return false
}

func nodeName(node *birdcfg.Node) string {
	if len(node.Head) > 1 {
		return node.Head[1].Text
	}
	return node.Head[0].Text
}
