package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
)

// traceData reads the topology the page handed to the graph script.
func traceData(t *testing.T, page string) traceGraph {
	t.Helper()
	const open = `<script type="application/json" id="trace-data">`
	start := strings.Index(page, open)
	if start < 0 {
		t.Fatal("the page carries no trace data")
	}
	rest := page[start+len(open):]
	end := strings.Index(rest, "</script>")
	if end < 0 {
		t.Fatal("the trace data block is not closed")
	}
	var graph traceGraph
	if err := json.Unmarshal([]byte(rest[:end]), &graph); err != nil {
		t.Fatalf("decode the trace data: %v", err)
	}
	return graph
}

// TestTraceDrawsOnlyTheAdjacenciesThePathStates guards the one claim the
// topology makes: an AS_SET is one grouped hop. Expanding it into a chain would
// assert an order the path does not state.
func TestTraceDrawsOnlyTheAdjacenciesThePathStates(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.routes["for:203.0.113.0/24"] = []birdc.RouteTable{{
		Name: "master4",
		Routes: []birdc.RouteEntry{
			{
				Network: "203.0.113.0/24", Protocol: "edge_v4", Primary: true, Preference: 100,
				NextHop: "via 198.51.100.1 on eth0", LocalPref: "100", Origin: "IGP",
				Attrs: []string{"BGP.as_path: 64500 {64501 64502} 64496"},
			},
			{
				Network: "203.0.113.0/24", Protocol: "ibgp_core", Preference: 100,
				NextHop: "via 10.0.0.2 on eth1", LocalPref: "50", Origin: "IGP",
				Attrs: []string{"bgp_path: 64500 64503 64496"},
			},
		},
	}}

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the trace tab: %d", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{"64500 {64501 64502} 64496", "64500 64503 64496", "data-trace-route=\"1\"", "data-trace-route=\"2\""} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not show %q", want)
		}
	}

	graph := traceData(t, page)
	if len(graph.Routes) != 2 || !graph.Routes[0].Best || graph.Routes[1].Best {
		t.Fatalf("graph routes = %+v, want the best route first and the alternate second", graph.Routes)
	}
	if got := len(graph.Routes[0].Nodes); got != 3 {
		t.Errorf("the AS_SET route occupies %d positions, want 3 (AS64500, the set, AS64496)", got)
	}
	for _, node := range graph.Nodes {
		if node.Label == "AS64501" || node.Label == "AS64502" {
			t.Errorf("a set member became its own hop: %+v", node)
		}
	}
	grouped := 0
	setID := ""
	for _, node := range graph.Nodes {
		if node.Kind != "set" {
			continue
		}
		grouped++
		setID = node.ID
		if node.Label != "{64501 64502}" || node.Column != 1 || len(node.Routes) != 1 {
			t.Errorf("set node = %+v, want label {64501 64502} at column 1", node)
		}
	}
	if grouped != 1 {
		t.Errorf("got %d set nodes, want 1: %+v", grouped, graph.Nodes)
	}
	// Four edges: into and out of the set (grouped), and the alternate's two
	// ungrouped hops. An edge inside the set would make five.
	if len(graph.Edges) != 4 {
		t.Fatalf("got %d edges, want 4: %+v", len(graph.Edges), graph.Edges)
	}
	if got := len(graph.Routes[0].Edges); got != 2 {
		t.Errorf("the set route has %d edges, want 2", got)
	}
	for _, edge := range graph.Edges {
		if (edge.From == setID || edge.To == setID) && !edge.Group {
			t.Errorf("edge %+v touches the set but is not marked grouped", edge)
		}
	}
}

