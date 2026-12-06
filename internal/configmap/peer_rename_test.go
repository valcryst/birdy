package configmap_test

import (
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

const renamePeerConf = `template bgp transit {
  local as 65547;
}

protocol bgp EDGE_V4 from transit {
  neighbor 10.77.3.3 as 702;
}
`

func renameDraft(target string) configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "EDGE_V4", Kind: configmap.ChangeUpdate, SetName: pointer(target),
	}}}
}

func TestApplyDraftRenamesAPeerInItsHeadOnly(t *testing.T) {
	runWriteCases(t, []writeCase{
		{
			name:  "rename keeps the template the block declares",
			files: birdConf(renamePeerConf),
			draft: renameDraft("VERIZON_V4"),
			want: birdConf(`template bgp transit {
  local as 65547;
}

protocol bgp VERIZON_V4 from transit {
  neighbor 10.77.3.3 as 702;
}
`),
		},
		{
			name:  "rename beside another option",
			files: birdConf(renamePeerConf),
			draft: configmap.Draft{Peers: []configmap.PeerDraft{{
				Name: "EDGE_V4", Kind: configmap.ChangeUpdate,
				SetName: pointer("VERIZON_V4"), Neighbor: pointer("10.77.3.9"),
			}}},
			want: birdConf(`template bgp transit {
  local as 65547;
}

protocol bgp VERIZON_V4 from transit {
  neighbor 10.77.3.9 as 702;
}
`),
		},
		{
			name:  "the name a draft addresses needs no edit",
			files: birdConf(renamePeerConf),
			draft: renameDraft("EDGE_V4"),
			want:  birdConf(renamePeerConf),
		},
	})
}

func TestApplyDraftRefusesWhatARenameCannotFollow(t *testing.T) {
	runRefusalCases(t, []refusalCase{
		{
			name:   "a name the config already declares",
			files:  birdConf(renamePeerConf + "\nprotocol bgp VERIZON_V4 from transit {\n  neighbor 10.77.3.4 as 703;\n}\n"),
			draft:  renameDraft("VERIZON_V4"),
			reason: "the config already declares this name",
		},
		{
			name:   "a name another statement of the config uses",
			files:  birdConf(renamePeerConf + "\ndefine PROTO_NAME = EDGE_V4;\n"),
			draft:  renameDraft("VERIZON_V4"),
			reason: "another statement of the config uses this name",
		},
		{
			name:   "a name that is not a single word",
			files:  birdConf(renamePeerConf),
			draft:  renameDraft("VERIZON V4"),
			reason: "the value is not a single word",
		},
		{
			name:   "a create carrying a rename",
			files:  birdConf(renamePeerConf),
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "NEW_V4", Kind: configmap.ChangeCreate, SetName: pointer("OTHER_V4"), Neighbor: pointer("10.77.3.5"), RemoteAS: pointer(int64(704))}}},
			reason: "a create has no name to change",
		},
	})
}
