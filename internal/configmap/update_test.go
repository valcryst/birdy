package configmap_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
)

// verizonPeerFiles is the shape of the lab's hand-written peer files: a template that
// carries the session options, the filters it names and a peer that overrides a
// channel option of its own.
func verizonPeerFiles() map[string]string {
	return map[string]string{
		"bird.conf":          verizonPeerEntry,
		"bgp.d/verizon.conf": verizonPeerConfig,
	}
}

func TestApplyDraftPeerNeighbor_WritesOnlyThoseTokens(t *testing.T) {
	parsed, root := parseConfigFiles(t, verizonPeerFiles())

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		Peers: []configmap.PeerDraft{{
			Name:     "AS702_SR3_V4",
			Kind:     configmap.ChangeUpdate,
			Neighbor: pointer("10.77.3.4"),
			RemoteAS: pointer(int64(7020)),
		}},
	})

	if got := candidate["bgp.d/verizon.conf"]; got != verizonPeerChanged {
		t.Errorf("peer file after the draft:\n%s\nwant:\n%s", got, verizonPeerChanged)
	}
	projection := configmap.ProjectConfig(candidateConfig(t, candidate))
	peer := projection.Peers[0]
	if got, want := peer.RemoteAS.Value, "7020"; got != want {
		t.Errorf("remote AS after the draft = %q, want %q", got, want)
	}
	if got, want := peer.SourceAddress.Value, "10.77.3.1"; got != want {
		t.Errorf("source address after the draft = %q, want %q", got, want)
	}
	if got, want := peer.Multihop.Value, "2"; got != want {
		t.Errorf("inherited multihop after the draft = %q, want %q", got, want)
	}
	assertKeepFilteredPreserved(t, peer.Channels[0])
}

// assertKeepFilteredPreserved checks the option birdy cannot model is still where it
// stood, so the draft did not quietly drop it.
func assertKeepFilteredPreserved(t *testing.T, channel configmap.Channel) {
	t.Helper()
	if got, want := len(channel.Unsupported), 1; got != want {
		t.Fatalf("channel unsupported = %d, want %d: %v", got, want, channel.Unsupported)
	}
	if got, want := channel.Unsupported[0].Text, "import keep filtered on"; got != want {
		t.Errorf("channel unsupported = %q, want %q", got, want)
	}
	if got, want := channel.Unsupported[0].Span.Start.Line, 23; got != want {
		t.Errorf("import keep filtered line = %d, want %d", got, want)
	}
}

func TestApplyDraftPeerChannelFilter_OverridesTheTemplateInPlace(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": channelConfig})

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		Peers: []configmap.PeerDraft{
			{
				Name: "AS8881_SR3_V4",
				Kind: configmap.ChangeUpdate,
				Channels: []configmap.ChannelDraft{{
					Family: "ipv4",
					Export: &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: "upstream_export"},
				}},
			},
			{
				Name: "AS8881_SR3_V6",
				Kind: configmap.ChangeUpdate,
				Channels: []configmap.ChannelDraft{{
					Family: "ipv6",
					Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone},
				}},
			},
		},
	})

	if got := candidate["bird.conf"]; got != channelConfigChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, channelConfigChanged)
	}
}

func TestApplyDraftCreatesAndDeletesPeers(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{
		"bird.conf":         entryConfig,
		"bgp.d/ritter.conf": ritterTemplateConfig,
		"bgp.d/old.conf":    oldPeerConfig,
	})

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		Peers: []configmap.PeerDraft{
			{
				Name:          "iBGP_NEW",
				Kind:          configmap.ChangeCreate,
				Template:      "ritter",
				Neighbor:      pointer("10.99.0.9"),
				RemoteAS:      pointer(int64(197269)),
				SourceAddress: pointer("10.99.0.8"),
				Channels: []configmap.ChannelDraft{{
					Family: "ipv4",
					Import: &configmap.ChannelFilterRef{Mode: configmap.FilterNone},
				}},
			},
			{Name: "iBGP_OLD", Kind: configmap.ChangeDelete},
			{
				Name:     "STANDALONE_V4",
				Kind:     configmap.ChangeCreate,
				Neighbor: pointer("10.99.10.10"),
				RemoteAS: pointer(int64(197269)),
				Password: pointer("router-secret"),
			},
		},
	})

	if got := candidate["bgp.d/ritter.conf"]; got != ritterTemplateChanged {
		t.Errorf("template file after the draft:\n%s\nwant:\n%s", got, ritterTemplateChanged)
	}
	if got := candidate["bgp.d/old.conf"]; got != "" {
		t.Errorf("deleted peer file = %q, want an empty file", got)
	}
	if got := candidate["bird.conf"]; got != entryConfigChanged {
		t.Errorf("entry file after the draft:\n%s\nwant:\n%s", got, entryConfigChanged)
	}
}

// refusalCase is one draft the updater has to refuse, with the reason a form shows.
type refusalCase struct {
	name   string
	files  map[string]string
	draft  configmap.Draft
	reason string
}

// refusalCases lists every refusal the updater has to make, peer changes first and
// the other rubrics behind them.
func refusalCases() []refusalCase {
	return append(peerRefusalCases(), rubricRefusalCases()...)
}

func peerRefusalCases() []refusalCase {
	return []refusalCase{
		{
			name:   "peer the config does not declare",
			files:  map[string]string{"bird.conf": verizonPeerConfig},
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
			name:   "policy body that is filter code",
			files:  map[string]string{"bird.conf": "filter upstream_import {\n  accept;\n}\n"},
			draft:  configmap.Draft{Policies: []configmap.PolicyDraft{{Name: "upstream_import", Kind: configmap.ChangeUpdate}}},
			reason: "birdy never writes filter code; a policy can only be deleted",
		},
	}
}