// TestTraceShowsObservedLocalPrefAndDerivedLength keeps a printed local_pref of
// 0 apart from a missing one, and keeps the length off a path BIRD truncated.
func TestTraceShowsObservedLocalPrefAndDerivedLength(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.routes["for:203.0.113.0/24"] = []birdc.RouteTable{{
		Name: "master4",
		Routes: []birdc.RouteEntry{
			{
				Network: "203.0.113.0/24", Protocol: "edge_v4", Primary: true, Preference: 100,
				LocalPref: "0", Attrs: []string{"bgp_path: 64500 {64501 64502} (65001) 64496"},
			},
			{
				Network: "203.0.113.0/24", Protocol: "edge_v6", Preference: 100,
				Attrs: []string{"bgp_path: 64500 64503 64..."},
			},
		},
	}}

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the trace tab: %d", rec.Code)
	}
	page := rec.Body.String()
	if got := strings.Count(page, `<span>LP <span class="mono">0</span></span>`); got != 1 {
		t.Errorf("LP 0 shown %d times, want 1 (the second route printed none)", got)
	}
	if got := strings.Count(page, `<span class="mono">3</span></span>`); got != 1 {
		t.Errorf("length 3 shown %d times, want 1 (the truncated route has none)", got)
	}
	if strings.Count(page, ">len <") != 1 {
		t.Errorf("the truncated route shows a length")
	}
	graph := traceData(t, page)
	if len(graph.Routes) != 1 {
		t.Fatalf("graph routes = %+v, want the one path that was drawn", graph.Routes)
	}
	if got := graph.Routes[0]; got.LocalPref != "0" || got.PathLen == nil || *got.PathLen != 3 {
		t.Errorf("graph route = %+v, want local pref 0 and length 3", got)
	}
}

// TestTraceRefusesAnASNWithoutQuerying keeps the tab's bound: an ASN has no
// index in BIRD, so answering it would mean walking a whole table.
func TestTraceRefusesAnASNWithoutQuerying(t *testing.T) {
	env := newTestEnv(t, false)
	before := len(env.fc.routeCalls)

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=AS64500", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the trace tab: %d", rec.Code)
	}
	page := rec.Body.String()
	if !strings.Contains(page, traceASNRefusal) {
		t.Errorf("the page does not explain the refusal")
	}
	if strings.Contains(page, "data-trace-route=") {
		t.Error("the page drew a result for an ASN")
	}
	if !strings.Contains(page, `value="AS64500"`) {
		t.Error("the page lost the value the operator typed")
	}
	if calls := env.fc.routeCalls[before:]; len(calls) != 0 {
		t.Errorf("the page asked this router's BIRD: %v", calls)
	}
}

// TestTraceReadsTheSelectedRouterThroughTheLookingGlass pins that a remote trace
// is one ordinary looking-glass query after the inventory read: the trace adds
// no federation route.
func TestTraceReadsTheSelectedRouterThroughTheLookingGlass(t *testing.T) {
	target, queries := newRecordingLookingGlassTarget(t)
	env := newRemoteSelectionEnv(t, target)

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the remote trace tab: %d", rec.Code)
	}
	var got url.Values
	select {
	case inventory := <-queries:
		if encoded, want := inventory.Encode(), "tables=1&type=for"; encoded != want {
			t.Errorf("the inventory read was %q, want %q", encoded, want)
		}
	default:
		t.Fatal("the trace never asked the target")
	}
	select {
	case got = <-queries:
	default:
		t.Fatal("the trace never asked the target for the routes")
	}
	want := url.Values{"type": {"for"}, "target": {"203.0.113.0/24"}, "all": {"1"}, "offset": {"0"}, "limit": {"50"}, "sessions": {"1"}}
	if encoded := got.Encode(); encoded != want.Encode() {
		t.Errorf("the target was asked %q, want %q", encoded, want.Encode())
	}
	if calls := env.env.fc.routeCalls; len(calls) != 0 {
		t.Errorf("the remote trace asked this router's BIRD: %v", calls)
	}
	if page := rec.Body.String(); !strings.Contains(page, "203.0.113.0/24") {
		t.Error("the page does not show the target's route")
	}
}

