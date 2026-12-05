package configmap_test

import (
	"errors"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
)

var filterNone = &configmap.ChannelFilterRef{Mode: configmap.FilterNone}

type writeCase struct {
	name  string
	files map[string]string
	draft configmap.Draft
	want  map[string]string
}

type refusalCase struct {
	name   string
	files  map[string]string
	draft  configmap.Draft
	reason string
}

func birdConf(src string) map[string]string {
	return map[string]string{"bird.conf": src}
}

func channelPeerDraft(name string, channel configmap.ChannelDraft) configmap.PeerDraft {
	return configmap.PeerDraft{Name: name, Kind: configmap.ChangeUpdate, Channels: []configmap.ChannelDraft{channel}}
}

func channelDraftFor(peer string, channel configmap.ChannelDraft) configmap.Draft {
	return configmap.Draft{Peers: []configmap.PeerDraft{channelPeerDraft(peer, channel)}}
}

// runWriteCases compares every input file with its expectation, so a file missing from
// want must come out unchanged.
func runWriteCases(t *testing.T, cases []writeCase) {
	t.Helper()
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parsed, root := parseConfigFiles(t, test.files)

			candidate := applyDraft(t, parsed, root, test.draft)

			for path, original := range test.files {
				want, changed := test.want[path]
				if !changed {
					want = original
				}
				if got := candidate[path]; got != want {
					t.Errorf("%s after the draft:\n%s\nwant:\n%s", path, got, want)
				}
			}
		})
	}
}

func runRefusalCases(t *testing.T, cases []refusalCase) {
	t.Helper()
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, test.files)

			assertRefused(t, parsed, test.draft, test.reason)
		})
	}
}

// assertRefused demands no edits at all: a refused draft must not leave a half write.
func assertRefused(t *testing.T, parsed *birdcfg.ParsedConfig, draft configmap.Draft, reason string) {
	t.Helper()
	edits, err := configmap.ApplyDraft(parsed, draft)
	refusal := &configmap.UpdateError{}
	if !errors.As(err, &refusal) || len(edits) != 0 {
		t.Fatalf("ApplyDraft = %v, %v; want an UpdateError and no edits", edits, err)
	}
	for _, blocker := range refusal.Blocked {
		if blocker.Reason == reason {
			return
		}
	}
	t.Fatalf("blocked = %v, want one with reason %q", refusal.Blocked, reason)
}

func TestApplyDraftWritesOnlyTheRequestedBytes(t *testing.T) {
	runWriteCases(t, updateWriteCases())
}

func TestApplyDraftRefusesChangesItCannotWriteExactly(t *testing.T) {
	runRefusalCases(t, append(peerRefusalCases(), rubricRefusalCases()...))
}

func peerRefusalCases() []refusalCase {
	return []refusalCase{
		{
			name:   "peer the config does not declare",
			files:  birdConf(peerSessionConfig),
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "AS702_SR3_V6", Kind: configmap.ChangeUpdate, RemoteAS: pointer(int64(702))}}},
			reason: "the config has no protocol bgp or template bgp with this name",
		},
		{
			name:   "remote AS that names a symbol",
			files:  map[string]string{"bird.conf": "protocol bgp P {\n  neighbor 10.0.0.2 as OWNAS;\n}\n"},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, RemoteAS: pointer(int64(65000))}}},
			reason: "birdy's model stores the remote AS as a number; a symbolic reference is not resolved",
		},
		{
			name:   "neighbor with a sub-option birdy does not model",
			files:  map[string]string{"bird.conf": "protocol bgp P {\n  neighbor 10.0.0.2 as 65000 port 179;\n}\n"},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, RemoteAS: pointer(int64(65001))}}},
			reason: "birdy's peer model takes a neighbor address and an AS, not further neighbor sub-options",
		},
		{
			name: "switch the template sets",
			files: map[string]string{"bird.conf": `template bgp T {
  passive;
}

protocol bgp P from T {
  neighbor 10.0.0.2 as 65000;
}
`},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, Passive: pointer(false)}}},
			reason: "the template this peer declares from sets the same option",
		},
		{
			name: "password beside local TCP-AO keys",
			files: map[string]string{"bird.conf": `protocol bgp P {
  neighbor 10.0.0.2 as 65000;
  keys { key { id 1; secret "ao-secret"; }; };
}
`},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, Password: pointer("md5-secret")}}},
			reason: "the block or its template uses TCP-AO keys; birdy writes only a plain password statement",
		},
		{
			name: "password beside an inherited authentication option",
			files: map[string]string{"bird.conf": `template bgp T {
  authentication ao;
}

protocol bgp P from T {
  neighbor 10.0.0.2 as 65000;
}
`},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "P", Kind: configmap.ChangeUpdate, Password: pointer("md5-secret")}}},
			reason: "the block or its template declares an authentication option birdy does not write",
		},
		{
			name:   "new peer whose name is not a single word",
			files:  map[string]string{"bird.conf": "router id 10.99.0.1;\n"},
			draft:  configmap.Draft{Peers: []configmap.PeerDraft{{Name: "AS702 SR3", Kind: configmap.ChangeCreate, Neighbor: pointer("10.0.0.2"), RemoteAS: pointer(int64(65000))}}},
			reason: "the value is not a single word",
		},
	}
}

