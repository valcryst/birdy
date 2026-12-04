package birdmigrate_test

import (
	"slices"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdmigrate"
)

// TestMigrateSplitsKernelAndStaticChannels pins the split contract: every common
// option survives in both instances, each channel keeps its own body and routes, and
// a named protocol gets two unique names instead of a duplicate.
func TestMigrateSplitsKernelAndStaticChannels(t *testing.T) {
	const src = `protocol kernel {
  # keep routes across restarts
  persist;
  scan time 10;
  kernel table 249;
  ipv4 { export all; import none; }; # v4 channel
  ipv6 { export all; import none; }; # v6 channel
}
protocol static TEST_NETS {
  ipv4;
  route 198.51.100.0/24 reject; # v4 route
  ipv6;
  route 2001:db8:100::/48 blackhole; # v6 route
}
`
	const want = `protocol kernel {
  # keep routes across restarts
  persist;
  scan time 10;
  kernel table 249;
  ipv4 { export all; import none; }; # v4 channel
}
protocol kernel {
  # keep routes across restarts
  persist;
  scan time 10;
  kernel table 249;
  ipv6 { export all; import none; }; # v6 channel
}
protocol static TEST_NETS_v4 {
  ipv4;
  route 198.51.100.0/24 reject; # v4 route
}
protocol static TEST_NETS_v6 {
  ipv6;
  route 2001:db8:100::/48 blackhole; # v6 route
}
`
	result, got := migrateSource(t, src)
	if got != want {
		t.Errorf("migrated config = %q, want %q", got, want)
	}
	wantRules := []birdmigrate.Rule{birdmigrate.RuleChannelSplit, birdmigrate.RuleChannelSplit}
	if rules := changeRules(result.Report); !slices.Equal(rules, wantRules) {
		t.Errorf("rules = %v, want %v", rules, wantRules)
	}
	assertCandidateParses(t, result)
}

type splitRefusalCase struct {
	name     string
	src      string
	want     string
	wantDiag string
}

var splitRefusalCases = []splitRefusalCase{
	{
		name: "a template may supply the other channel",
		src: `template kernel kt { }
protocol kernel k from kt {
  ipv4;
  ipv6;
}
`,
		wantDiag: "inherits from a template",
	},
	{
		name: "a referenced protocol name cannot be renamed",
		src: `protocol static TEST_NETS {
  ipv4;
  ipv6;
}
filter f {
  if TEST_NETS then accept;
}
`,
		wantDiag: "TEST_NETS is referenced outside",
	},
	{
		name: "another rewrite inside the block wins over the split",
		src: `protocol kernel {
  ipv4 {
    import filter { if otc = 1 then accept; };
  };
  ipv6 { export all; };
}
`,
		want: `protocol kernel {
  ipv4 {
    import filter { if bgp_otc = 1 then accept; };
  };
  ipv6 { export all; };
}
`,
		wantDiag: "also needs another rewrite",
	},
	{
		name:     "a template with both families stays untouched",
		src:      "template kernel kt { ipv4; ipv6; }\n",
		wantDiag: "carries both address families in a template",
	},
}

func TestMigrateRefusesUnsafeChannelSplits(t *testing.T) {
	for _, tt := range splitRefusalCases {
		t.Run(tt.name, func(t *testing.T) {
			result, got := migrateSource(t, tt.src)
			want := tt.want
			if want == "" {
				want = tt.src
			}
			if got != want {
				t.Errorf("migrated config = %q, want %q", got, want)
			}
			assertDiagnosticContains(t, result.Report, tt.wantDiag)
			if slices.ContainsFunc(result.Report.Changes, func(change birdmigrate.Change) bool {
				return change.Rule == birdmigrate.RuleChannelSplit
			}) {
				t.Errorf("changes = %v, want no channel split", result.Report.Changes)
			}
		})
	}
}

// TestMigrateLeavesOtherProtocolsWithChannelsAlone guards the rule's scope: a kernel
// or static block with one family needs no split, and a BGP protocol may carry both.
func TestMigrateLeavesOtherProtocolsWithChannelsAlone(t *testing.T) {
	const src = `protocol kernel {
  ipv4 { export all; };
}
protocol bgp p {
  neighbor 192.0.2.1 as 65001;
  ipv4 { import all; export all; };
  ipv6 { import all; export all; };
}
`
	result, got := migrateSource(t, src)
	if got != src {
		t.Errorf("migrated config = %q, want %q", got, src)
	}
	if len(result.Report.Changes) != 0 {
		t.Errorf("changes = %v, want none", result.Report.Changes)
	}
	if len(result.Report.Diagnostics) != 0 {
		t.Errorf("diagnostics = %v, want none", diagnosticMessages(result.Report))
	}
}
