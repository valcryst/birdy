package configmap_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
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
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"bird.conf":          "include \"bgp.d/verizon.conf\";\n",
		"bgp.d/verizon.conf": verizonConfig,
	})
	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}

	projection := configmap.ProjectConfig(parsed)

	if got, want := len(projection.Peers), 1; got != want {
		t.Fatalf("peers = %d, want %d", got, want)
	}
	if got, want := len(projection.PeerTemplates), 1; got != want {
		t.Fatalf("peer templates = %d, want %d", got, want)
	}
	if got, want := len(projection.Policies), 2; got != want {
		t.Fatalf("policies = %d, want %d", got, want)
	}
	peer := projection.Peers[0]
	assertPeerIdentity(t, peer)
	assertInheritedSessionOptions(t, peer, root)
	if got, want := len(peer.Channels), 2; got != want {
		t.Fatalf("peer channels = %d, want %d", got, want)
	}
	assertIPV4ChannelOverrides(t, peer.Channels[0])
	assertInheritedIPV6Channel(t, peer.Channels[1])
	assertKeepFiltered(t, peer.Channels[0])
	assertPeerUnsupported(t, peer)
	assertTemplate(t, projection.PeerTemplates[0])
}

func TestProjectDefineClassifiesSetsAndCommunities(t *testing.T) {
	projection := projectSingleFile(t, definesConfig)

	if got, want := len(projection.PrefixSets), 1; got != want {
		t.Fatalf("prefix sets = %d, want %d", got, want)
	}
	prefixSet := projection.PrefixSets[0]
	if got, want := prefixSet.Name, "CUSTOMER_NETS"; got != want {
		t.Errorf("prefix set name = %q, want %q", got, want)
	}
	assertStrings(t, "prefix entries", entryValues(prefixSet.Entries),
		[]string{"192.0.2.0/24", "198.51.100.0/24{24,25}", "203.0.113.0/24+"})

	if got, want := len(projection.ASSets), 1; got != want {
		t.Fatalf("AS sets = %d, want %d", got, want)
	}
	if got, want := projection.ASSets[0].Name, "CUSTOMER_AS"; got != want {
		t.Errorf("AS set name = %q, want %q", got, want)
	}
	assertStrings(t, "AS set entries", entryValues(projection.ASSets[0].Entries), []string{"64500", "64501..64510"})

	if got, want := len(projection.Communities), 2; got != want {
		t.Fatalf("communities = %d, want %d", got, want)
	}
	if got, want := communityValue(t, projection.Communities, "BLACKHOLE"), "(65535, 666)"; got != want {
		t.Errorf("BLACKHOLE = %q, want %q", got, want)
	}
	if got, want := communityValue(t, projection.Communities, "LARGE_TAG"), "(65000, 100, 200)"; got != want {
		t.Errorf("LARGE_TAG = %q, want %q", got, want)
	}

	if got, want := len(projection.Unsupported), 2; got != want {
		t.Fatalf("unsupported = %d, want %d: %v", got, want, projection.Unsupported)
	}
	if got, want := findUnsupported(t, projection.Unsupported, "define OPAQUE = [ 192.0.2.0/24, 64500 ]").Span.Start.Line, 5; got != want {
		t.Errorf("OPAQUE line = %d, want %d", got, want)
	}
	if got, want := findUnsupported(t, projection.Unsupported, "define OWNAS = 65000").Span.Start.Line, 6; got != want {
		t.Errorf("OWNAS line = %d, want %d", got, want)
	}
}

func TestProjectRubricsAndUnsupportedConstructs(t *testing.T) {
	projection := projectSingleFile(t, rubricsConfig)

	if got, want := projection.Settings.RouterID.Value, "192.0.2.1"; got != want {
		t.Errorf("router id = %q, want %q", got, want)
	}
	assertStaticRoutes(t, projection)
	assertRPKIServer(t, projection)
	assertBMPStation(t, projection)
	assertTopLevelUnsupported(t, projection)
}