func rubricRefusalCases() []refusalCase {
	return []refusalCase{
		{
			name: "filter a channel still names",
			files: map[string]string{"bird.conf": `filter upstream_import {
  accept;
}

protocol bgp P {
  neighbor 10.0.0.2 as 65000;
  ipv4 { import filter upstream_import; };
}
`},
			draft:  configmap.Draft{Policies: []configmap.PolicyDraft{{Name: "upstream_import", Kind: configmap.ChangeDelete}}},
			reason: "a channel of the config still names this filter",
		},
		{
			name:   "set entry that does not classify as the set",
			files:  map[string]string{"bird.conf": "define CUSTOMER_NETS = [ 192.0.2.0/24 ];\n"},
			draft:  configmap.Draft{PrefixSets: []configmap.SetDraft{{Name: "CUSTOMER_NETS", Kind: configmap.ChangeUpdate, Entries: []string{"64500"}}}},
			reason: "the value is not an element of a prefix set or an AS set",
		},
		{
			name: "route of the other address family",
			files: map[string]string{"bird.conf": `protocol static AS197269_PI4 {
  ipv4;
  route 198.51.100.0/24 blackhole;
}
`},
			draft:  configmap.Draft{StaticRoutes: []configmap.StaticRouteDraft{{Protocol: "AS197269_PI4", Kind: configmap.ChangeCreate, Prefix: "2001:db8:100::/48", Action: configmap.StaticRouteBlackhole}}},
			reason: "the route's address family is not the one the protocol declares",
		},
		{
			name: "set whose value carries a comment",
			files: map[string]string{"bird.conf": `define CUSTOMER_NETS = [ 192.0.2.0/24, # keep this note
  198.51.100.0/24 ];
`},
			draft:  configmap.Draft{PrefixSets: []configmap.SetDraft{{Name: "CUSTOMER_NETS", Kind: configmap.ChangeUpdate, Entries: []string{"203.0.113.0/24"}}}},
			reason: "the statement carries a comment birdy would drop",
		},
		{
			name:   "filter body without statements the form posted",
			files:  map[string]string{"bird.conf": "filter upstream_import {\n  accept;\n}\n"},
			draft:  configmap.Draft{Policies: []configmap.PolicyDraft{{Name: "upstream_import", Kind: configmap.ChangeUpdate}}},
			reason: "a filter create or update needs the body to write",
		},
		{
			name:   "unnamed rpki update without an rpki protocol",
			files:  birdConf("router id 10.99.0.1;\n"),
			draft:  configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{Kind: configmap.ChangeUpdate, Host: pointer("10.99.0.31")}}},
			reason: "the config has no protocol of this type",
		},
		{
			name:   "unnamed rpki update with several rpki protocols",
			files:  birdConf("protocol rpki {\n  remote 10.99.0.30 port 3323;\n}\n\nprotocol rpki {\n  remote 10.99.0.31 port 3323;\n}\n"),
			draft:  configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{Kind: configmap.ChangeUpdate, Host: pointer("10.99.0.32")}}},
			reason: "the config has several blocks of this type and none of them is named",
		},
		{
			name:  "new bmp station under a name the config uses",
			files: birdConf("protocol bmp collector {\n  station address ip 192.0.2.20 port 1790;\n}\n"),
			draft: configmap.Draft{BMPStations: []configmap.BMPStationDraft{{
				Name: "collector", Kind: configmap.ChangeCreate, Address: pointer("192.0.2.30"), Port: pointer(int64(1790)),
			}}},
			reason: "the config already declares this name",
		},
		{
			name:  "new rpki server binding a table the config does not declare",
			files: birdConf(rpkiTableConfig),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Name: "RTR_LAB", Kind: configmap.ChangeCreate, Host: pointer("192.0.2.30"), Port: pointer(int64(3323)),
				ROA4Table: pointer("r9"),
			}}},
			reason: "the config declares no table with this name",
		},
		{
			name:  "new rpki server binding a table of another network type",
			files: birdConf("ipv4 table r4;\n"),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Name: "RTR_LAB", Kind: configmap.ChangeCreate, Host: pointer("192.0.2.30"), Port: pointer(int64(3323)),
				ROA4Table: pointer("r4"),
			}}},
			reason: "the name is declared for another network type",
		},
		{
			name:  "new rpki server without a channel",
			files: birdConf(rpkiTableConfig),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Name: "RTR_LAB", Kind: configmap.ChangeCreate, Host: pointer("192.0.2.30"), Port: pointer(int64(3323)),
			}}},
			reason: "a new protocol rpki block needs at least one roa4 or roa6 channel",
		},
		{
			name:  "update carrying a channel binding only a create writes",
			files: birdConf(serverConfig),
			draft: configmap.Draft{RPKIServers: []configmap.RPKIServerDraft{{
				Kind: configmap.ChangeUpdate, ROA4Table: pointer("r4"),
			}}},
			reason: "an update cannot carry a field only a create writes",
		},
	}
}

// parseConfigFiles parses a config tree from in-memory files and returns it with the
// directory the tree was written to, which the file set needs as its write root.
func parseConfigFiles(t *testing.T, files map[string]string) (*birdcfg.ParsedConfig, string) {
	t.Helper()
	root := t.TempDir()
	writeConfigFiles(t, root, files)
	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
	return parsed, root
}

// applyDraft returns the candidate bytes per config-relative path. A candidate with a
// diagnostic fails the test: the updater's edits must produce a config BIRD reads.
func applyDraft(t *testing.T, parsed *birdcfg.ParsedConfig, root string, draft configmap.Draft) map[string]string {
	t.Helper()
	edits, err := configmap.ApplyDraft(parsed, draft)
	if err != nil {
		t.Fatalf("ApplyDraft: %v", err)
	}
	set, err := birdcfg.BuildFileSet(parsed, root, edits)
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}
	candidate := set.Parse()
	if len(candidate.Diagnostics) != 0 {
		t.Fatalf("candidate reported %v", candidate.Diagnostics)
	}
	files := make(map[string]string, len(set.Files))
	for _, file := range set.Files {
		files[file.Path] = file.Content
	}
	return files
}

func pointer[T any](value T) *T {
	return &value
}
