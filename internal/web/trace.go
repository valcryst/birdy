package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdc"
)

// asPathTraceView is the AS-path trace tab: the routes that answer one prefix
// query, with the AS paths BIRD reported for them and the topology those paths
// state.
type asPathTraceView struct {
	// Remote marks a page answered by the selected Birdy instance.
	Remote bool
	Target string
	// Table is the routing table the operator chose, empty for BIRD's default
	// lookup. TableNames is the inventory the choice is offered from; it stays
	// empty when the router could not list its tables.
	Table      string
	TableNames []string
	// RIB is the poller's last route count for the tables the query looks at.
	// It stays empty for a remote instance, whose counts this side does not poll.
	RIB []birdc.RouteCountEntry
	// Deferred marks a panel rendered without its table inventory; the tab bar
	// then loads it from the server instead of only showing it.
	Deferred bool
	Ran      bool
	Err      string
	Routes   int
	Tables   []traceTable
	Graph    traceGraph
	Pager    Pager
}

// traceTable groups the traced routes under the BIRD table they came from.
type traceTable struct {
	Name   string
	Routes []traceRoute
}

// The path fields stay empty for a route no BGP peer supplied, which is a route
// without an AS_PATH rather than an error.
type traceRoute struct {
	ID         int
	Network    string
	Protocol   string
	NextHop    string
	From       string
	Best       bool
	Preference int
	LocalPref  string
	MED        string
	Origin     string
	Comms      []commChip
	// PathText is BIRD's AS path, prepends and segment brackets included.
	PathText string
	// PathTruncated reports that BIRD cut the path short for its print buffer.
	PathTruncated bool
	// PathLen is only meaningful when PathLenKnown: birdy counts it from the
	// printed path with BIRD's selection rule, BIRD does not print it.
	PathLen      int
	PathLenKnown bool
	// Drawn reports whether the path became topology positions, so the page
	// knows which rows have a path to highlight in the graph.
	Drawn bool
}

// traceGraph is the topology the path panel draws. Path nodes and the edges
// between them come from AS_PATH only. Local AS and neighbor nodes come from the
// BIRD session state of the route's protocol and are joined to the path only
// where the two name the same AS.
type traceGraph struct {
	Nodes  []traceNode       `json:"nodes"`
	Edges  []traceEdge       `json:"edges"`
	Routes []traceGraphRoute `json:"routes"`
}

// traceNode is one path position: a single ASN, or one grouped AS_SET or
// confederation segment whose internal order the path does not state. A local
// or neighbor node is session context instead and has no path position.
type traceNode struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Kind   string `json:"kind"` // asn, set, confed-sequence, confed-set
	Role   string `json:"role"` // local, neighbor, path, origin
	Detail string `json:"detail,omitempty"`
	// Protocol names the session of a neighbor that is not on the path, so two
	// sessions to the same AS stay two nodes.
	Protocol string `json:"protocol,omitempty"`
	Column   int    `json:"column"`
	// RepeatMin and RepeatMax are how often the routes through this node list
	// the AS in a row: a prepend is one node, not one per copy. They differ when
	// the routes that share the node prepend it differently.
	RepeatMin int   `json:"repeatMin"`
	RepeatMax int   `json:"repeatMax"`
	Routes    []int `json:"routes"`
}

// traceEdge is one AS adjacency. Group marks an end that is an AS_SET or a
// confederation segment: the path then names no single member for that hop.
// Session marks the link from the local AS to a neighbor, which BIRD's session
// state states and no AS_PATH does.
type traceEdge struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Group   bool   `json:"group,omitempty"`
	Session bool   `json:"session,omitempty"`
	Routes  []int  `json:"routes"`
}

