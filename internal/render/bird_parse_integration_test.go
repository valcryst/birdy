//go:build integration

package render

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

// representativeInputs covers the generated sections a BIRD release must parse:
// RTR with a pinned protocol version, every ROV mode and export transforms
// (prepend, communities, drain). BIRDY_TEST_BIRD_BINARY selects the checker
// (default "bird"), so the same models can be fed to a 2.x and a 3.x build.
func representativeInputs() map[string]Input {
	full := fullInput()
	pinned := rtr()
	pinned.Host, pinned.MaxVersion = "192.0.2.53", 1
	full.RPKIServers = []store.RPKIServer{pinned}

	transforms := baseInput()
	transforms.PrefixSets = bogonSets()
	exp := ebgpPeer()
	exp.PrependCount, exp.Drained = 2, true
	exp.ExportCommunities = "65000:666\n65551:1:2"
	exportMine := store.Policy{ID: 2, Name: "EXPORT_MINE", Direction: store.DirExport, AnnounceEverything: true}
	exp.ExportPolicies = []store.Policy{exportMine}
	exp.ImportPolicies = []store.Policy{sanityPolicy()}
	transforms.Policies = []store.Policy{sanityPolicy(), exportMine}
	transforms.Peers = []store.Peer{exp}

	out := map[string]Input{"full model": full, "export transforms": transforms}
	for _, mode := range []string{store.ROVLog, store.ROVReject} {
		in := baseInput()
		in.PrefixSets = bogonSets()
		srv := rtr()
		srv.Host = "192.0.2.53"
		in.RPKIServers = []store.RPKIServer{srv}
		pol := rovPolicy(mode)
		in.Policies = []store.Policy{pol}
		p := ebgpPeer()
		p.ImportPolicies = []store.Policy{pol}
		in.Peers = []store.Peer{p}
		out["rov "+mode] = in
	}
	return out
}

func TestIntegrationRepresentativeOutputParsesInBird(t *testing.T) {
	bin := os.Getenv("BIRDY_TEST_BIRD_BINARY")
	if bin == "" {
		bin = "bird"
	}
	for name, in := range representativeInputs() {
		t.Run(name, func(t *testing.T) {
			cfg := mustRender(t, in)
			res := Check(context.Background(), bin, cfg)
			if res.Skipped != "" {
				t.Skipf("bird not available: %s", res.Skipped)
			}
			if !res.OK {
				t.Fatalf("bird -p rejected the %s:\n%s\n\n--- config ---\n%s", name, res.Output, cfg)
			}
		})
	}
}

// structuredPrelude declares every symbol a structured policy binds, so the test
// renders the same shape an Adaptive config carries: no birdy-generated defines,
// only what the operator's own file holds.
const structuredPrelude = `router id 192.0.2.1;
log stderr all;
define BOGONS_V4 = [ 10.0.0.0/8+, 192.0.2.0/24+ ];
define BOGONS_V6 = [ fc00::/7+ ];
define BOGON_ASNS = [ 64496..64511 ];
define ORIGIN_ASNS = [ 64500, 64501 ];
define CUSTOMER_V4 = [ 203.0.113.0/24 ];
define ANNOUNCE_V4 = [ 198.51.100.0/24 ];
define ANNOUNCE_V6 = [ 2001:db8::/32 ];
define FROM_CUSTOMER = (64500, 1, 3000);
define RPKI_INVALID = (64500, 2, 1);
define NO_EXPORT = (65535, 65281);
define ANNOUNCE_TAG = (64500, 100);
roa4 table rpki4;
roa6 table rpki6;
ipv4 table check4;
ipv6 table check6;
`

// structuredFilters renders one import and one export policy that use every
// binding, plus the pipes that bind the filters to a channel of their family.
// Attaching them matters: BIRD resolves a filter's symbols and its prefix-set
// operands where it is used, not where it is declared.
func structuredFilters(t *testing.T) string {
	t.Helper()
	importFilters, err := RenderStructuredPolicy(structuredImportSpec())
	if err != nil {
		t.Fatalf("render the import policy: %v", err)
	}
	exportFilters, err := RenderStructuredPolicy(structuredExportSpec())
	if err != nil {
		t.Fatalf("render the export policy: %v", err)
	}
	var b strings.Builder
	b.WriteString(structuredPrelude)
	for _, f := range append(importFilters, exportFilters...) {
		b.WriteString(f.Source)
	}
	fmt.Fprintf(&b, "protocol pipe p4 { table check4; peer table master4; import filter %s; export filter %s; }\n",
		policyFilter(t, importFilters, "ipv4").Name, policyFilter(t, exportFilters, "ipv4").Name)
	fmt.Fprintf(&b, "protocol pipe p6 { table check6; peer table master6; import filter %s; export filter %s; }\n",
		policyFilter(t, importFilters, "ipv6").Name, policyFilter(t, exportFilters, "ipv6").Name)
	b.WriteString("protocol device {}\n")
	return b.String()
}

