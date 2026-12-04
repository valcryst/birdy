package birdmigrate_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/birdmigrate"
)

func TestMigrateChannelSplit(t *testing.T) {
	split := []birdmigrate.Rule{birdmigrate.RuleChannelSplit, birdmigrate.RuleChannelSplit}
	tests := []struct {
		name      string
		src       string
		want      string // "" means the output must equal src
		wantRules []birdmigrate.Rule
		wantDiag  string // "" means no diagnostics
	}{
		{
			// Common options and comments survive in both copies; a named protocol
			// gets two unique names instead of a duplicate.
			name: "kernel and static are split per family",
			src: `protocol kernel {
  # keep routes across restarts
  persist;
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
`,
			want: `protocol kernel {
  # keep routes across restarts
  persist;
  kernel table 249;
  ipv4 { export all; import none; }; # v4 channel
}
protocol kernel {
  # keep routes across restarts
  persist;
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
`,
			wantRules: split,
		},
		{
			name: "single-family kernel and dual-family bgp need no split",
			src: `protocol kernel {
  ipv4 { export all; };
}
protocol bgp p {
  neighbor 192.0.2.1 as 65001;
  ipv4 { import all; export all; };
  ipv6 { import all; export all; };
}
`,
		},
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
			wantRules: []birdmigrate.Rule{birdmigrate.RuleAttributeRename},
			wantDiag:  "also needs another rewrite",
		},
		{
			name:     "a template with both families stays untouched",
			src:      "template kernel kt { ipv4; ipv6; }\n",
			wantDiag: "carries both address families in a template",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertMigration(t, tt.src, tt.want, tt.wantRules, tt.wantDiag)
		})
	}
}