func assertPeerIdentity(t *testing.T, peer configmap.BGPSession) {
	t.Helper()
	if peer.Name != "AS702_SR3_V4" || peer.Template != "verizon" {
		t.Errorf("peer = %q from %q, want AS702_SR3_V4 from verizon", peer.Name, peer.Template)
	}
	if got, want := peer.Neighbor.Value, "198.51.100.2"; got != want {
		t.Errorf("neighbor = %q, want %q", got, want)
	}
	if peer.Neighbor.Origin != configmap.OriginLocal {
		t.Errorf("neighbor origin = %v, want OriginLocal", peer.Neighbor.Origin)
	}
	if got, want := peer.RemoteAS.Value, "702"; got != want {
		t.Errorf("remote AS = %q, want %q", got, want)
	}
	if got, want := peer.SourceAddress.Value, "198.51.100.1"; got != want {
		t.Errorf("source address = %q, want %q", got, want)
	}
}

func assertInheritedSessionOptions(t *testing.T, peer configmap.BGPSession, root string) {
	t.Helper()
	if got, want := peer.Multihop.Value, "2"; got != want {
		t.Errorf("multihop = %q, want %q", got, want)
	}
	if peer.Multihop.Origin != configmap.OriginInherited {
		t.Errorf("multihop origin = %v, want OriginInherited", peer.Multihop.Origin)
	}
	if got, want := peer.Multihop.InheritedFrom, "verizon"; got != want {
		t.Errorf("multihop template = %q, want %q", got, want)
	}
	if got, want := peer.Multihop.Span.File, filepath.Join(root, "bgp.d/verizon.conf"); got != want {
		t.Errorf("multihop file = %q, want %q", got, want)
	}
	if got, want := peer.Multihop.Span.Start.Line, 13; got != want {
		t.Errorf("multihop line = %d, want %d", got, want)
	}
	if peer.GracefulRestart.Origin != configmap.OriginInherited || peer.GracefulRestart.Value != "" {
		t.Errorf("graceful restart = %q (%v), want an inherited bare switch", peer.GracefulRestart.Value, peer.GracefulRestart.Origin)
	}
}

func assertIPV4ChannelOverrides(t *testing.T, channel configmap.Channel) {
	t.Helper()
	if got, want := channel.Family, "ipv4"; got != want {
		t.Errorf("channel family = %q, want %q", got, want)
	}
	if got, want := channel.Table.Value, "T_VERIZON"; got != want {
		t.Errorf("channel table = %q, want %q", got, want)
	}
	if channel.Table.Origin != configmap.OriginUnsupported {
		t.Errorf("channel table origin = %v, want OriginUnsupported", channel.Table.Origin)
	}
	if got, want := channel.Table.InheritedFrom, "verizon"; got != want {
		t.Errorf("channel table template = %q, want %q", got, want)
	}
	if got, want := channel.Table.Span.Start.Line, 15; got != want {
		t.Errorf("channel table line = %d, want %d", got, want)
	}
	if got, want := channel.Import.Mode, configmap.FilterNamed; got != want {
		t.Errorf("import mode = %v, want FilterNamed", got)
	}
	if got, want := channel.Import.Name, "bgp_verizon_import_policy"; got != want {
		t.Errorf("import filter = %q, want %q", got, want)
	}
	if channel.Import.Origin != configmap.OriginInherited {
		t.Errorf("import origin = %v, want OriginInherited", channel.Import.Origin)
	}
	if got, want := channel.Export.Name, "bgp_verizon_export_policy"; got != want {
		t.Errorf("export filter = %q, want %q", got, want)
	}
	if got, want := channel.NextHop.Value, "self"; got != want {
		t.Errorf("next hop = %q, want %q", got, want)
	}
	if channel.NextHop.Origin != configmap.OriginInherited {
		t.Errorf("next hop origin = %v, want OriginInherited", channel.NextHop.Origin)
	}
}

