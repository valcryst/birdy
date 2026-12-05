package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// A delete removes the statement's own bytes. Whatever else stands on its line, a
// comment or a second statement, belongs to no drafted change and stays.
func TestDeleteStatementKeepsTheBytesThatShareItsLine(t *testing.T) {
	const sameLineRoutes = `protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 blackhole; route 198.51.100.0/25 blackhole;
}
`
	const routedComment = `protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 blackhole; # lab override
  route 198.51.100.0/25 blackhole;
}
`
	const defineComment = `define CUSTOMER_NETS = [ 192.0.2.0/24 ];

define ORPHAN_TAG = (65535, 999); # lab note
`

	runWriteCases(t, []writeCase{
		{
			name:  "static route beside another route on the same line",
			files: birdConf(sameLineRoutes),
			draft: configmap.Draft{StaticRoutes: []configmap.StaticRouteDraft{{
				Protocol: "AS197269_PI4", Kind: configmap.ChangeDelete, Prefix: "198.51.100.0/24",
			}}},
			want: birdConf(with(sameLineRoutes, "route 198.51.100.0/24 blackhole; ", "")),
		},
		{
			name:  "static route beside a comment on its line",
			files: birdConf(routedComment),
			draft: configmap.Draft{StaticRoutes: []configmap.StaticRouteDraft{{
				Protocol: "AS197269_PI4", Kind: configmap.ChangeDelete, Prefix: "198.51.100.0/24",
			}}},
			want: birdConf(with(routedComment, "route 198.51.100.0/24 blackhole; ", "")),
		},
		{
			name:  "define beside a comment on its line",
			files: birdConf(defineComment),
			draft: configmap.Draft{Communities: []configmap.CommunityDraft{{Name: "ORPHAN_TAG", Kind: configmap.ChangeDelete}}},
			want:  birdConf(with(defineComment, "define ORPHAN_TAG = (65535, 999); ", "")),
		},
	})
}
