package web

import (
	"errors"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/poller"
)

// The peer named templates shares its name with the literal route under /peers.
const adaptiveOverviewConf = `filter transit_in { accept; }

template bgp transit {
  local as 64500;
  multihop 2;
  ipv4 {
    import filter transit_in;
    export none;
  };
}

protocol bgp templates from transit {
  neighbor 192.0.2.2 as 64496;
}

protocol bgp edge_v6 {
  local as 64500;
  neighbor 2001:db8::2 as 64497;
  ipv6 {
    import none;
    export none;
  };
}

protocol bgp idle_v4 {
  local as 64500;
  neighbor 192.0.2.3 as 64498;
}
`

func TestAdaptivePeersOverviewTakesLiveColumnsFromBGPPollsOnly(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptiveOverviewConf)
	adoptValidAdaptiveConfig(t, env)
	env.fc.protocols = []birdc.ProtocolSummary{
		{Name: "templates", Proto: "BGP", State: "up", Since: "2026-07-08", Info: "Established"},
		{Name: "edge_v6", Proto: "BGP", State: "up", Since: "2026-07-08", Info: "Established"},
		{Name: "idle_v4", Proto: "device", State: "up", Since: "2026-07-08"},
	}
	env.fc.details["templates"] = birdc.ProtocolDetail{BGPState: "Established", SessionType: "internal AS4", NeighborAS: "64500", LocalAS: "64500", Channels: []birdc.ChannelDetail{
		{AFI: "ipv4", State: "UP", RoutesReported: true, RoutesImported: 42, RoutesFiltered: 7, RoutesExported: 4711},
	}}
	env.fc.details["edge_v6"] = birdc.ProtocolDetail{BGPState: "Established", SessionType: "external AS4", NeighborAS: "64497", LocalAS: "64500", Channels: []birdc.ChannelDetail{
		{AFI: "ipv6", State: "UP", RoutesReported: true},
	}}
	env.srv.poller.Run(cancelledCtx())

	page := env.do(t, "GET", "/peers", nil).Body.String()

	running := tableRowNaming(t, page, "templates")
	for _, want := range []string{
		`<a href="/peer/templates">templates</a>`,
		`<span class="chip chip-primary">ipv4</span>`,
		"192.0.2.2",
		`<span class="chip">AS64496</span>`,
		`<span class="badge badge-info" title="BIRD reports this session as internal.">iBGP</span>`,
		">42<", ">7<", ">4,711<", "Established",
	} {
		if !strings.Contains(running, want) {
			t.Errorf("row of the running peer lacks %q: %s", want, running)
		}
	}
	if strings.Contains(running, `href="/peers/templates"`) {
		t.Errorf("the session link must not land on the literal route under /peers: %s", running)
	}

	zero := tableRowNaming(t, page, "edge_v6")
	for _, want := range []string{
		`<a href="/peer/edge_v6">edge_v6</a>`,
		`<td class="num mono">0</td>`,
		adaptiveFilteredUnreportedCell,
		`<span class="badge badge-secondary" title="BIRD reports this session as external.">eBGP</span>`,
	} {
		if !strings.Contains(zero, want) {
			t.Errorf("row of the established peer lacks %q: %s", want, zero)
		}
	}

	device := tableRowNaming(t, page, "idle_v4")
	for _, want := range []string{">no live session<", "192.0.2.3", "AS64498", `<span class="text-muted">&mdash;</span>`} {
		if !strings.Contains(device, want) {
			t.Errorf("row of the block BIRD runs as a device protocol lacks %q: %s", want, device)
		}
	}
	if strings.Contains(device, `href="/peer/idle_v4"`) {
		t.Errorf("a device protocol is no peer session and must not be linked as one: %s", device)
	}
	if strings.Contains(device, ">iBGP<") || strings.Contains(device, ">eBGP<") {
		t.Errorf("a device protocol has no observed BGP role: %s", device)
	}
}

// adaptiveFilteredUnreportedCell is the template's rejected cell verbatim, so a
// change to its tooltip fails here.
const adaptiveFilteredUnreportedCell = `<span class="text-muted" title="birdy cannot tell a zero here from a count BIRD did not print">&mdash;</span>`

func TestAdaptivePeersOverviewClaimsNoSessionWithoutAPoll(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(env *testEnv)
	}{
		{
			name: "before the first poll",
			lose: func(env *testEnv) {
				env.srv.poller = poller.New(env.fc, env.store, time.Hour, env.srv.log)
			},
		},
		{
			name: "after a failed poll",
			lose: func(env *testEnv) {
				env.fc.protocolsErr = errors.New("bird: connection refused")
				env.srv.poller.Run(cancelledCtx())
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), adaptiveOverviewConf)
			adoptValidAdaptiveConfig(t, env)
			env.fc.protocols = append(env.fc.protocols, birdc.ProtocolSummary{
				Name: "templates", Proto: "BGP", State: "up", Since: "2026-07-08", Info: "Established",
			})
			env.fc.details["templates"] = birdc.ProtocolDetail{BGPState: "Established", Channels: []birdc.ChannelDetail{
				{AFI: "ipv4", State: "UP", RoutesReported: true, RoutesImported: 42, RoutesExported: 4711},
			}}
			env.srv.poller.Run(cancelledCtx())
			tc.lose(env)

			row := tableRowNaming(t, env.do(t, "GET", "/peers", nil).Body.String(), "templates")
			if !strings.Contains(row, ">unknown<") {
				t.Errorf("a row the poll did not read must say so: %s", row)
			}
			if !strings.Contains(row, "birdy has no successful poll, so it cannot say whether BIRD runs this peer or whether the session is iBGP or eBGP.") {
				t.Errorf("the role cell must not claim a poll it did not have: %s", row)
			}
			for _, unwanted := range []string{">no live session<", "4,711", ">42<", `href="/peer/templates"`} {
				if strings.Contains(row, unwanted) {
					t.Errorf("row claims %q without a successful poll: %s", unwanted, row)
				}
			}
		})
	}
}

