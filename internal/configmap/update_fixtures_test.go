package configmap_test

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// with derives the expected file from the original, so a case spells out exactly the
// bytes a draft may change and every other byte must stay. A pair that does not match
// once would make the case vacuous, hence the panic.
func with(src string, pairs ...string) string {
	for at := 0; at < len(pairs); at += 2 {
		if strings.Count(src, pairs[at]) != 1 {
			panic(fmt.Sprintf("fixture does not contain %q exactly once", pairs[at]))
		}
		src = strings.Replace(src, pairs[at], pairs[at+1], 1)
	}
	return src
}

const peerSessionConfig = `template bgp verizon {
  multihop 2;
  ipv4 { import all; };
}

protocol bgp AS702_SR3_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
  ipv4 { import keep filtered on; }; # lab override
}
`

const channelOverrideConfig = `filter upstream_export {
  reject;
}

template bgp versatel {
  ipv4 { import all; next hop self; };
}

protocol bgp AS8881_SR3_V4 from versatel {
  neighbor 10.77.1.2 as 8881;
  ipv4 { import keep filtered on; };
}

protocol bgp AS8881_SR3_V6 from versatel {
  neighbor 2001:db8:11::2 as 8881;
}
`

const ritterTemplateConfig = `template bgp ritter {
  ipv4 {
    import all;
    export all;
  };
}
`

const passwordConfig = `protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.3 as 702;
  authentication md5;
  password "old-secret";
}
`

const defineConfig = `define CUSTOMER_NETS = [ 192.0.2.0/24, 198.51.100.0/24 ];

define BLACKHOLE = (65535, 666);

define ORPHAN_TAG = (65535, 999);

protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 blackhole;
  route 198.51.100.0/25 blackhole;
}
`

const serverConfig = `roa4 table r4;

protocol rpki {
  roa4 { table r4; };
  remote 10.99.0.30 port 3323;
  retry keep 90;
  refresh keep 900;
  expire keep 172800;
}

protocol bmp {
  station address ip 192.0.2.20 port 1790;
  monitoring rib in pre_policy;
  tx buffer limit 64;
}
`

// rpkiTableConfig declares the two ROA tables a new RTR block can bind, without
// the block itself.
const rpkiTableConfig = `router id 10.99.0.1;
roa4 table r4;
roa6 table r6;
`

const routerConfig = `# lab: stderr instead of syslog
router id 10.99.0.1;

protocol device {
  scan time 10;
}
`

