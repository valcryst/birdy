package configmap_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

const verizonConfig = `filter bgp_verizon_import_policy {
  accept;
}

filter bgp_verizon_export_policy {
  reject;
}

template bgp verizon {
  local as OWNAS;
  graceful restart;
  deterministic med on;
  multihop 2;
  ipv4 {
    table T_VERIZON;
    import filter bgp_verizon_import_policy;
    export filter bgp_verizon_export_policy;
    next hop self;
  };
  ipv6 {
    import all;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 198.51.100.1;
  neighbor 198.51.100.2 as 702;
  ipv4 { import keep filtered on; };
}
`

const definesConfig = `define CUSTOMER_NETS = [ 192.0.2.0/24, 198.51.100.0/24{24,25}, 203.0.113.0/24+ ];
define CUSTOMER_AS = [ 64500, 64501..64510 ];
define BLACKHOLE = (65535, 666);
define LARGE_TAG = (65000, 100, 200);
define OPAQUE = [ 192.0.2.0/24, 64500 ];
define OWNAS = 65000;
`

const rubricsConfig = `router id 192.0.2.1;
log stderr all;
table master4;
protocol static STATIC4 {
  ipv4 { table T_CUSTOMER; };
  route 203.0.113.0/24 via 192.0.2.2;
  route 203.0.113.128/25 reject;
}
protocol rpki {
  roa4 { table r4; };
  remote 192.0.2.10 port 3323;
  retry keep 90;
  refresh keep 900;
  expire keep 172800;
}
protocol bmp {
  station address ip 192.0.2.20 port 1790;
  monitoring rib in pre_policy;
  tx buffer limit 64;
}
protocol ospf v2 core {
  router id 192.0.2.1;
}
`

func TestProjectPeerInheritsTemplateAndChannelOverrides(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{
		"bird.conf":          "include \"bgp.d/verizon.conf\";\n",
		"bgp.d/verizon.conf": verizonConfig,
	})

	projection := configmap.ProjectConfig(parsed)

	requireEqual(t, "peers", len(projection.Peers), 1)
	requireEqual(t, "peer templates", len(projection.PeerTemplates), 1)
	requireEqual(t, "policies", len(projection.Policies), 2)
	peer := projection.Peers[0]
	assertPeerIdentity(t, peer)
	assertInheritedSessionOptions(t, peer, root)
	requireEqual(t, "peer channels", len(peer.Channels), 2)
	assertIPV4ChannelOverrides(t, peer.Channels[0])
	assertInheritedIPV6Channel(t, peer.Channels[1])
	assertKeepFiltered(t, peer.Channels[0])
	assertPeerUnsupported(t, peer)
	assertTemplate(t, projection.PeerTemplates[0])
}

func TestProjectDefineClassifiesSetsAndCommunities(t *testing.T) {
	projection := projectSingleFile(t, definesConfig)

	requireEqual(t, "prefix sets", len(projection.PrefixSets), 1)
	prefixSet := projection.PrefixSets[0]
	assertEqual(t, "prefix set name", prefixSet.Name, "CUSTOMER_NETS")
	assertStrings(t, "prefix entries", entryValues(prefixSet.Entries),
		[]string{"192.0.2.0/24", "198.51.100.0/24{24,25}", "203.0.113.0/24+"})

	requireEqual(t, "AS sets", len(projection.ASSets), 1)
	assertEqual(t, "AS set name", projection.ASSets[0].Name, "CUSTOMER_AS")
	assertStrings(t, "AS set entries", entryValues(projection.ASSets[0].Entries), []string{"64500", "64501..64510"})

	requireEqual(t, "communities", len(projection.Communities), 2)
	assertEqual(t, "BLACKHOLE", communityValue(t, projection.Communities, "BLACKHOLE"), "(65535, 666)")
	assertEqual(t, "LARGE_TAG", communityValue(t, projection.Communities, "LARGE_TAG"), "(65000, 100, 200)")

	requireEqual(t, "unsupported", len(projection.Unsupported), 2)
	assertEqual(t, "OPAQUE line", findUnsupported(t, projection.Unsupported, "define OPAQUE = [ 192.0.2.0/24, 64500 ]").Span.Start.Line, 5)
	assertEqual(t, "OWNAS line", findUnsupported(t, projection.Unsupported, "define OWNAS = 65000").Span.Start.Line, 6)
}

func TestProjectRubricsAndUnsupportedConstructs(t *testing.T) {
	projection := projectSingleFile(t, rubricsConfig)

	assertEqual(t, "router id", projection.Settings.RouterID.Value, "192.0.2.1")
	assertStaticRoutes(t, projection)
	assertRPKIServer(t, projection)
	assertBMPStation(t, projection)
	assertTopLevelUnsupported(t, projection)
}

