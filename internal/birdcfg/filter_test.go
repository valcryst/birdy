package birdcfg_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// TestParseFilterBuildsExpressions pins precedence and associativity; the expected
// strings carry explicit parentheses, so a wrong tree cannot pass silently.
func TestParseFilterBuildsExpressions(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "assignment",
			body: "preference = 100;",
			want: "(preference = 100)",
		},
		{
			name: "comparison binds tighter than or",
			body: "if net = 0.0.0.0/0 || is_ownas_net4() then reject;",
			want: "((net = 0.0.0.0/0) || is_ownas_net4())",
		},
		{
			name: "and and or share one level",
			body: "if a > 1 || b > 2 && c > 3 then accept;",
			want: "(((a > 1) || (b > 2)) && (c > 3))",
		},
		{
			name: "multiplication binds tighter than addition",
			body: "if 1 + 2 * 3 = 7 then accept;",
			want: "((1 + (2 * 3)) = 7)",
		},
		{
			name: "grouping survives",
			body: "if ( net = 198.18.0.0/17 ) then accept;",
			want: "((net = 198.18.0.0/17))",
		},
		{
			name: "members and methods",
			body: "bgp_large_community.empty;",
			want: "bgp_large_community.empty",
		},
		{
			name: "method with a community literal",
			body: "bgp_ext_community.add((unknown 0x4300, 0, 2));",
			want: "bgp_ext_community.add(tuple(unknown 0x4300, 0, 2))",
		},
		{
			name: "call with three arguments",
			body: "roa_check(r4, net, bgp_path.last_nonaggregated);",
			want: "roa_check(r4, net, bgp_path.last_nonaggregated)",
		},
		{
			name: "prefix set with a prefix range",
			body: "if net ~ [ 198.51.100.0/24{24,25} ] then accept;",
			want: "(net ~ set(198.51.100.0/24{24,25}))",
		},
		{
			name: "unary not",
			body: "if !is_ownas_net4() then reject;",
			want: "!is_ownas_net4()",
		},
		{
			name: "reject with a reason",
			body: `reject "default route";`,
			want: `"default route"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command := parseSingleCommand(t, tt.body)
			if got := exprShape(command.Expr); got != tt.want {
				t.Errorf("expression = %s, want %s", got, tt.want)
			}
		})
	}
}

// TestParseFilterRefusesAChainedComparison guards the non-associative level: BIRD
// reads "1 < 2 = true" as a syntax error.
func TestParseFilterRefusesAChainedComparison(t *testing.T) {
	_, diags := birdcfg.ParseFile("bird.conf", "filter f { if 1 < 2 = true then accept; }\n")
	want := []string{`bird.conf:1:21: syntax error: expected "then", found "="`}
	if got := diagnosticText(diags); !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}

// TestParseFilterBindsCaseArms covers both case forms: an arm in braces, which BIRD 3
// requires, and an arm holding several commands without them, which only BIRD 2
// accepted and which the migration has to find.
func TestParseFilterBindsCaseArms(t *testing.T) {
	src := "function f() -> bool {\n" +
		"  case roa_check(r4, net, bgp_path.last_nonaggregated) {\n" +
		"    ROA_VALID: {\n" +
		"      return false;\n" +
		"    }\n" +
		"    ROA_INVALID:\n" +
		"      bgp_ext_community.add((unknown 0x4300, 0, 2));\n" +
		"      return true;\n" +
		"    else:\n" +
		"      return false;\n" +
		"  }\n" +
		"}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}

	function := file.Nodes[0]
	if got, want := function.Kind, birdcfg.NodeFunction; got != want {
		t.Fatalf("kind = %v, want %v", got, want)
	}
	block := function.Body[0]
	if got, want := block.Kind, birdcfg.NodeCase; got != want {
		t.Fatalf("kind = %v, want %v", got, want)
	}
	if got, want := exprShape(block.Expr), "roa_check(r4, net, bgp_path.last_nonaggregated)"; got != want {
		t.Errorf("case subject = %s, want %s", got, want)
	}
	if got, want := len(block.Body), 3; got != want {
		t.Fatalf("case has %d arms, want %d", got, want)
	}

	arms := block.Body
	wantLabels := []string{"ROA_VALID :", "ROA_INVALID :", "else :"}
	wantBraced := []bool{true, false, false}
	wantCommands := []int{1, 2, 1}
	wantReturns := []string{"false", "true", "false"}
	for i, arm := range arms {
		if got := arm.Kind; got != birdcfg.NodeCaseArm {
			t.Errorf("arm %d kind = %v, want NodeCaseArm", i, got)
		}
		if got := headText(arm); got != wantLabels[i] {
			t.Errorf("arm %d label = %q, want %q", i, got, wantLabels[i])
		}
		if got := arm.Braced; got != wantBraced[i] {
			t.Errorf("arm %d braced = %v, want %v", i, got, wantBraced[i])
		}
		if got := len(arm.Body); got != wantCommands[i] {
			t.Fatalf("arm %d has %d commands, want %d", i, got, wantCommands[i])
		}
		ret := arm.Body[len(arm.Body)-1]
		if got, want := ret.Kind, birdcfg.NodeReturn; got != want {
			t.Errorf("arm %d ends with kind %v, want %v", i, got, want)
		}
		if got := exprShape(ret.Expr); got != wantReturns[i] {
			t.Errorf("arm %d returns %s, want %s", i, got, wantReturns[i])
		}
	}

	// The arm span has to cover the arm alone: the writer re-emits unchanged arms
	// from their source range.
	unbraced := sliceSource(src, arms[1].Span)
	if got, want := strings.TrimSpace(unbraced), "ROA_INVALID:\n      bgp_ext_community.add((unknown 0x4300, 0, 2));\n      return true;"; got != want {
		t.Errorf("unbraced arm slice = %q, want %q", got, want)
	}
}

// TestParseFilterBindsElse covers where BIRD puts an else: on the nearest open if,
// even when the then-branch is a single command closed by ';'. The last case is the
// shape where the else takes one command and the following commands stay siblings.
func TestParseFilterBindsElse(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantElse int
		wantRest int
	}{
		{
			name:     "after a single command",
			body:     "if source = RTS_STATIC then reject; else accept;",
			wantElse: 1,
		},
		{
			name:     "after a block",
			body:     "if source = RTS_STATIC then { reject; } else { accept; }",
			wantElse: 1,
		},
		{
			name:     "following commands stay siblings",
			body:     "if is_v4_rpki_invalid() then reject; else preference = 100; accept;",
			wantElse: 1,
			wantRest: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			commands := parseCommands(t, tt.body)
			if len(commands) == 0 {
				t.Fatal("no command parsed")
			}
			if got, want := commands[0].Kind, birdcfg.NodeIf; got != want {
				t.Fatalf("kind = %v, want %v", got, want)
			}
			if got := len(commands[0].Else); got != tt.wantElse {
				t.Errorf("else commands = %d, want %d", got, tt.wantElse)
			}
			if got, want := len(commands)-1, tt.wantRest; got != want {
				t.Errorf("%d commands follow the if, want %d", got, want)
			}
		})
	}
}

func TestParseFilterBindsNestedElseToTheInnerIf(t *testing.T) {
	commands := parseCommands(t, "if a then if b then accept; else reject;")
	if got, want := len(commands), 1; got != want {
		t.Fatalf("commands = %d, want %d", got, want)
	}
	outer := commands[0]
	if len(outer.Else) != 0 {
		t.Errorf("the outer if has %d else commands, want 0", len(outer.Else))
	}
	if got, want := len(outer.Body), 1; got != want {
		t.Fatalf("then-branch = %d commands, want %d", got, want)
	}
	if got, want := len(outer.Body[0].Else), 1; got != want {
		t.Errorf("the inner if has %d else commands, want %d", got, want)
	}
}

func parseCommands(t *testing.T, body string) []*birdcfg.Node {
	t.Helper()
	src := "filter f {\n" + body + "\n}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile(%q) reported %v", body, diags)
	}
	if len(file.Nodes) != 1 || file.Nodes[0].Kind != birdcfg.NodeFilter {
		t.Fatalf("ParseFile(%q) did not produce one filter", body)
	}
	return file.Nodes[0].Body
}

func parseSingleCommand(t *testing.T, body string) *birdcfg.Node {
	t.Helper()
	commands := parseCommands(t, body)
	if len(commands) != 1 {
		t.Fatalf("ParseFile(%q) produced %d commands, want 1", body, len(commands))
	}
	return commands[0]
}

func tokenText(tokens []birdcfg.Token) string {
	texts := make([]string, 0, len(tokens))
	for _, token := range tokens {
		texts = append(texts, token.Text)
	}
	return strings.Join(texts, " ")
}

func diagnosticText(diags []birdcfg.Diagnostic) []string {
	out := make([]string, 0, len(diags))
	for _, diag := range diags {
		out = append(out, diag.String())
	}
	return out
}

// exprShape parenthesizes every operator, so a precedence error cannot hide.
func exprShape(expr birdcfg.Expr) string {
	switch e := expr.(type) {
	case nil:
		return "<none>"
	case *birdcfg.ExprLiteral:
		return e.Text
	case *birdcfg.ExprIdent:
		return e.Name
	case *birdcfg.ExprMember:
		return exprShape(e.Object) + "." + e.Name
	case *birdcfg.ExprCall:
		return exprShape(e.Callee) + "(" + strings.Join(exprShapes(e.Args), ", ") + ")"
	case *birdcfg.ExprUnary:
		return e.Op + exprShape(e.Operand)
	case *birdcfg.ExprBinary:
		return "(" + exprShape(e.Left) + " " + e.Op + " " + exprShape(e.Right) + ")"
	case *birdcfg.ExprGroup:
		return "(" + exprShape(e.Inner) + ")"
	case *birdcfg.ExprTuple:
		return "tuple(" + strings.Join(exprShapes(e.Items), ", ") + ")"
	case *birdcfg.ExprSet:
		return "set(" + strings.Join(exprShapes(e.Items), ", ") + ")"
	case *birdcfg.ExprCommunityKind:
		return e.Name + " " + e.Number
	}
	return "<unknown>"
}

func exprShapes(exprs []birdcfg.Expr) []string {
	out := make([]string, 0, len(exprs))
	for _, expr := range exprs {
		out = append(out, exprShape(expr))
	}
	return out
}