func structuredImportSpec() StructuredPolicy {
	return StructuredPolicy{
		Name: "CUSTOMER_IN", Direction: store.DirImport,
		DefaultRoute: store.DefaultAccept,
		MinLenV4:     8, MaxLenV4: 24, MinLenV6: 12, MaxLenV6: 48,
		BogonSetV4: "BOGONS_V4", BogonSetV6: "BOGONS_V6",
		AcceptOnlySet: &store.PrefixSet{
			Name: "CUSTOMER_V4", Family: store.FamilyV4,
			Entries: []store.PrefixEntry{{Prefix: "203.0.113.0/24"}},
		},
		OriginASSet: "ORIGIN_ASNS",
		BogonASSet:  "BOGON_ASNS",
		ROATableV4:  "rpki4", ROATableV6: "rpki6", ROV: store.ROVLog,
		ROVLogTag: &store.CommunityDef{Name: "RPKI_INVALID", Large: true, A: 64500, B: 2, C: 1},
		LocalASN:  64500, RejectOwnASN: true,
		MaxASPathLen: 64, SetLocalPref: 200,
		MatchCommunities:         []store.CommunityDef{{Name: "NO_EXPORT", A: 65535, B: 65281}},
		AddCommunities:           []store.CommunityDef{{Name: "ANNOUNCE_TAG", A: 64500, B: 100}},
		RemoveCommunities:        []store.CommunityDef{{Large: true, A: 64500, B: 1, C: 9}},
		RoleTags:                 []store.CommunityDef{{Name: "FROM_CUSTOMER", Large: true, A: 64500, B: 1, C: 3000}},
		ClearStandardCommunities: true,
		ClearLargeCommunities:    true,
	}
}

func structuredExportSpec() StructuredPolicy {
	return StructuredPolicy{
		Name: "CUSTOMER_OUT", Direction: store.DirExport,
		BogonSetV4: "BOGONS_V4", BogonSetV6: "BOGONS_V6",
		AnnounceDefault: true,
		AnnounceSets: []store.PrefixSet{
			{Name: "ANNOUNCE_V4", Family: store.FamilyV4, Entries: []store.PrefixEntry{{Prefix: "198.51.100.0/24"}}},
			{Name: "ANNOUNCE_V6", Family: store.FamilyV6, Entries: []store.PrefixEntry{{Prefix: "2001:db8::/32"}}},
		},
		RoleTags:         []store.CommunityDef{{Name: "FROM_CUSTOMER", Large: true, A: 64500, B: 1, C: 3000}},
		MatchCommunities: []store.CommunityDef{{Name: "NO_EXPORT", A: 65535, B: 65281}},
		AddCommunities:   []store.CommunityDef{{Name: "ANNOUNCE_TAG", A: 64500, B: 100}},
		RemoveCommunities: []store.CommunityDef{
			{Large: true, A: 64500, B: 1, C: 9},
		},
		ClearStandardCommunities: true,
		ClearLargeCommunities:    true,
	}
}

func TestIntegrationStructuredPolicyParsesInBird(t *testing.T) {
	bin := os.Getenv("BIRDY_TEST_BIRD_BINARY")
	if bin == "" {
		bin = "bird"
	}
	cfg := structuredFilters(t)
	res := Check(context.Background(), bin, cfg)
	if res.Skipped != "" {
		t.Skipf("bird not available: %s", res.Skipped)
	}
	if !res.OK {
		t.Fatalf("bird -p rejected the structured policy config:\n%s\n\n--- config ---\n%s", res.Output, cfg)
	}

	// The filters read the bound symbols; without one of them BIRD has to refuse
	// the config. Otherwise the renderer could emit a filter whose check silently
	// does nothing.
	missing := strings.Replace(cfg, "define BOGONS_V4 = [ 10.0.0.0/8+, 192.0.2.0/24+ ];\n", "", 1)
	res = Check(context.Background(), bin, missing)
	if res.OK {
		t.Fatalf("bird -p accepted a config without the BOGONS_V4 define:\n%s", missing)
	}
	if !strings.Contains(res.Output, "CF_SYM_UNDEFINED") {
		t.Errorf("the refusal is not the undefined symbol: %s", res.Output)
	}

	// A selected named community has to be used as its symbol; without the
	// definition the filter must not parse.
	missingCommunity := strings.Replace(cfg, "define FROM_CUSTOMER = (64500, 1, 3000);\n", "", 1)
	res = Check(context.Background(), bin, missingCommunity)
	if res.OK {
		t.Fatalf("bird -p accepted a config without the FROM_CUSTOMER define:\n%s", missingCommunity)
	}
	if !strings.Contains(res.Output, "CF_SYM_UNDEFINED") {
		t.Errorf("the community refusal is not the undefined symbol: %s", res.Output)
	}
}
