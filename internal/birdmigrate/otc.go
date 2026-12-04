package birdmigrate

import (
	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// The rename is only safe when otc names nothing else in the config: a define,
// function, argument, local variable or for iterator could turn an identifier into
// something the attribute is not, so any such occurrence stops the whole rename.
func (p *planner) planOTCAttribute() {
	if span, shadowed := p.otcShadowingSpan(); shadowed {
		p.report.addDiagnostic(span,
			"migration: otc is also declared or used outside a route attribute; attribute rename skipped")
		return
	}
	p.walk(func(_ *birdcfg.File, node *birdcfg.Node) {
		if node.Kind == birdcfg.NodeCaseArm {
			return // a case label is a constant, not a route attribute
		}
		p.renameOTCExpr(node.Expr)
	})
}

// The AST keeps non-expression names in Head or Values, while a route attribute in a
// filter command lives only in Expr.
func (p *planner) otcShadowingSpan() (birdcfg.Span, bool) {
	var found birdcfg.Span
	shadowed := false
	p.walk(func(_ *birdcfg.File, node *birdcfg.Node) {
		if shadowed {
			return
		}
		for _, tokens := range [][]birdcfg.Token{node.Head, node.Values} {
			for _, token := range tokens {
				if token.Text == "otc" {
					found, shadowed = token.Span, true
					return
				}
			}
		}
	})
	return found, shadowed
}

func (p *planner) renameOTCExpr(expr birdcfg.Expr) {
	switch e := expr.(type) {
	case *birdcfg.ExprIdent:
		if e.Name != "otc" {
			return
		}
		p.addEdit(e.ExprSpan(), "bgp_otc")
		p.report.addChange(RuleAttributeRename, e.ExprSpan(), "rename otc to bgp_otc")
	case *birdcfg.ExprMember:
		p.renameOTCExpr(e.Object)
	case *birdcfg.ExprCall:
		// The callee is a function name, not the route attribute; a function
		// named otc was already refused by the shadowing scan.
		for _, arg := range e.Args {
			p.renameOTCExpr(arg)
		}
	case *birdcfg.ExprUnary:
		p.renameOTCExpr(e.Operand)
	case *birdcfg.ExprBinary:
		p.renameOTCExpr(e.Left)
		p.renameOTCExpr(e.Right)
	case *birdcfg.ExprGroup:
		p.renameOTCExpr(e.Inner)
	case *birdcfg.ExprTuple:
		for _, item := range e.Items {
			p.renameOTCExpr(item)
		}
	case *birdcfg.ExprSet:
		for _, item := range e.Items {
			p.renameOTCExpr(item)
		}
	}
}