func assertInheritedIPV6Channel(t *testing.T, channel configmap.Channel) {
	t.Helper()
	if got, want := channel.Family, "ipv6"; got != want {
		t.Errorf("inherited channel family = %q, want %q", got, want)
	}
	if channel.Import.Origin != configmap.OriginInherited || channel.Import.Mode != configmap.FilterAll {
		t.Errorf("inherited import = %v (%v), want FilterAll from the template", channel.Import.Mode, channel.Import.Origin)
	}
	if got, want := channel.Import.InheritedFrom, "verizon"; got != want {
		t.Errorf("inherited import template = %q, want %q", got, want)
	}
	if channel.Export.Origin != configmap.OriginInherited || channel.Export.Mode != configmap.FilterNone {
		t.Errorf("inherited export = %v (%v), want FilterNone from the template", channel.Export.Mode, channel.Export.Origin)
	}
}

func assertKeepFiltered(t *testing.T, channel configmap.Channel) {
	t.Helper()
	if got, want := len(channel.Unsupported), 1; got != want {
		t.Fatalf("channel unsupported = %d, want %d: %v", got, want, channel.Unsupported)
	}
	kept := findUnsupported(t, channel.Unsupported, "import keep filtered on")
	if kept.Origin != configmap.OriginLocal {
		t.Errorf("import keep filtered origin = %v, want OriginLocal", kept.Origin)
	}
	if got, want := kept.Span.Start.Line, 29; got != want {
		t.Errorf("import keep filtered line = %d, want %d", got, want)
	}
	if got, want := kept.Reason, "birdy does not model import keep filtered"; got != want {
		t.Errorf("import keep filtered reason = %q, want %q", got, want)
	}
}

func assertPeerUnsupported(t *testing.T, peer configmap.BGPSession) {
	t.Helper()
	if got, want := len(peer.Unsupported), 2; got != want {
		t.Fatalf("peer unsupported = %d, want %d: %v", got, want, peer.Unsupported)
	}
	localAS := findUnsupported(t, peer.Unsupported, "local as OWNAS")
	if localAS.Origin != configmap.OriginInherited {
		t.Errorf("local as origin = %v, want OriginInherited", localAS.Origin)
	}
	if got, want := localAS.InheritedFrom, "verizon"; got != want {
		t.Errorf("local as template = %q, want %q", got, want)
	}
	if got, want := localAS.Span.Start.Line, 10; got != want {
		t.Errorf("local as line = %d, want %d", got, want)
	}
	_ = findUnsupported(t, peer.Unsupported, "deterministic med on")
}

func assertTemplate(t *testing.T, template configmap.BGPSession) {
	t.Helper()
	if template.Multihop.Origin != configmap.OriginLocal {
		t.Errorf("template multihop origin = %v, want OriginLocal", template.Multihop.Origin)
	}
	if got, want := len(template.Unsupported), 2; got != want {
		t.Errorf("template unsupported = %d, want %d", got, want)
	}
}

func assertStaticRoutes(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	if got, want := len(projection.StaticRoutes), 2; got != want {
		t.Fatalf("static routes = %d, want %d", got, want)
	}
	via := projection.StaticRoutes[0]
	if via.Protocol != "STATIC4" || via.Family != "ipv4" {
		t.Errorf("route protocol/family = %q/%q, want STATIC4/ipv4", via.Protocol, via.Family)
	}
	if got, want := via.Prefix.Value, "203.0.113.0/24"; got != want {
		t.Errorf("route prefix = %q, want %q", got, want)
	}
	if got, want := via.Action.Value, "via"; got != want {
		t.Errorf("route action = %q, want %q", got, want)
	}
	if got, want := via.NextHop.Value, "192.0.2.2"; got != want {
		t.Errorf("route next hop = %q, want %q", got, want)
	}
	if got, want := via.Table.Value, "T_CUSTOMER"; got != want {
		t.Errorf("route table = %q, want %q", got, want)
	}
	if via.Table.Origin != configmap.OriginUnsupported {
		t.Errorf("route table origin = %v, want OriginUnsupported", via.Table.Origin)
	}
	reject := projection.StaticRoutes[1]
	if reject.Action.Origin != configmap.OriginUnsupported {
		t.Errorf("reject action origin = %v, want OriginUnsupported", reject.Action.Origin)
	}
	if got, want := reject.Action.Reason, "birdy's static route model has no reject action; use blackhole, unreachable or prohibit"; got != want {
		t.Errorf("reject reason = %q, want %q", got, want)
	}
}