// TestApplyDraftPeerPassword_RewritesOnlyTheLiteral keeps the statement a password
// change has to pair with, and the neighbor statement beside it, byte for byte.
func TestApplyDraftPeerPassword_RewritesOnlyTheLiteral(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": passwordPeerConfig})

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		Peers: []configmap.PeerDraft{{
			Name:     "AS702_SR3_V4",
			Kind:     configmap.ChangeUpdate,
			Password: pointer("new-secret"),
		}},
	})

	if got := candidate["bird.conf"]; got != passwordPeerChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, passwordPeerChanged)
	}
	peer := configmap.ProjectConfig(candidateConfig(t, candidate)).Peers[0]
	if got, want := peer.Password.Value, `"new-secret"`; got != want {
		t.Errorf("password after the draft = %q, want %q", got, want)
	}
	if got, want := peer.Neighbor.Value, "10.77.3.3"; got != want {
		t.Errorf("neighbor after the draft = %q, want %q", got, want)
	}
}

func TestApplyDraftRefusesChangesItCannotWriteExactly(t *testing.T) {
	for _, test := range refusalCases() {
		t.Run(test.name, func(t *testing.T) {
			parsed, _ := parseConfigFiles(t, test.files)

			edits, err := configmap.ApplyDraft(parsed, test.draft)

			if edits != nil {
				t.Errorf("edits = %v, want none for a refused draft", edits)
			}
			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) {
				t.Fatalf("ApplyDraft error = %v, want an UpdateError", err)
			}
			assertBlockerReason(t, refusal.Blocked, test.reason)
		})
	}
}

func assertBlockerReason(t *testing.T, blocked []configmap.DraftBlocker, reason string) {
	t.Helper()
	for _, blocker := range blocked {
		if blocker.Reason == reason {
			return
		}
	}
	t.Fatalf("blocked = %v, want one with reason %q", blocked, reason)
}

func TestApplyDraftSetsCommunitiesAndStaticRoutes(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": defineConfig})

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		PrefixSets: []configmap.SetDraft{{
			Name:    "CUSTOMER_NETS",
			Kind:    configmap.ChangeUpdate,
			Entries: []string{"203.0.113.0/24", "198.51.100.0/24{24,25}"},
		}},
		Communities: []configmap.CommunityDraft{
			{Name: "BLACKHOLE", Kind: configmap.ChangeUpdate, Value: "(65535, 777)"},
			{Name: "ORPHAN_TAG", Kind: configmap.ChangeDelete},
		},
		ASSets: []configmap.SetDraft{{
			Name:    "CUSTOMER_AS",
			Kind:    configmap.ChangeCreate,
			Entries: []string{"64500", "64501..64510"},
		}},
		StaticRoutes: []configmap.StaticRouteDraft{
			{
				Protocol: "AS197269_PI4",
				Kind:     configmap.ChangeUpdate,
				Prefix:   "198.51.100.0/24",
				Action:   configmap.StaticRouteProhibit,
			},
			{
				Protocol: "AS197269_PI4",
				Kind:     configmap.ChangeCreate,
				Prefix:   "203.0.113.0/24",
				Action:   configmap.StaticRouteVia,
				NextHop:  "10.77.3.2",
			},
		},
	})

	if got := candidate["bird.conf"]; got != defineConfigChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, defineConfigChanged)
	}
}

func TestApplyDraftRPKIAndBMPProtocols_RewriteTheirValues(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": serverConfig})

	candidate := applyDraft(t, parsed, root, configmap.Draft{
		RPKIServers: []configmap.RPKIServerDraft{{
			Name:  "",
			Kind:  configmap.ChangeUpdate,
			Host:  pointer("10.99.0.31"),
			Port:  pointer(int64(3324)),
			Retry: pointer(int64(120)),
		}},
		BMPStations: []configmap.BMPStationDraft{{
			Name:          "",
			Kind:          configmap.ChangeUpdate,
			Address:       pointer("192.0.2.21"),
			Port:          pointer(int64(1791)),
			TxBufferLimit: pointer(int64(128)),
		}},
	})

	if got := candidate["bird.conf"]; got != serverConfigChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, serverConfigChanged)
	}
}

func TestApplyDraftRouterID_RewritesTheGlobalSetting(t *testing.T) {
	parsed, root := parseConfigFiles(t, map[string]string{"bird.conf": routerConfig})

	candidate := applyDraft(t, parsed, root, configmap.Draft{RouterID: pointer("10.99.0.9")})

	if got := candidate["bird.conf"]; got != routerConfigChanged {
		t.Errorf("config after the draft:\n%s\nwant:\n%s", got, routerConfigChanged)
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

// applyDraft writes one draft into the candidate file set and returns the candidate
// bytes per config-relative path. A candidate with a diagnostic fails the test: the
// updater's edits must produce a config BIRD reads.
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

// candidateConfig is the parsed candidate a projection reads, so a test can check what
// the written bytes mean to birdy's model.
func candidateConfig(t *testing.T, files map[string]string) *birdcfg.ParsedConfig {
	t.Helper()
	parsed := &birdcfg.ParsedConfig{}
	for _, name := range sortedPaths(files) {
		file, diagnostics := birdcfg.ParseFile(filepath.Join("/candidate", name), files[name])
		if len(diagnostics) != 0 {
			t.Fatalf("ParseFile(%q) reported %v", name, diagnostics)
		}
		parsed.Files = append(parsed.Files, file)
	}
	parsed.Root = parsed.Files[0]
	return parsed
}

func sortedPaths(files map[string]string) []string {
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	return paths
}

func pointer[T any](value T) *T {
	return &value
}
