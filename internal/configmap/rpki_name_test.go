package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

func TestApplyDraftNamesOnlyAnUnnamedRPKIBlock(t *testing.T) {
	const unnamed = `router id 10.99.0.1;
protocol rpki {
  remote 192.0.2.10 port 3323;
}
`
	runWriteCases(t, []writeCase{{
		name:  "unnamed block gets the draft's name",
		files: birdConf(unnamed),
		draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
			Kind: configmap.ChangeUpdate, NewName: pointer("RTR_LAB"),
		}}},
		want: birdConf(with(unnamed, "protocol rpki {", "protocol rpki RTR_LAB {")),
	}})

	runRefusalCases(t, []refusalCase{
		{
			name: "a named block is not renamed",
			files: birdConf(`router id 10.99.0.1;
protocol rpki RTR_A {
  remote 192.0.2.10 port 3323;
}
`),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Name: "RTR_A", Kind: configmap.ChangeUpdate, NewName: pointer("RTR_B"),
			}}},
			reason: "birdy adds a name only to a block that states none; a named protocol keeps its name",
		},
		{
			name: "a name the config already uses is refused",
			files: birdConf(`router id 10.99.0.1;
filter RTR_LAB {
  accept;
}
protocol rpki {
  remote 192.0.2.10 port 3323;
}
`),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Kind: configmap.ChangeUpdate, NewName: pointer("RTR_LAB"),
			}}},
			reason: "the config already declares this name",
		},
	})
}