func TestTraceTableSelectionDrivesTheBirdQuery(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.tables = []string{"master4", "vrf_b"}
	env.fc.routes = map[string][]birdc.RouteTable{
		"for:203.0.113.0/24@vrf_b": {{Name: "vrf_b", Routes: []birdc.RouteEntry{{Network: "203.0.113.0/24", Protocol: "peer_b"}}}},
	}

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24&table=vrf_b", nil)
	page := rec.Body.String()
	if !strings.Contains(page, `<option value="vrf_b" selected>`) || !strings.Contains(page, `<option value="master4" >`) {
		t.Error("the selector is not the router's inventory with the choice selected")
	}
	if calls := env.fc.routeCalls; len(calls) != 1 || calls[0] != "for:203.0.113.0/24@vrf_b" {
		t.Errorf("BIRD was asked %v", calls)
	}

	env.fc.routeCalls = nil
	rec = env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24&table=nope", nil)
	if !strings.Contains(rec.Body.String(), `unknown routing table &#34;nope&#34;`) || len(env.fc.routeCalls) != 0 {
		t.Errorf("an uninventoried table reached BIRD: %v", env.fc.routeCalls)
	}

	env.fc.tablesErr = errors.New("no socket")
	env.fc.routeCalls = nil
	rec = env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24", nil)
	if strings.Contains(rec.Body.String(), `name="table"`) || len(env.fc.routeCalls) != 1 {
		t.Errorf("a missing inventory broke the default lookup: %v", env.fc.routeCalls)
	}
}

// TestTraceTableChoiceIsReadyOnAnotherTab guards the in-page tab switch: the
// trace panel is shown without a reload, so its table choice and RIB size must
// already be in a page that opened on the Routes tab, without a route query to
// BIRD.
func TestTraceTableChoiceIsReadyOnAnotherTab(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.tables = []string{"master4", "vrf_b"}
	env.srv.poller.Run(cancelledCtx())

	page := env.do(t, http.MethodGet, "/lg", nil).Body.String()
	if !strings.Contains(page, `<dt class="mono">master4</dt><dd><b class="mono">5</b> routes · <b class="mono">4</b> prefixes</dd>`) {
		t.Error("the trace form does not show the polled RIB size")
	}
	if !strings.Contains(page, `id="trace-table"`) || !strings.Contains(page, `<option value="vrf_b" >`) {
		t.Error("the trace form on the Routes tab offers no table choice")
	}
	if strings.Contains(page, "data-tab-load") {
		t.Error("a local trace panel asks to be loaded from the server")
	}
	if len(env.fc.routeCalls) != 0 {
		t.Errorf("opening the page asked BIRD for routes: %v", env.fc.routeCalls)
	}
}

func TestLookingGlassRefusesTheAllKeywordAsTable(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.do(t, http.MethodGet, "/api/lg?type=for&target=203.0.113.0%2F24&table=all", nil)
	if !strings.Contains(rec.Body.String(), "invalid routing table name") || len(env.fc.routeCalls) != 0 {
		t.Errorf("table=all reached BIRD: %v %s", env.fc.routeCalls, rec.Body.String())
	}
}

func TestTraceRefusesARemoteThatDoesNotEchoTheTable(t *testing.T) {
	target, _ := newRecordingLookingGlassTarget(t)
	env := newRemoteSelectionEnv(t, target)

	rec := env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24&table=vrf_b")
	if page := rec.Body.String(); !strings.Contains(page, errRemoteLGView.Error()) || strings.Contains(page, "data-trace-route=") {
		t.Error("the page showed default-table routes for a chosen table")
	}
}

// traceNodesLabelled returns the graph nodes with one label and role.
func traceNodesLabelled(graph traceGraph, label, role string) []traceNode {
	var found []traceNode
	for _, node := range graph.Nodes {
		if node.Label == label && node.Role == role {
			found = append(found, node)
		}
	}
	return found
}

