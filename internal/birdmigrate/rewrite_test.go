package birdmigrate_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/birdmigrate"
)

func TestMigrateRewrites(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		want      string // "" means the output must equal src
		wantRules []birdmigrate.Rule
		wantDiag  string // "" means no diagnostics
	}{
		{
			// Multi-command arms get braces, the single-command arm must stay bare.
			name: "untyped bool function and multi-command case arms",
			src: `function is_v4_rpki_invalid () {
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
`,
			want: `function is_v4_rpki_invalid () -> bool {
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
`,
			wantRules: []birdmigrate.Rule{birdmigrate.RuleFunctionResult, birdmigrate.RuleCaseBraces, birdmigrate.RuleCaseBraces},
		},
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
			wantRules: []birdmigrate.Rule{birdmigrate.RuleAuthentication},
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
			wantRules: []birdmigrate.Rule{birdmigrate.RuleAuthentication},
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
		{
			name:      "otc comparison is an attribute use",
			src:       "filter f { if otc = 1 then accept; }\n",
			want:      "filter f { if bgp_otc = 1 then accept; }\n",
			wantRules: []birdmigrate.Rule{birdmigrate.RuleAttributeRename},
		},
		{
			name:      "otc in defined() is an attribute use",
			src:       "filter f { if defined(otc) then accept; }\n",
			want:      "filter f { if defined(bgp_otc) then accept; }\n",
			wantRules: []birdmigrate.Rule{birdmigrate.RuleAttributeRename},
		},
		{
			name:     "otc parameter shadows the attribute",
			src:      "function f(int otc) -> bool { return otc = 1; }\n",
			wantDiag: "otc is also declared",
		},
		{
			name:     "otc define shadows the attribute",
			src:      "define otc = 1;\nfilter f { if otc = 1 then accept; }\n",
			wantDiag: "otc is also declared",
		},
		{
			name:     "otc case label is not an attribute",
			src:      "filter f { case 1 { otc: accept; } }\n",
			wantDiag: "otc is also declared",
		},
		{
			name:     "otc function name is not an attribute",
			src:      "function otc() -> bool { return true; }\nfilter f { if otc() then accept; }\n",
			wantDiag: "otc is also declared",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertMigration(t, tt.src, tt.want, tt.wantRules, tt.wantDiag)
		})
	}
}

// A global master4/6 declaration is diagnosed but not removed, and a pipe's table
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
	if len(result.Report.Diagnostics) != 2 {
		t.Errorf("diagnostics = %v, want exactly the master4 and master6 declarations", diagnosticMessages(result.Report))
	}
	assertDiagnosticContains(t, result.Report, "global table master4 is implicit")
	assertDiagnosticContains(t, result.Report, "global table master6 is implicit")
}
