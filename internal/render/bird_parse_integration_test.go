//go:build integration

package render

import (
	"context"
	"os"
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