// TestTraceGroupsByRoleAndLinksSessionsToThePath guards three claims: paths of
// unequal length share one confirmed origin that counts their prepends, a path
// that ends in an AS_SET names none, and a session whose neighbor AS does not start the path
// (route server, iBGP) stays its own node and hands over to the first path AS,
// which is the same node an eBGP neighbor with that AS is drawn as: an AS
// adjacency inside the local AS, a session link past a route server.
func TestTraceGroupsByRoleAndLinksSessionsToThePath(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.protocols = []birdc.ProtocolSummary{
		{Name: "edge_v4", Proto: "BGP", State: "up", Info: "Established"},
		{Name: "rs_v4", Proto: "BGP", State: "up", Info: "Established"},
		{Name: "core_v4", Proto: "BGP", State: "up", Info: "Established"},
	}
	for name, detail := range map[string]birdc.ProtocolDetail{
		"edge_v4": {SessionType: "external AS4", NeighborAS: "64500", LocalAS: "64511"},
		"rs_v4":   {SessionType: "external AS4", NeighborAS: "64700", LocalAS: "64511"},
		"core_v4": {SessionType: "internal AS4", NeighborAS: "64511", LocalAS: "64511"},
	} {
		detail.BGPState = "Established"
		env.fc.details[name] = detail
	}
	env.srv.poller.Run(cancelledCtx())
	env.fc.routes["for:203.0.113.0/24"] = []birdc.RouteTable{{Name: "master4", Routes: []birdc.RouteEntry{
		{Network: "203.0.113.0/24", Protocol: "edge_v4", Primary: true, Attrs: []string{"bgp_path: 64500 64501 64496"}},
		{Network: "203.0.113.0/24", Protocol: "rs_v4", Attrs: []string{"bgp_path: 64500 64496 64496"}},
		{Network: "203.0.113.0/24", Protocol: "core_v4", Attrs: []string{"bgp_path: 64500 {64501 64502}"}},
	}}}

	graph := traceData(t, env.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24", nil).Body.String())

	origin := traceNodesLabelled(graph, "AS64496", "origin")
	if len(origin) != 1 || len(origin[0].Routes) != 2 || origin[0].RepeatMin != 1 || origin[0].RepeatMax != 2 {
		t.Fatalf("origin nodes = %+v, want one AS64496 shared by routes 1 and 2, prepended once and twice", origin)
	}
	if prepend := traceNodesLabelled(graph, "AS64496", "path"); len(prepend) != 0 {
		t.Errorf("prepend nodes = %+v, want the prepend folded into the origin", prepend)
	}
	if local := traceNodesLabelled(graph, "AS64511", "local"); len(local) != 1 || len(local[0].Routes) != 3 {
		t.Errorf("local nodes = %+v, want one shared by all three routes", local)
	}
	matched := traceNodesLabelled(graph, "AS64500", "neighbor")
	if len(matched) != 1 || matched[0].Protocol != "" || len(matched[0].Routes) != 3 {
		t.Fatalf("neighbor AS64500 = %+v, want the eBGP session merged into the path all three routes reach", matched)
	}
	if hop := traceNodesLabelled(graph, "AS64500", "path"); len(hop) != 0 {
		t.Errorf("path nodes AS64500 = %+v, want the first hop drawn once", hop)
	}
	for label, wantSession := range map[string]bool{"AS64700": true, "AS64511": false} {
		unmatched := traceNodesLabelled(graph, label, "neighbor")
		if len(unmatched) != 1 || unmatched[0].Protocol == "" {
			t.Fatalf("neighbor %s = %+v, want one node kept per session", label, unmatched)
		}
		// An iBGP neighbor shares the local AS, so it stands beside it.
		if wantColumn := map[bool]int{true: 1, false: 0}[wantSession]; unmatched[0].Column != wantColumn {
			t.Errorf("neighbor %s in column %d, want %d", label, unmatched[0].Column, wantColumn)
		}
		var handoff []traceEdge
		for _, edge := range graph.Edges {
			if edge.From == unmatched[0].ID {
				handoff = append(handoff, edge)
			}
		}
		if len(handoff) != 1 || handoff[0].Session != wantSession || handoff[0].To != matched[0].ID {
			t.Errorf("edges from neighbor %s = %+v, want one to %s with session=%v", label, handoff, matched[0].ID, wantSession)
		}
	}
	for _, node := range graph.Nodes {
		if node.Kind == "set" && (node.Role != "path" || node.Column >= origin[0].Column) {
			t.Errorf("AS_SET node %+v claims the origin column", node)
		}
	}
}

// TestTraceRemoteSessionContextIsOptInAndOptional guards the federated read: the
// session state is requested with one extra parameter and, from a target that
// ignores it, the path still draws without a local or neighbor node.
func TestTraceRemoteSessionContextIsOptInAndOptional(t *testing.T) {
	const route = `{"Network":"203.0.113.0/24","Protocol":"remote_v4","Primary":true,"Attrs":["bgp_path: 64500 64496"]}`
	answer := func(sessions string) string {
		return `{"type":"for","target":"203.0.113.0/24","all":true,"ran":true,"offset":0,"limit":50,"hasMore":false,` + sessions +
			`"tables":[{"Name":"master4","Routes":[` + route + `]}]}`
	}
	withSession := newRemoteSelectionEnv(t, newAnsweringLookingGlassTarget(t,
		answer(`"sessions":{"remote_v4":{"localAs":"64511","neighborAs":"64500","sessionType":"external AS4"},"unrelated":{"localAs":"1","neighborAs":"2"}},`)))
	graph := traceData(t, withSession.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24").Body.String())
	if len(traceNodesLabelled(graph, "AS64511", "local")) != 1 || len(traceNodesLabelled(graph, "AS64500", "neighbor")) != 1 {
		t.Errorf("nodes = %+v, want the target's local AS and neighbor", graph.Nodes)
	}

	without := newRemoteSelectionEnv(t, newAnsweringLookingGlassTarget(t, answer("")))
	graph = traceData(t, without.do(t, http.MethodGet, "/lg?tab=trace&target=203.0.113.0%2F24").Body.String())
	for _, node := range graph.Nodes {
		if node.Role == "local" || node.Role == "neighbor" {
			t.Errorf("node %+v invents session context the target never sent", node)
		}
	}
}

// TestTracePathPositionsFoldPrepends guards the prepend count: a run of one AS
// is one hop, while the same AS again after another one stays its own hop.
func TestTracePathPositionsFoldPrepends(t *testing.T) {
	path, ok := birdc.ParseASPathLine("bgp_path: 702 702 702 702 64496 702 64496 64496")
	if !ok {
		t.Fatal("the path did not parse")
	}
	var got []string
	for _, p := range tracePathPositions(path.Segments) {
		got = append(got, fmt.Sprintf("%s x%d @%d", p.Label, p.Repeat, p.Column))
	}
	want := []string{"AS702 x4 @0", "AS64496 x1 @1", "AS702 x1 @2", "AS64496 x2 @3"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("positions = %v, want %v", got, want)
	}
}

func TestPathSpecsNamesNoOriginForATruncatedPath(t *testing.T) {
	positions := tracePathPositions([]birdc.ASPathSegment{{Kind: birdc.ASPathSequence, ASNs: []int64{64496, 64500}}})
	for _, tt := range []struct {
		complete bool
		want     string
	}{{true, traceRoleOrigin}, {false, traceRolePath}} {
		specs := pathSpecs(positions, 0, tt.complete)
		if got := specs[len(specs)-1].Role; got != tt.want {
			t.Errorf("complete=%t: last role = %q, want %q", tt.complete, got, tt.want)
		}
	}
}
