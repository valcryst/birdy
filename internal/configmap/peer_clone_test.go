package configmap_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// cloneSourceConfig is a peer the way the lab writes them: the template holds the
// policies and the next hop, the block holds its own neighbor, password and the
// import keep filtered the model has no field for.
const cloneSourceConfig = `filter upstream_in { accept; }

template bgp versatel {
  local as 197269;
  graceful restart;
  ipv4 {
    import filter upstream_in;
    export all;
    next hop self;
  };
  ipv6 {
    import filter upstream_in;
    export all;
    next hop self;
  };
}

protocol bgp AS8881_SR3_V4 from versatel {
  source address 10.77.1.1; # loopback of the lab container
  neighbor 10.77.1.2 as 8881;
  password "old-secret";
  ipv4 { import keep filtered on; };
}
`

const clonedPeerBlock = `protocol bgp AS8881_SR3_V5 from versatel {
  source address 10.77.1.1; # loopback of the lab container
  neighbor 10.77.1.3 as 8881;
  ipv4 { import keep filtered on; };
}`

func TestClonePeerDraft_CopiesTheSourceBlockForANewNameAndNeighbor(t *testing.T) {
	parsed, root := parseConfigFiles(t, birdConf(cloneSourceConfig))

	change := configmap.ClonePeerDraft(configmap.PeerCloneRequest{
		Source: "AS8881_SR3_V4", Name: "AS8881_SR3_V5", Neighbor: "10.77.1.3",
	})

	want := configmap.PeerDraft{
		Name: "AS8881_SR3_V5", Kind: configmap.ChangeCreate,
		CloneSource: pointer("AS8881_SR3_V4"), Neighbor: pointer("10.77.1.3"),
	}
	if !reflect.DeepEqual(change, want) {
		t.Errorf("clone draft = %+v; want %+v", change, want)
	}

	candidate := applyDraft(t, parsed, root, configmap.Draft{Peers: []configmap.PeerDraft{change}})

	wantFile := cloneSourceConfig + "\n" + clonedPeerBlock + "\n"
	if got := candidate["bird.conf"]; got != wantFile {
		t.Errorf("candidate bird.conf:\n%s\nwant:\n%s", got, wantFile)
	}
	assertCandidateParsesInBird(t, candidate["bird.conf"])
}

func TestClonePeerDraft_RefusesBlocksTheCopyCannotCarry(t *testing.T) {
	peer := func(body string) string {
		return `template bgp versatel {
  local as 197269;
  ipv4 { import all; export all; };
}

protocol bgp AS8881_SR3_V4 from versatel {
` + body + `
}
`
	}
	cloneName, cloneNeighbor := "AS8881_SR3_V5", "10.77.1.3"
	tests := []struct {
		name     string
		config   string
		files    map[string]string
		target   string
		neighbor string
		want     string
	}{
		{
			name:   "standalone block",
			config: "protocol bgp AS8881_SR3_V4 {\n  local as 197269;\n  neighbor 10.77.1.2 as 8881;\n}\n",
			want:   "the block declares from no template bgp block; birdy clones only blocks that follow a template",
		},
		{
			name: "template with MD5",
			config: `template bgp versatel {
  local as 197269;
  authentication md5;
  ipv4 { import all; export all; };
}

protocol bgp AS8881_SR3_V4 from versatel {
  neighbor 10.77.1.2 as 8881;
  password "old-secret";
}
`,
			want: "the block or its template authenticates with MD5, which BIRD pairs with the password the copy leaves out",
		},
		{
			name:   "block without its own neighbor",
			config: peer("  ipv4 { import all; export all; };"),
			want:   "the block states no neighbor statement of its own, so the copy has no address to rewrite",
		},
		{
			name:   "neighbor range",
			config: peer("  neighbor range 10.77.0.0/16 as 8881;"),
			want:   "the neighbor statement names its address in a form the copy cannot rewrite",
		},
		{
			name:   "name already declared",
			config: peer("  neighbor 10.77.1.2 as 8881;\n  ipv4 { import all; export all; };"),
			target: "AS8881_SR3_V4",
			want:   "the config already declares this name",
		},
		{
			name:     "neighbor is not one address",
			config:   peer("  neighbor 10.77.1.2 as 8881;\n  ipv4 { import all; export all; };"),
			neighbor: "10.77.1.0/24",
			want:     "the value is not a single IPv4 or IPv6 address",
		},
		{
			name: "TCP-AO keys",
			config: peer(`  neighbor 10.77.1.2 as 8881;
  authentication ao;
  keys {
    key {
      id 1;
      secret "shared";
      algorithm hmac sha256;
    };
  };`),
			want: "the block carries TCP-AO key material, whose secret a copy would share",
		},
		{
			name: "include inside the block",
			files: map[string]string{
				"bird.conf": peer(`  neighbor 10.77.1.2 as 8881;
  password "old-secret";
  include "auth.conf";`),
				"auth.conf": "authentication md5;\n",
			},
			want: "the block contains an include, whose statements BIRD splices in where it stands; a copy neither rewrites them nor cuts their secrets out",
		},
		{
			name: "template derived from another template",
			config: `template bgp base {
  authentication md5;
}

template bgp versatel from base {
  local as 197269;
  ipv4 { import all; export all; };
}

protocol bgp AS8881_SR3_V4 from versatel {
  neighbor 10.77.1.2 as 8881;
  password "old-secret";
}
`,
			want: "birdy cannot read the authentication of the block or its template in full, so a copy cannot tell whether leaving the password out breaks MD5",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := test.files
			if files == nil {
				files = birdConf(test.config)
			}
			parsed, _ := parseConfigFiles(t, files)
			target, neighbor := cloneName, cloneNeighbor
			if test.target != "" {
				target = test.target
			}
			if test.neighbor != "" {
				neighbor = test.neighbor
			}

			edits, err := configmap.ApplyDraft(parsed, configmap.Draft{Peers: []configmap.PeerDraft{
				configmap.ClonePeerDraft(configmap.PeerCloneRequest{
					Source: "AS8881_SR3_V4", Name: target, Neighbor: neighbor,
				}),
			}})

			refusal := &configmap.UpdateError{}
			if !errors.As(err, &refusal) {
				t.Fatalf("ApplyDraft = %v, %v; want a refusal", edits, err)
			}
			if edits != nil {
				t.Errorf("ApplyDraft returned %d edits; want none", len(edits))
			}
			if len(refusal.Blocked) != 1 || refusal.Blocked[0].Reason != test.want {
				t.Errorf("blocked = %v; want the one reason %q", refusal.Blocked, test.want)
			}
		})
	}
}

// assertCandidateParsesInBird runs bird -p over the candidate when
// BIRDY_TEST_BIRD_BINARY names a checker, the variable the candidate gates use.
func assertCandidateParsesInBird(t *testing.T, content string) {
	t.Helper()
	bin := os.Getenv("BIRDY_TEST_BIRD_BINARY")
	if bin == "" {
		return
	}
	path := filepath.Join(t.TempDir(), "bird.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the candidate: %v", err)
	}
	if out, err := exec.Command(bin, "-p", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("bird -p rejected the cloned candidate: %v\n%s", err, out)
	}
}
