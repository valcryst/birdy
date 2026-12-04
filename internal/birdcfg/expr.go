package birdcfg

// Expr is one filter expression. The interface is sealed: a consumer that
// switches on the concrete types never meets an unknown one.
//
// Nodes carry byte ranges instead of tokens, which lets a caller re-emit an
// unchanged expression from the source.
type Expr interface {
	ExprSpan() Span

	exprNode()
}

type exprBase struct {
	Span Span
}

func (e exprBase) ExprSpan() Span { return e.Span }

func (exprBase) exprNode() {}

// ExprLiteral covers numbers, strings, addresses, prefixes and prefix ranges.
type ExprLiteral struct {
	exprBase

	Kind TokenKind
	Text string
}

// ExprIdent is a route attribute, a variable, a define constant or an enum
// member such as RTS_STATIC.
type ExprIdent struct {
	exprBase

	Name string
}

// ExprMember is a postfix selector. BIRD's argument-less methods such as
// bgp_path.len are members here as well.
type ExprMember struct {
	exprBase

	Object Expr
	Name   string
}

type ExprCall struct {
	exprBase

	Callee Expr
	Args   []Expr
}

// ExprUnary is a prefix operator; BIRD's filter language has only logical not.
type ExprUnary struct {
	exprBase

	Op      string
	Operand Expr
}

// ExprBinary is an infix operator, assignments included: "preference = 100"
// arrives with Op "=".
type ExprBinary struct {
	exprBase

	Op    string
	Left  Expr
	Right Expr
}

// ExprGroup keeps the author's parentheses: they are source, not value.
type ExprGroup struct {
	exprBase

	Inner Expr
}

// ExprTuple is how BIRD writes pair, quad and community literals.
type ExprTuple struct {
	exprBase

	Items []Expr
}

type ExprSet struct {
	exprBase

	Items []Expr
}

// ExprCommunityKind stands for "unknown 0x4300": BIRD reads the name and the
// number as one element, so they stay one node.
type ExprCommunityKind struct {
	exprBase

	Name   string
	Number string
}
