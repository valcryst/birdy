package birdmigrate_test

import (
	"slices"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdmigrate"
)

const productionStaticSource = `function is_v4_rpki_invalid () {
  case roa_check(r4, net, bgp_path.last_nonaggregated) {
    ROA_VALID:
      bgp_ext_community.add((unknown 0x4300, 0, 0));
      return false;
    ROA_INVALID:
      return true;
    else:
      # no covering ROA
      bgp_ext_community.add((unknown 0x4300, 0, 1));
      return false;
  }
}

function already_typed() -> bool {
  return true;
}
`

const productionStaticWant = `function is_v4_rpki_invalid () -> bool {
  case roa_check(r4, net, bgp_path.last_nonaggregated) {
    ROA_VALID: {
      bgp_ext_community.add((unknown 0x4300, 0, 0));
      return false;
    }
    ROA_INVALID:
      return true;
    else: {
      # no covering ROA
      bgp_ext_community.add((unknown 0x4300, 0, 1));
      return false;
    }
  }
}

function already_typed() -> bool {
  return true;
}
`

// TestMigrateProductionStaticSyntax covers the exact shape of the production static
// file: untyped bool functions, multi-command case arms without braces, and one
// single-command arm that must stay unbraced.
func TestMigrateProductionStaticSyntax(t *testing.T) {
	result, got := migrateSource(t, productionStaticSource)
	if got != productionStaticWant {
		t.Errorf("migrated config = %q, want %q", got, productionStaticWant)
	}
	wantRules := []birdmigrate.Rule{
		birdmigrate.RuleFunctionResult,
		birdmigrate.RuleCaseBraces,
		birdmigrate.RuleCaseBraces,
	}
	if rules := changeRules(result.Report); !slices.Equal(rules, wantRules) {
		t.Errorf("rules = %v, want %v", rules, wantRules)
	}
	assertCandidateParses(t, result)
}

type authenticationCase struct {
	name        string
	src         string
	want        string
	wantRule    birdmigrate.Rule
	wantDiag    string
	wantNoDiags bool
}

var authenticationCases = []authenticationCase{
	{
		name: "direct password gets md5",
		src: `protocol bgp p {
  neighbor 192.0.2.1 as 65001;
  password "secret";
}
`,
		want: `protocol bgp p {
  neighbor 192.0.2.1 as 65001;
  authentication md5;
  password "secret";
}
`,
		wantRule: birdmigrate.RuleAuthentication,
	},
	{
		name: "template password gets md5 for its children",
		src: `template bgp transit {
  password "secret";
}
protocol bgp p from transit {
  neighbor 192.0.2.1 as 65001;
}
`,
		want: `template bgp transit {
  authentication md5;
  password "secret";
}
protocol bgp p from transit {
  neighbor 192.0.2.1 as 65001;
}
`,
		wantRule: birdmigrate.RuleAuthentication,
	},
	{
		name: "inherited md5 needs no second option",
		src: `template bgp transit {
  authentication md5;
  password "secret";
}
protocol bgp p from transit {
  neighbor 192.0.2.1 as 65001;
  password "other";
}
`,
		wantNoDiags: true,
	},
	{
		name: "inherited none is not overridden",
		src: `template bgp transit {
  authentication none;
}
protocol bgp p from transit {
  neighbor 192.0.2.1 as 65001;
  password "secret";
}
`,
		wantDiag: "inherits authentication none",
	},
	{
		name: "explicit none is not overridden",
		src: `protocol bgp p {
  neighbor 192.0.2.1 as 65001;
  authentication none;
  password "secret";
}
`,
		wantDiag: "sets authentication none",
	},
}