// traceGraphRoute ties one route to the topology elements it occupies, so a
// selection can highlight it without the browser re-parsing the path.
type traceGraphRoute struct {
	ID    int      `json:"id"`
	Best  bool     `json:"best"`
	Peer  string   `json:"peer"`
	Table string   `json:"table"`
	Path  string   `json:"path"`
	Nodes []string `json:"nodes"`
	Edges []string `json:"edges"`
	// LocalPref stays empty when BIRD printed none, so a printed "0" survives.
	LocalPref string `json:"localPref,omitempty"`
	PathLen   *int   `json:"pathLen,omitempty"`
	// Session stays empty when the route's protocol has no usable session state.
	Session string `json:"session,omitempty"`
}

// traceASNRefusal answers an ASN typed into the trace form. The tab does not run
// it: BIRD has no index on an AS, so the routes of an AS can only be found by
// walking a whole table, which is the one query shape this tab must not start.
const traceASNRefusal = "This tab traces the AS paths of one prefix. BIRD has no index on an AS, so finding the routes of an ASN would mean walking a whole routing table; birdy does not run that query."

// runAsPathTrace answers the trace tab's query. The route answer comes from the
// looking-glass pipeline, so a prefix is looked up in the selected router's own
// tables and a remote instance is read through the federation contract it
// already serves; this side adds no query BIRD does not answer.
func (s *Server) runAsPathTrace(r *http.Request) asPathTraceView {
	offset, limit := parsePageParams(r)
	v := asPathTraceView{
		Remote: selectedInstanceID(r) != 0,
		Target: strings.TrimSpace(r.URL.Query().Get("target")),
		Table:  strings.TrimSpace(r.URL.Query().Get("table")),
	}
	v.TableNames = s.traceTableNames(r)
	if !v.Remote {
		v.RIB = s.ribCounts(v.Table)
	}
	if v.Table != "" && len(v.TableNames) > 0 && !slices.Contains(v.TableNames, v.Table) {
		v.Err = "unknown routing table " + strconv.Quote(v.Table)
		return v
	}
	if v.Target == "" {
		return v
	}
	if asnShapedTarget(v.Target) {
		v.Err = traceASNRefusal
		return v
	}
	lg := s.answerLookingGlass(r, LGView{Type: "for", Target: v.Target, Table: v.Table, All: true, WantSessions: true, Offset: offset, Limit: limit})
	v.Remote, v.Err = lg.Remote, lg.Err
	if v.Err != "" {
		return v
	}
	v.Ran = true
	v.Tables, v.Graph = buildTrace(lg.Tables, lg.Sessions)
	for _, table := range v.Tables {
		v.Routes += len(table.Routes)
	}
	v.Pager = lg.Pager
	return v
}

// blankTrace is the trace form for a page that opened on another tab. The tab
// switch happens in the browser without a reload, so the local table choice is
// put in the page already. A remote instance is not asked before an operator
// runs a query there, so that panel is loaded from the server when opened.
func (s *Server) blankTrace(r *http.Request) asPathTraceView {
	if selectedInstanceID(r) != 0 {
		return asPathTraceView{Remote: true, Deferred: true}
	}
	return asPathTraceView{TableNames: s.localTraceTables(r), RIB: s.ribCounts("")}
}

// ribCounts returns the chosen table's count, or every routing table's for
// BIRD's default lookup. It reads the poller snapshot and never asks BIRD.
func (s *Server) ribCounts(table string) []birdc.RouteCountEntry {
	counts := s.poller.Snapshot().RouteTables
	if table == "" {
		return counts
	}
	for _, c := range counts {
		if c.Table == table {
			return []birdc.RouteCountEntry{c}
		}
	}
	return nil
}

func (s *Server) traceTableNames(r *http.Request) []string {
	if id := selectedInstanceID(r); id != 0 {
		return s.remoteTableNames(r, id)
	}
	return s.localTraceTables(r)
}

// localTraceTables leaves out the ROA tables: BIRD lists them as routing tables,
// but they hold ROAs, which carry no AS path to trace.
func (s *Server) localTraceTables(r *http.Request) []string {
	roa := s.poller.ROATables()
	return slices.DeleteFunc(s.localTableNames(r.Context()), func(name string) bool {
		return roa[name] || isROATable(name)
	})
}

