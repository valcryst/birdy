package web

import (
	"encoding/json"
	"errors"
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
	want := url.Values{"type": {"for"}, "target": {"203.0.113.0/24"}, "all": {"1"}, "offset": {"0"}, "limit": {"50"}}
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
