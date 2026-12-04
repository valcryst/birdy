package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

func sourceAddressDraft(address string) configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, SourceAddress: pointer(address)}}}
}

func TestApplyDraftChangesTheSourceAddressWhereItStands(t *testing.T) {
	const withLocal = "protocol bgp P {\n  local 10.0.0.1 as 65000;\n  neighbor 10.0.0.2 as 65001;\n}\n"
	const withSource = "protocol bgp P {\n  local as 65000;\n  source address 10.0.0.1;\n  neighbor 10.0.0.2 as 65001;\n}\n"
	runWriteCases(t, []writeCase{
		{
			name:  "address token of a local statement keeps its AS",
			files: birdConf(withLocal),
			draft: sourceAddressDraft("10.0.0.9"),
			want:  birdConf(with(withLocal, "local 10.0.0.1 as", "local 10.0.0.9 as")),
		},
		{
			name:  "source address statement",
			files: birdConf(withSource),
			draft: sourceAddressDraft("10.0.0.9"),
			want:  birdConf(with(withSource, "source address 10.0.0.1", "source address 10.0.0.9")),
		},
		{
			name:  "local statement without an address gets a source address",
			files: birdConf("protocol bgp P {\n  local as 65000;\n  neighbor 10.0.0.2 as 65001;\n}\n"),
			draft: sourceAddressDraft("10.0.0.9"),
			want:  birdConf("protocol bgp P {\n  local as 65000;\n  neighbor 10.0.0.2 as 65001;\n  source address 10.0.0.9;\n}\n"),
		},
	})
}

func TestApplyDraftRefusesASecondSourceAddressSpelling(t *testing.T) {
	runRefusalCases(t, []refusalCase{{
		name:   "local address beside a source address statement",
		files:  birdConf("protocol bgp P {\n  local 10.0.0.1 as 65000;\n  source address 10.0.0.3;\n  neighbor 10.0.0.2 as 65001;\n}\n"),
		draft:  sourceAddressDraft("10.0.0.9"),
		reason: "the option is set more than once in this block",
	}})
}