// asnShapedTarget reports whether target is what an operator types for an ASN,
// with or without the "AS" prefix. A number outside the ASN range is still an
// ASN-shaped question and gets the same refusal.
func asnShapedTarget(target string) bool {
	digits := strings.TrimPrefix(strings.ToUpper(target), "AS")
	if digits == "" {
		return false
	}
	return !strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' })
}

func buildTrace(tables []lgTable, sessions map[string]lgSession) ([]traceTable, traceGraph) {
	builder := traceBuilder{nodeIndex: map[string]int{}, edgeIndex: map[string]int{}, sessions: sessions}
	builder.sessionColumns = builder.anySession(tables)
	traced := make([]traceTable, 0, len(tables))
	for _, table := range tables {
		tt := traceTable{Name: table.Name}
		for _, route := range table.Routes {
			tt.Routes = append(tt.Routes, builder.add(table.Name, route))
		}
		traced = append(traced, tt)
	}
	builder.placeOrigins()
	return traced, builder.graph
}

// traceBuilder accumulates the topology while the routes are folded in, so a
// node or edge several paths share is added once.
type traceBuilder struct {
	graph     traceGraph
	nodeIndex map[string]int // traceNodeSpec.key -> index in graph.Nodes
	edgeIndex map[string]int // "from>to" -> index in graph.Edges
	routes    int
	sessions  map[string]lgSession
	// sessionColumns reserves the local and neighbor columns for every route once
	// any route has session state, so a route without it does not draw its first
	// AS under the local AS header.
	sessionColumns bool
}

func (b *traceBuilder) add(table string, r lgRoute) traceRoute {
	b.routes++
	route := traceRoute{
		ID: b.routes, Network: r.Network, Protocol: r.Protocol, NextHop: r.NextHop,
		From: r.From, Best: r.Primary, Preference: r.Preference, LocalPref: r.LocalPref,
		MED: r.MED, Origin: r.Origin, Comms: r.Comms,
	}
	path, ok := traceRoutePath(r)
	if !ok {
		return route
	}
	route.PathText, route.PathTruncated = path.String(), path.Truncated
	drawn := traceGraphRoute{ID: route.ID, Best: route.Best, Peer: r.Protocol, Table: table, Path: route.PathText, LocalPref: r.LocalPref}
	if length, known := path.SelectionLength(); known {
		route.PathLen, route.PathLenKnown = length, true
		drawn.PathLen = &length
	}
	session, hasSession := b.sessionOf(r.Protocol)
	specs := b.routeSpecs(r.Protocol, session, hasSession, tracePathPositions(path.Segments), !path.Truncated)
	if hasSession && len(specs) > 0 {
		drawn.Session = session.String()
	}
	b.fold(route.ID, specs, &drawn)
	if len(drawn.Nodes) > 0 {
		route.Drawn = true
		b.graph.Routes = append(b.graph.Routes, drawn)
	}
	return route
}

func (b *traceBuilder) fold(routeID int, specs []traceNodeSpec, drawn *traceGraphRoute) {
	previous, previousGrouped := "", false
	for _, spec := range specs {
		index := b.node(spec)
		b.graph.Nodes[index].Routes = appendRoute(b.graph.Nodes[index].Routes, routeID)
		nodeID := b.graph.Nodes[index].ID
		drawn.Nodes = append(drawn.Nodes, nodeID)
		if previous != "" && spec.Linked {
			edge := b.edge(previous, nodeID, previousGrouped || spec.Group, spec.Session)
			b.graph.Edges[edge].Routes = appendRoute(b.graph.Edges[edge].Routes, routeID)
			drawn.Edges = append(drawn.Edges, b.graph.Edges[edge].ID)
		}
		previous, previousGrouped = nodeID, spec.Group
	}
}

