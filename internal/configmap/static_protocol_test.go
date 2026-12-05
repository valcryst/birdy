package configmap_test

import (
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const staticProtocolsConfig = `router id 192.0.2.1;
protocol static PLAIN4 {
  ipv4;
  route 192.0.2.0/24 via 192.0.2.1;
}
protocol static EMPTY6 {
  ipv6;
}
protocol static WITH_TABLE {
  ipv4 { table T_VERIZON; };
}
protocol static NO_CHANNEL {
  route 198.51.100.0/24 blackhole;
}
protocol static TWO_CHANNELS {
  ipv4;
  ipv6;
}
protocol static MALFORMED {
  ipv4 extra;
}
`

func TestProjectStaticProtocolsReadsTheChannelOfEveryBlock(t *testing.T) {
	parsed, _ := parseConfigFiles(t, map[string]string{"bird.conf": staticProtocolsConfig})

	protocols := configmap.ProjectStaticProtocols(parsed)
	requireEqual(t, "static protocols", len(protocols), 6)

	plain := protocols[0]
	assertEqual(t, "plain name", plain.Name, "PLAIN4")
	assertEqual(t, "plain family", plain.Family, "ipv4")
	assertEqual(t, "plain table", plain.Table.Value, "")
	assertEqual(t, "plain problem", plain.Problem, "")

	empty := protocols[1]
	assertEqual(t, "empty name", empty.Name, "EMPTY6")
	assertEqual(t, "empty family", empty.Family, "ipv6")
	assertEqual(t, "empty problem", empty.Problem, "")

	table := protocols[2]
	assertEqual(t, "table name", table.Name, "WITH_TABLE")
	assertEqual(t, "table family", table.Family, "ipv4")
	assertEqual(t, "table value", table.Table.Value, "T_VERIZON")
	assertEqual(t, "table problem", table.Problem, "")

	noChannel := protocols[3]
	assertEqual(t, "no-channel name", noChannel.Name, "NO_CHANNEL")
	assertEqual(t, "no-channel family", noChannel.Family, "")
	assertEqual(t, "no-channel problem", noChannel.Problem, "")

	twoChannels := protocols[4]
	assertEqual(t, "two-channel name", twoChannels.Name, "TWO_CHANNELS")
	assertEqual(t, "two-channel family", twoChannels.Family, "ipv4")
	assertEqual(t, "two-channel problem", twoChannels.Problem,
		"BIRD's static protocol has one channel; birdy's model has no second one")

	malformed := protocols[5]
	assertEqual(t, "malformed name", malformed.Name, "MALFORMED")
	assertEqual(t, "malformed family", malformed.Family, "")
	assertEqual(t, "malformed problem", malformed.Problem,
		"BIRD's static protocol has one channel; birdy's model has no second one")
}