func assertRPKIServer(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	if got, want := len(projection.RPKIServers), 1; got != want {
		t.Fatalf("RPKI servers = %d, want %d", got, want)
	}
	server := projection.RPKIServers[0]
	if server.Host.Value != "192.0.2.10" || server.Port.Value != "3323" {
		t.Errorf("RPKI remote = %q port %q, want 192.0.2.10 port 3323", server.Host.Value, server.Port.Value)
	}
	if server.Retry.Value != "90" || server.Refresh.Value != "900" || server.Expire.Value != "172800" {
		t.Errorf("RPKI timers = %q/%q/%q, want 90/900/172800", server.Retry.Value, server.Refresh.Value, server.Expire.Value)
	}
	if got, want := findUnsupported(t, server.Unsupported, "roa4").Span.Start.Line, 10; got != want {
		t.Errorf("roa4 line = %d, want %d", got, want)
	}
	_ = findUnsupported(t, server.Unsupported, "protocol rpki")
}

func assertBMPStation(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	if got, want := len(projection.BMPStations), 1; got != want {
		t.Fatalf("BMP stations = %d, want %d", got, want)
	}
	station := projection.BMPStations[0]
	if station.Address.Value != "192.0.2.20" || station.Port.Value != "1790" {
		t.Errorf("BMP station = %q port %q, want 192.0.2.20 port 1790", station.Address.Value, station.Port.Value)
	}
	if got, want := station.PrePolicy.Value, "pre_policy"; got != want {
		t.Errorf("BMP pre-policy = %q, want %q", got, want)
	}
	if station.PostPolicy.Origin != 0 {
		t.Errorf("BMP post-policy origin = %v, want unset", station.PostPolicy.Origin)
	}
	if got, want := station.TxBufferLimit.Value, "64"; got != want {
		t.Errorf("BMP tx buffer limit = %q, want %q", got, want)
	}
	_ = findUnsupported(t, station.Unsupported, "protocol bmp")
}

func assertTopLevelUnsupported(t *testing.T, projection *configmap.Projection) {
	t.Helper()
	if got, want := len(projection.Unsupported), 3; got != want {
		t.Fatalf("unsupported = %d, want %d: %v", got, want, projection.Unsupported)
	}
	logEntry := findUnsupported(t, projection.Unsupported, "log stderr all")
	if got, want := logEntry.Span.Start.Line, 2; got != want {
		t.Errorf("log line = %d, want %d", got, want)
	}
	if got, want := logEntry.Reason, "birdy has no log settings in its model"; got != want {
		t.Errorf("log reason = %q, want %q", got, want)
	}
	tableEntry := findUnsupported(t, projection.Unsupported, "table master4")
	if got, want := tableEntry.Span.Start.Line, 3; got != want {
		t.Errorf("table line = %d, want %d", got, want)
	}
	ospf := findUnsupported(t, projection.Unsupported, "protocol ospf v2 core")
	if got, want := ospf.Span.Start.Line, 21; got != want {
		t.Errorf("ospf line = %d, want %d", got, want)
	}
	if ospf.Kind != configmap.UnsupportedBlock {
		t.Errorf("ospf kind = %v, want UnsupportedBlock", ospf.Kind)
	}
	if got, want := ospf.Reason, "birdy does not model this protocol type"; got != want {
		t.Errorf("ospf reason = %q, want %q", got, want)
	}
}

func projectSingleFile(t *testing.T, src string) *configmap.Projection {
	t.Helper()
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{"bird.conf": src})
	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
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