func TestMigrateAuthentication(t *testing.T) {
	for _, tt := range authenticationCases {
		t.Run(tt.name, func(t *testing.T) {
			result, got := migrateSource(t, tt.src)
			want := tt.want
			if want == "" {
				want = tt.src
			}
			if got != want {
				t.Errorf("migrated config = %q, want %q", got, want)
			}
			if tt.wantRule != "" {
				if rules := changeRules(result.Report); !slices.Equal(rules, []birdmigrate.Rule{tt.wantRule}) {
					t.Errorf("rules = %v, want %v", rules, []birdmigrate.Rule{tt.wantRule})
				}
			}
			if tt.wantDiag != "" {
				assertDiagnosticContains(t, result.Report, tt.wantDiag)
			}
			if tt.wantNoDiags && len(result.Report.Diagnostics) != 0 {
				t.Errorf("diagnostics = %v, want none", diagnosticMessages(result.Report))
			}
		})
	}
}

// TestMigrateMasterTablesLeavesDeclarationsAndPipeTableAlone pins the two table rules:
// a global master4/6 declaration is diagnosed but not removed, and a pipe's table
// option is not a global declaration at all.
func TestMigrateMasterTablesLeavesDeclarationsAndPipeTableAlone(t *testing.T) {
	const src = `table master4;
table master6;
ipv4 table T_VERIZON;

protocol pipe {
  table master4;
  peer table T_VERIZON;
  import filter { accept; };
  export filter { accept; };
}
`
	result, got := migrateSource(t, src)
	if got != src {
		t.Errorf("migrated config = %q, want %q", got, src)
	}
	if len(result.Report.Changes) != 0 {
		t.Errorf("changes = %v, want none", result.Report.Changes)
	}
	assertDiagnosticContains(t, result.Report, "global table master4 is implicit")
	assertDiagnosticContains(t, result.Report, "global table master6 is implicit")
}

type otcCase struct {
	name     string
	src      string
	want     string
	wantDiag string
	wantRule birdmigrate.Rule
}

var otcCases = []otcCase{
	{
		name:     "comparison is an attribute use",
		src:      "filter f { if otc = 1 then accept; }\n",
		want:     "filter f { if bgp_otc = 1 then accept; }\n",
		wantRule: birdmigrate.RuleAttributeRename,
	},
	{
		name:     "defined checks the attribute",
		src:      "filter f { if defined(otc) then accept; }\n",
		want:     "filter f { if defined(bgp_otc) then accept; }\n",
		wantRule: birdmigrate.RuleAttributeRename,
	},
	{
		name:     "a parameter shadows the attribute",
		src:      "function f(int otc) -> bool { return otc = 1; }\n",
		want:     "function f(int otc) -> bool { return otc = 1; }\n",
		wantDiag: "otc is also declared",
	},
	{
		name:     "a define shadows the attribute",
		src:      "define otc = 1;\nfilter f { if otc = 1 then accept; }\n",
		want:     "define otc = 1;\nfilter f { if otc = 1 then accept; }\n",
		wantDiag: "otc is also declared",
	},
	{
		name:     "a case label is not an attribute",
		src:      "filter f { case 1 { otc: accept; } }\n",
		want:     "filter f { case 1 { otc: accept; } }\n",
		wantDiag: "otc is also declared",
	},
	{
		name:     "a function name is not an attribute",
		src:      "function otc() -> bool { return true; }\nfilter f { if otc() then accept; }\n",
		want:     "function otc() -> bool { return true; }\nfilter f { if otc() then accept; }\n",
		wantDiag: "otc is also declared",
	},
}

func TestMigrateOTCAttribute(t *testing.T) {
	for _, tt := range otcCases {
		t.Run(tt.name, func(t *testing.T) {
			result, got := migrateSource(t, tt.src)
			if got != tt.want {
				t.Errorf("migrated config = %q, want %q", got, tt.want)
			}
			if tt.wantRule != "" {
				if rules := changeRules(result.Report); !slices.Equal(rules, []birdmigrate.Rule{tt.wantRule}) {
					t.Errorf("rules = %v, want %v", rules, []birdmigrate.Rule{tt.wantRule})
				}
			}
			if tt.wantDiag != "" {
				assertDiagnosticContains(t, result.Report, tt.wantDiag)
			}
		})
	}
}