func TestAdaptivePeersOverviewShowsOnlyReadableFileValues(t *testing.T) {
	const symbolicAS = "birdy's model stores the remote AS as a number; a symbolic reference is not resolved"
	const unresolvedTemplate = "the template this protocol declares from itself declares from another template, which birdy does not resolve"
	for _, tc := range []struct {
		name     string
		config   string
		peers    []string
		want     []string
		unwanted []string
	}{
		{
			name: "a symbolic AS stays readable",
			config: `define PEER_AS = 64496;

protocol bgp edge_sym {
  local as 64500;
  neighbor 192.0.2.2 as PEER_AS;
  ipv4 { import none; export none; };
}
`,
			peers:    []string{"edge_sym"},
			want:     []string{"192.0.2.2", `<span class="chip" title="` + html.EscapeString(symbolicAS) + `">PEER_AS</span>`},
			unwanted: []string{"ASPEER_AS"},
		},
		{
			name: "an AS expression the model cannot read stays unshown",
			config: `protocol bgp edge_parens {
  local as 64500;
  neighbor 192.0.2.2 as (64496);
  ipv4 { import none; export none; };
}
`,
			peers:    []string{"edge_parens"},
			want:     []string{"192.0.2.2", `<span class="text-muted" title="` + html.EscapeString(symbolicAS) + `">&mdash;</span>`},
			unwanted: []string{">("},
		},
		{
			name: "a channel the model does not parse marks the AFI column",
			config: `protocol bgp edge_mcast {
  local as 64500;
  neighbor 192.0.2.2 as 64496;
  ipv4 multicast { import none; export none; };
}
`,
			peers: []string{"edge_mcast"},
			want: []string{
				`<span class="chip" title="birdy has no model object for this statement">?</span>`,
			},
			unwanted: []string{`<span class="chip chip-primary">`},
		},
		{
			name: "unresolved template inheritance claims nothing",
			config: `template bgp transit_base {
  local as 64500;
  neighbor 192.0.2.4 as 64499;
  ipv4 { import none; export none; };
}

template bgp transit from transit_base {
  multihop 2;
}

protocol bgp edge_chain from transit {
  local as 64500;
}
`,
			peers: []string{"edge_chain"},
			want: []string{
				`<span class="chip" title="` + unresolvedTemplate + `">?</span>`,
				`<span class="text-muted" title="` + unresolvedTemplate + `">&mdash;</span>`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			adoptValidAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers", nil).Body.String()
			for _, peer := range tc.peers {
				row := tableRowNaming(t, page, peer)
				for _, want := range tc.want {
					if !strings.Contains(row, want) {
						t.Errorf("row of %s lacks %q: %s", peer, want, row)
					}
				}
				for _, unwanted := range tc.unwanted {
					if strings.Contains(row, unwanted) {
						t.Errorf("row of %s carries %q: %s", peer, unwanted, row)
					}
				}
			}
		})
	}
}

func TestAdaptivePeersOverviewLinksEveryBlockReadOnly(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptiveOverviewConf)
	adoptValidAdaptiveConfig(t, env)
	// A hand edit after adoption is what makes the files unwritable from here.
	writeAdaptiveFile(t, peerFile(env), adaptiveOverviewConf+"# hand edit\n")

	page := env.do(t, "GET", "/peers", nil).Body.String()
	for _, peer := range []string{"templates", "idle_v4"} {
		row := tableRowNaming(t, page, peer)
		if want := `<a class="badge" href="/peers/` + peer + `/edit"`; !strings.Contains(row, want) {
			t.Errorf("row lacks the read-only config link %q: %s", want, row)
		}
		if strings.Contains(row, `title="Change the session options of`) {
			t.Errorf("row offers a save birdy cannot make here: %s", row)
		}
	}
}

func TestAdaptivePeerEditNamesTheTemplateItInheritsFrom(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptiveOverviewConf)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/templates/edit", nil).Body.String()
	if want := `Inherits from template <span class="mono">transit</span>.`; !strings.Contains(page, want) {
		t.Fatalf("the edit page should contain %q", want)
	}

	page = env.do(t, "GET", "/peers/idle_v4/edit", nil).Body.String()
	if strings.Contains(page, "Inherits from template") {
		t.Error("a peer the files declare without a template must not name one")
	}
}

// tableRowNaming keeps the sidebar and the page header out: both repeat the names
// the table also carries.
func tableRowNaming(t *testing.T, page, token string) string {
	t.Helper()
	body := page
	if at := strings.Index(page, "<tbody"); at >= 0 {
		body = page[at:]
	}
	at := strings.Index(body, token)
	if at < 0 {
		t.Fatalf("no table row names %s", token)
	}
	start := strings.LastIndex(body[:at], "<tr>")
	end := strings.Index(body[at:], "</tr>")
	if start < 0 || end < 0 {
		t.Fatalf("no table row surrounds %s", token)
	}
	return body[start : at+end]
}