func (b *traceBuilder) node(spec traceNodeSpec) int {
	key := spec.key()
	if index, ok := b.nodeIndex[key]; ok {
		// A path hop another route reached over iBGP is still this route's
		// eBGP neighbor.
		node := &b.graph.Nodes[index]
		if spec.Role == traceRoleNeighbor && node.Role == traceRolePath {
			node.Role, node.Detail = spec.Role, spec.Detail
		}
		node.RepeatMin, node.RepeatMax = min(node.RepeatMin, spec.repeat()), max(node.RepeatMax, spec.repeat())
		return index
	}
	b.graph.Nodes = append(b.graph.Nodes, traceNode{
		ID: fmt.Sprintf("n%d", len(b.graph.Nodes)+1), Label: spec.Label, Kind: spec.Kind,
		Role: spec.Role, Detail: spec.Detail, Protocol: spec.Protocol, Column: spec.Column,
		RepeatMin: spec.repeat(), RepeatMax: spec.repeat(),
	})
	b.nodeIndex[key] = len(b.graph.Nodes) - 1
	return len(b.graph.Nodes) - 1
}

// edge returns the index of the edge between two positions, adding it on first
// use. Node ids are unique, so the pair names one adjacency only.
func (b *traceBuilder) edge(from, to string, grouped, session bool) int {
	key := from + ">" + to
	if index, ok := b.edgeIndex[key]; ok {
		return index
	}
	b.graph.Edges = append(b.graph.Edges, traceEdge{
		ID: fmt.Sprintf("e%d", len(b.graph.Edges)+1), From: from, To: to, Group: grouped, Session: session,
	})
	b.edgeIndex[key] = len(b.graph.Edges) - 1
	return len(b.graph.Edges) - 1
}

// tracePosition is one drawn element of a path: a single AS, or a grouped
// segment standing for several ASes the path does not order per hop.
type tracePosition struct {
	Column int
	Label  string
	Kind   string
	Group  bool
	// Repeat counts the copies of a prepended AS this position stands for.
	Repeat int
}

// tracePathPositions splits a parsed path into graph positions. A sequence
// contributes one position per run of the same AS, so a prepend is one hop
// with a count; a set or confederation segment contributes one grouped
// position, because no adjacency inside it follows from the path.
func tracePathPositions(segments []birdc.ASPathSegment) []tracePosition {
	var positions []tracePosition
	for _, segment := range segments {
		if segment.Kind == birdc.ASPathSequence {
			for i, asn := range segment.ASNs {
				if i > 0 && segment.ASNs[i-1] == asn {
					positions[len(positions)-1].Repeat++
					continue
				}
				positions = append(positions, tracePosition{
					Column: len(positions), Label: fmt.Sprintf("AS%d", asn), Kind: "asn", Repeat: 1,
				})
			}
			continue
		}
		positions = append(positions, tracePosition{
			Column: len(positions), Label: segment.String(),
			Kind: traceSegmentKindName(segment.Kind), Group: true,
		})
	}
	return positions
}

// traceSegmentKindName is the stable name a grouped segment kind travels under.
func traceSegmentKindName(kind birdc.ASPathSegmentKind) string {
	switch kind {
	case birdc.ASPathSet:
		return "set"
	case birdc.ASPathConfedSequence:
		return "confed-sequence"
	case birdc.ASPathConfedSet:
		return "confed-set"
	}
	return "asn"
}

// traceRoutePath returns the AS path BIRD reported for the route. The path
// arrives as one of the route's attribute lines, which is the same shape for a
// local answer and for a federated one.
func traceRoutePath(r lgRoute) (birdc.ASPath, bool) {
	for _, line := range r.Attrs {
		if path, ok := birdc.ParseASPathLine(line); ok {
			return path, true
		}
	}
	return birdc.ASPath{}, false
}

// appendRoute adds routeID to ids unless it is already the last entry. Routes
// are folded in ascending order, so a repeat can only be the last one.
func appendRoute(ids []int, routeID int) []int {
	if n := len(ids); n > 0 && ids[n-1] == routeID {
		return ids
	}
	return append(ids, routeID)
}