func TestProjectStaticRouteAliasesAreModelled(t *testing.T) {
	const src = `protocol static ALIASES4 {
  ipv4;
  route 192.0.2.0/24 drop;
  route 198.51.100.0/24 reject;
}
`

	projection := projectSingleFile(t, src)
	requireEqual(t, "static routes", len(projection.StaticRoutes), 2)
	for at, want := range []struct{ prefix, action string }{
		{"192.0.2.0/24", "drop"},
		{"198.51.100.0/24", "reject"},
	} {
		route := projection.StaticRoutes[at]
		assertEqual(t, "route prefix", route.Prefix.Value, want.prefix)
		assertEqual(t, "route action", route.Action.Value, want.action)
		if route.Action.Origin != configmap.OriginLocal {
			t.Errorf("%s action origin = %v, want OriginLocal", want.action, route.Action.Origin)
		}
		if len(route.Unsupported) != 0 {
			t.Errorf("%s unsupported = %+v, want none", want.action, route.Unsupported)
		}
	}
}

func assertPeerIdentity(t *testing.T, peer configmap.BGPSession) {
	t.Helper()
	if peer.Name != "AS702_SR3_V4" || peer.Template != "verizon" {
		t.Errorf("peer = %q from %q, want AS702_SR3_V4 from verizon", peer.Name, peer.Template)
	}
	assertEqual(t, "neighbor", peer.Neighbor.Value, "198.51.100.2")
	if peer.Neighbor.Origin != configmap.OriginLocal {
		t.Errorf("neighbor origin = %v, want OriginLocal", peer.Neighbor.Origin)
	}
	assertEqual(t, "remote AS", peer.RemoteAS.Value, "702")
	assertEqual(t, "source address", peer.SourceAddress.Value, "198.51.100.1")
}

func assertInheritedSessionOptions(t *testing.T, peer configmap.BGPSession, root string) {
	t.Helper()
	assertEqual(t, "multihop", peer.Multihop.Value, "2")
	if peer.Multihop.Origin != configmap.OriginInherited {
		t.Errorf("multihop origin = %v, want OriginInherited", peer.Multihop.Origin)
	}
	assertEqual(t, "multihop template", peer.Multihop.InheritedFrom, "verizon")
	assertEqual(t, "multihop file", peer.Multihop.Span.File, filepath.Join(root, "bgp.d/verizon.conf"))
	assertEqual(t, "multihop line", peer.Multihop.Span.Start.Line, 13)
	if peer.GracefulRestart.Origin != configmap.OriginInherited || peer.GracefulRestart.Value != "" {
		t.Errorf("graceful restart = %q (%v), want an inherited bare switch", peer.GracefulRestart.Value, peer.GracefulRestart.Origin)
	}
}

func assertIPV4ChannelOverrides(t *testing.T, channel configmap.Channel) {
	t.Helper()
	assertEqual(t, "channel family", channel.Family, "ipv4")
	assertEqual(t, "channel table", channel.Table.Value, "T_VERIZON")
	if channel.Table.Origin != configmap.OriginUnsupported {
		t.Errorf("channel table origin = %v, want OriginUnsupported", channel.Table.Origin)
	}
	assertEqual(t, "channel table template", channel.Table.InheritedFrom, "verizon")
	assertEqual(t, "channel table line", channel.Table.Span.Start.Line, 15)
	assertEqual(t, "import mode", channel.Import.Mode, configmap.FilterNamed)
	assertEqual(t, "import filter", channel.Import.Name, "bgp_verizon_import_policy")
	if channel.Import.Origin != configmap.OriginInherited {
		t.Errorf("import origin = %v, want OriginInherited", channel.Import.Origin)
	}
	assertEqual(t, "export filter", channel.Export.Name, "bgp_verizon_export_policy")
	assertEqual(t, "next hop", channel.NextHop.Value, "self")
	if channel.NextHop.Origin != configmap.OriginInherited {
		t.Errorf("next hop origin = %v, want OriginInherited", channel.NextHop.Origin)
	}
}

func assertInheritedIPV6Channel(t *testing.T, channel configmap.Channel) {
	t.Helper()
	assertEqual(t, "inherited channel family", channel.Family, "ipv6")
	if channel.Import.Origin != configmap.OriginInherited || channel.Import.Mode != configmap.FilterAll {
		t.Errorf("inherited import = %v (%v), want FilterAll from the template", channel.Import.Mode, channel.Import.Origin)
	}
	assertEqual(t, "inherited import template", channel.Import.InheritedFrom, "verizon")
	if channel.Export.Origin != configmap.OriginInherited || channel.Export.Mode != configmap.FilterNone {
		t.Errorf("inherited export = %v (%v), want FilterNone from the template", channel.Export.Mode, channel.Export.Origin)
	}
}