func updateWriteCases() []writeCase {
	return []writeCase{
		{
			name:  "neighbor and remote AS only",
			files: birdConf(peerSessionConfig),
			draft: configmap.Draft{Peers: []configmap.PeerDraft{{
				Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate,
				Neighbor: pointer("10.77.3.4"), RemoteAS: pointer(int64(7020)),
			}}},
			want: birdConf(with(peerSessionConfig, "10.77.3.3 as 702", "10.77.3.4 as 7020")),
		},
		{
			name:  "channel filter override beside the template, new channel block",
			files: birdConf(channelOverrideConfig),
			draft: configmap.Draft{Peers: []configmap.PeerDraft{
				channelPeerDraft("AS8881_SR3_V4", configmap.ChannelDraft{Family: "ipv4", Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "upstream_export"}}),
				channelPeerDraft("AS8881_SR3_V6", configmap.ChannelDraft{Family: "ipv6", Import: filterNone}),
			}},
			want: birdConf(with(channelOverrideConfig,
				"keep filtered on; };", "keep filtered on; export filter upstream_export; };",
				"2001:db8:11::2 as 8881;\n", "2001:db8:11::2 as 8881;\n  ipv6 {\n    import none;\n  };\n")),
		},
		{
			name: "create peers in the template file and the entry file, delete a peer",
			files: map[string]string{
				"bird.conf":      "include \"ritter.conf\";\ninclude \"old.conf\";\ninclude \"untouched.conf\";\n",
				"ritter.conf":    ritterTemplateConfig,
				"old.conf":       "protocol bgp iBGP_OLD from ritter {\n  neighbor 10.99.0.2 as 197269;\n}\n",
				"untouched.conf": "router id 10.99.0.1;\n",
			},
			draft: configmap.Draft{Peers: []configmap.PeerDraft{
				{
					Name: "iBGP_NEW", Kind: configmap.ChangeCreate, Template: "ritter",
					Neighbor: pointer("10.99.0.9"), RemoteAS: pointer(int64(197269)), SourceAddress: pointer("10.99.0.8"),
					Channels: []configmap.ChannelDraft{{Family: "ipv4", Import: filterNone}},
				},
				{Name: "iBGP_OLD", Kind: configmap.ChangeDelete},
				{Name: "STANDALONE_V4", Kind: configmap.ChangeCreate, Neighbor: pointer("10.99.10.10"), RemoteAS: pointer(int64(197269)), Password: pointer("router-secret")},
			}},
			want: map[string]string{
				"bird.conf":      "include \"ritter.conf\";\ninclude \"old.conf\";\ninclude \"untouched.conf\";\n\nprotocol bgp STANDALONE_V4 {\n  neighbor 10.99.10.10 as 197269;\n  password \"router-secret\";\n}\n",
				"ritter.conf":    ritterTemplateConfig + "\nprotocol bgp iBGP_NEW from ritter {\n  neighbor 10.99.0.9 as 197269;\n  source address 10.99.0.8;\n  ipv4 {\n    import none;\n  };\n}\n",
				"old.conf":       "",
				"untouched.conf": "router id 10.99.0.1;\n",
			},
		},
		{
			name:  "password literal only",
			files: birdConf(passwordConfig),
			draft: configmap.Draft{Peers: []configmap.PeerDraft{{Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: pointer("new-secret")}}},
			want:  birdConf(with(passwordConfig, `"old-secret"`, `"new-secret"`)),
		},
		{
			name:  "sets, communities and static routes",
			files: birdConf(defineConfig),
			draft: configmap.Draft{
				PrefixSets: []configmap.SetDraft{{Name: "CUSTOMER_NETS", Kind: configmap.ChangeUpdate, Entries: []string{"203.0.113.0/24", "198.51.100.0/24{24,25}"}}},
				Communities: []configmap.CommunityDraft{
					{Name: "BLACKHOLE", Kind: configmap.ChangeUpdate, Value: "(65535, 777)"},
					{Name: "ORPHAN_TAG", Kind: configmap.ChangeDelete},
				},
				ASSets: []configmap.SetDraft{{Name: "CUSTOMER_AS", Kind: configmap.ChangeCreate, Entries: []string{"64500", "64501..64510"}}},
				StaticRoutes: []configmap.StaticRouteDraft{
					{Protocol: "AS197269_PI4", Kind: configmap.ChangeUpdate, Prefix: "198.51.100.0/24", Action: configmap.StaticRouteProhibit},
					{Protocol: "AS197269_PI4", Kind: configmap.ChangeCreate, Prefix: "203.0.113.0/24", Action: configmap.StaticRouteVia, NextHop: "10.77.3.2"},
				},
			},
			want: birdConf(with(defineConfig,
				"define CUSTOMER_NETS = [ 192.0.2.0/24, 198.51.100.0/24 ];", "define CUSTOMER_AS = [ 64500, 64501..64510 ];\ndefine CUSTOMER_NETS = [ 203.0.113.0/24, 198.51.100.0/24{24,25} ];",
				"(65535, 666)", "(65535, 777)",
				"define ORPHAN_TAG = (65535, 999);\n\n", "",
				"198.51.100.0/24 blackhole;", "198.51.100.0/24 prohibit;",
				"  route 198.51.100.0/25 blackhole;\n", "  route 198.51.100.0/25 blackhole;\n  route 203.0.113.0/24 via 10.77.3.2;\n")),
		},
		{
			name:  "static route aliases keep the verb",
			files: birdConf(defineConfig),
			draft: configmap.Draft{StaticRoutes: []configmap.StaticRouteDraft{
				{Protocol: "AS197269_PI4", Kind: configmap.ChangeUpdate, Prefix: "198.51.100.0/24", Action: configmap.StaticRouteReject},
				{Protocol: "AS197269_PI4", Kind: configmap.ChangeUpdate, Prefix: "198.51.100.0/25", Action: configmap.StaticRouteDrop},
			}},
			want: birdConf(with(defineConfig,
				"198.51.100.0/24 blackhole;", "198.51.100.0/24 reject;",
				"198.51.100.0/25 blackhole;", "198.51.100.0/25 drop;")),
		},
		{
			name:  "rpki and bmp values",
			files: birdConf(serverConfig),
			draft: configmap.Draft{
				RPKIServers: []configmap.RPKIServerDraft{{Kind: configmap.ChangeUpdate, Host: pointer("10.99.0.31"), Port: pointer(int64(3324)), Retry: pointer(int64(120)), Refresh: pointer(int64(1200)), Expire: pointer(int64(86400))}},
				BMPStations: []configmap.BMPStationDraft{{Kind: configmap.ChangeUpdate, Address: pointer("192.0.2.21"), Port: pointer(int64(1791)), TxBufferLimit: pointer(int64(128))}},
			},
			want: birdConf(with(serverConfig,
				"remote 10.99.0.30 port 3323", "remote 10.99.0.31 port 3324",
				"retry keep 90", "retry keep 120", "refresh keep 900", "refresh keep 1200", "expire keep 172800", "expire keep 86400",
				"ip 192.0.2.20 port 1790", "ip 192.0.2.21 port 1791", "limit 64", "limit 128")),
		},
		{
			name:  "new bmp station block",
			files: birdConf(serverConfig),
			draft: configmap.Draft{BMPStations: []configmap.BMPStationDraft{{
				Name:          "collector",
				Kind:          configmap.ChangeCreate,
				Address:       pointer("192.0.2.30"),
				Port:          pointer(int64(1790)),
				PrePolicy:     pointer(true),
				PostPolicy:    pointer(true),
				TxBufferLimit: pointer(int64(128)),
			}}},
			want: birdConf(serverConfig + `
protocol bmp collector {
  station address ip 192.0.2.30 port 1790;
  monitoring rib in pre_policy;
  monitoring rib in post_policy;
  tx buffer limit 128;
}
`),
		},
		{
			name:  "new rpki server binding declared ROA tables",
			files: birdConf(rpkiTableConfig),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Name: "RTR_LAB", Kind: configmap.ChangeCreate,
				Host: pointer("192.0.2.30"), Port: pointer(int64(3323)),
				Retry: pointer(int64(90)), Refresh: pointer(int64(900)), Expire: pointer(int64(172800)),
				ROA4Table: pointer("r4"), ROA6Table: pointer("r6"),
			}}},
			want: birdConf(rpkiTableConfig + `
protocol rpki RTR_LAB {
  roa4 { table r4; };
  roa6 { table r6; };
  remote 192.0.2.30 port 3323;
  retry keep 90;
  refresh keep 900;
  expire keep 172800;
}
`),
		},
		{
			name:  "router id",
			files: birdConf(routerConfig),
			draft: configmap.Draft{RouterID: pointer("10.99.0.9")},
			want:  birdConf(with(routerConfig, "router id 10.99.0.1", "router id 10.99.0.9")),
		},
	}
}