func assertKeepFiltered(t *testing.T, channel configmap.Channel) {
	t.Helper()
	requireEqual(t, "channel unsupported", len(channel.Unsupported), 1)
	kept := findUnsupported(t, channel.Unsupported, "import keep filtered on")
	if kept.Origin != configmap.OriginLocal {
		t.Errorf("import keep filtered origin = %v, want OriginLocal", kept.Origin)
	}
	assertEqual(t, "import keep filtered line", kept.Span.Start.Line, 29)
	assertEqual(t, "import keep filtered reason", kept.Reason, "birdy does not model import keep filtered")
}

func assertPeerUnsupported(t *testing.T, peer configmap.BGPSession) {
	t.Helper()
	requireEqual(t, "peer unsupported", len(peer.Unsupported), 1)
	assertEqual(t, "peer local AS", peer.LocalAS.Value, "OWNAS")
	if peer.LocalAS.Origin != configmap.OriginInherited {
		t.Errorf("local AS origin = %v, want OriginInherited", peer.LocalAS.Origin)
	}
	assertEqual(t, "local AS template", peer.LocalAS.InheritedFrom, "verizon")
	assertEqual(t, "local AS line", peer.LocalAS.Span.Start.Line, 10)
	_ = findUnsupported(t, peer.Unsupported, "deterministic med on")
}

func assertTemplate(t *testing.T, template configmap.BGPSession) {
	t.Helper()
	if template.Multihop.Origin != configmap.OriginLocal {
		t.Errorf("template multihop origin = %v, want OriginLocal", template.Multihop.Origin)
	}
	assertEqual(t, "template local AS", template.LocalAS.Value, "OWNAS")
	if template.LocalAS.Origin != configmap.OriginLocal {
		t.Errorf("template local AS origin = %v, want OriginLocal", template.LocalAS.Origin)
	}
	assertEqual(t, "template unsupported", len(template.Unsupported), 1)
}

func assertStaticRoutes(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	requireEqual(t, "static routes", len(projection.StaticRoutes), 2)
	via := projection.StaticRoutes[0]
	if via.Protocol != "STATIC4" || via.Family != "ipv4" {
		t.Errorf("route protocol/family = %q/%q, want STATIC4/ipv4", via.Protocol, via.Family)
	}
	assertEqual(t, "route prefix", via.Prefix.Value, "203.0.113.0/24")
	assertEqual(t, "route action", via.Action.Value, "via")
	assertEqual(t, "route next hop", via.NextHop.Value, "192.0.2.2")
	assertEqual(t, "route table", via.Table.Value, "T_CUSTOMER")
	if via.Table.Origin != configmap.OriginUnsupported {
		t.Errorf("route table origin = %v, want OriginUnsupported", via.Table.Origin)
	}
	reject := projection.StaticRoutes[1]
	assertEqual(t, "reject action", reject.Action.Value, "reject")
	if reject.Action.Origin != configmap.OriginLocal {
		t.Errorf("reject action origin = %v, want OriginLocal", reject.Action.Origin)
	}
	if len(reject.Unsupported) != 0 {
		t.Errorf("reject unsupported = %+v, want none", reject.Unsupported)
	}
}

func assertRPKIServer(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	requireEqual(t, "RPKI servers", len(projection.RPKIServers), 1)
	server := projection.RPKIServers[0]
	if server.Host.Value != "192.0.2.10" || server.Port.Value != "3323" {
		t.Errorf("RPKI remote = %q port %q, want 192.0.2.10 port 3323", server.Host.Value, server.Port.Value)
	}
	if server.Retry.Value != "90" || server.Refresh.Value != "900" || server.Expire.Value != "172800" {
		t.Errorf("RPKI timers = %q/%q/%q, want 90/900/172800", server.Retry.Value, server.Refresh.Value, server.Expire.Value)
	}
	assertEqual(t, "roa4 line", findUnsupported(t, server.Unsupported, "roa4").Span.Start.Line, 10)
	_ = findUnsupported(t, server.Unsupported, "protocol rpki")
}

func assertBMPStation(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	requireEqual(t, "BMP stations", len(projection.BMPStations), 1)
	station := projection.BMPStations[0]
	if station.Address.Value != "192.0.2.20" || station.Port.Value != "1790" {
		t.Errorf("BMP station = %q port %q, want 192.0.2.20 port 1790", station.Address.Value, station.Port.Value)
	}
	assertEqual(t, "BMP pre-policy", station.PrePolicy.Value, "pre_policy")
	if station.PostPolicy.Origin != 0 {
		t.Errorf("BMP post-policy origin = %v, want unset", station.PostPolicy.Origin)
	}
	assertEqual(t, "BMP tx buffer limit", station.TxBufferLimit.Value, "64")
	_ = findUnsupported(t, station.Unsupported, "protocol bmp")
}

func assertTopLevelUnsupported(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	requireEqual(t, "unsupported", len(projection.Unsupported), 3)
	logEntry := findUnsupported(t, projection.Unsupported, "log stderr all")
	assertEqual(t, "log line", logEntry.Span.Start.Line, 2)
	assertEqual(t, "log reason", logEntry.Reason, "birdy has no log settings in its model")
	tableEntry := findUnsupported(t, projection.Unsupported, "table master4")
	assertEqual(t, "table line", tableEntry.Span.Start.Line, 3)
	ospf := findUnsupported(t, projection.Unsupported, "protocol ospf v2 core")
	assertEqual(t, "ospf line", ospf.Span.Start.Line, 21)
	if ospf.Kind != configmap.UnsupportedBlock {
		t.Errorf("ospf kind = %v, want UnsupportedBlock", ospf.Kind)
	}
	assertEqual(t, "ospf reason", ospf.Reason, "birdy does not model this protocol type")
}

func projectSingleFile(t *testing.T, src string) *configmap.Projection {
	t.Helper()
	parsed, _ := parseConfigFiles(t, birdConf(src))
	return configmap.ProjectConfig(parsed)
}

func writeConfigFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create directory for %q: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %q: %v", name, err)
		}
	}
}

func findUnsupported(t *testing.T, entries []configmap.UnsupportedConstruct, text string) configmap.UnsupportedConstruct {
	t.Helper()
	for _, entry := range entries {
		if entry.Text == text {
			return entry
		}
	}
	t.Fatalf("no unsupported entry with text %q in %v", text, entries)
	return configmap.UnsupportedConstruct{}
}

func entryValues(entries []configmap.SetEntry) []string {
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		values = append(values, entry.Value)
	}
	return values
}

func communityValue(t *testing.T, communities []configmap.Community, name string) string {
	t.Helper()
	for _, community := range communities {
		if community.Name == name {
			return community.Value.Value
		}
	}
	t.Fatalf("no community named %q", name)
	return ""
}

func assertStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for at := range want {
		if got[at] != want[at] {
			t.Errorf("%s[%d] = %q, want %q", label, at, got[at], want[at])
		}
	}
}

func assertEqual[T comparable](t *testing.T, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func requireEqual[T comparable](t *testing.T, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestProjectLocalASReadsTheTokensNotTheSourceText(t *testing.T) {
	cases := []struct {
		name, template, statement string
		want                      string
		ambiguous, unreadable     bool
		unsupported               string
	}{
		{name: "comment between tokens", statement: "local /* as 1 */ as 65000;", want: "65000"},
		{name: "duplicate", statement: "local as 65000;\n  local as 65001;", want: "65000", ambiguous: true, unsupported: "local as 65001"},
		{name: "second source address is no second AS", statement: "local 10.0.0.1 as 65000;\n  local 10.0.0.2;", want: "65000",
			unsupported: "local 10.0.0.2"},
		{name: "expression", statement: "local as 1 + 2;", unreadable: true, unsupported: "local as 1 + 2"},
		{name: "expression beats the template value", template: "template bgp T {\n  local as 65000;\n}\n", statement: "local as (64999 + 2);",
			unreadable: true, unsupported: "local as (64999 + 2)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "protocol bgp P {\n  " + tc.statement + "\n  neighbor 10.0.0.1 as 65001;\n}\n"
			if tc.template != "" {
				src = tc.template + "protocol bgp P from T {\n  " + tc.statement + "\n  neighbor 10.0.0.1 as 65001;\n}\n"
			}
			peer := projectSingleFile(t, src).Peers[0]
			assertEqual(t, "local AS", peer.LocalAS.Value, tc.want)
			assertEqual(t, "local AS ambiguous", peer.LocalASAmbiguous(), tc.ambiguous)
			assertEqual(t, "local AS unreadable", peer.LocalAS.Origin == configmap.OriginUnsupported, tc.unreadable)
			if tc.unsupported != "" {
				_ = findUnsupported(t, peer.Unsupported, tc.unsupported)
			}
		})
	}
}
