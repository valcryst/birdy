package web

import "fmt"

// lgSession is the BIRD session state a route's protocol runs under, as the
// poller read it. It travels in the looking-glass answer next to the routes, so
// a federated read carries it without a query per session.
type lgSession struct {
	LocalAS     string `json:"localAs"`
	NeighborAS  string `json:"neighborAs"`
	SessionType string `json:"sessionType,omitempty"`
}

const (
	traceRoleLocal    = "local"
	traceRoleNeighbor = "neighbor"
	traceRolePath     = "path"
	traceRoleOrigin   = "origin"

	traceKindASN = "asn"

	// Columns the session context takes in front of the path: the local AS with
	// its iBGP neighbors, which share its AS, then a neighbor that keeps itself
	// off the path, such as a route server. That column is empty, and takes no
	// room, when no route came from one.
	traceSessionColumns = 2
)

// localSessionContexts reads the poller snapshot for the protocols of the given
// routes. It never asks BIRD.
func (s *Server) localSessionContexts(tables []lgTable) map[string]lgSession {
	states := s.poller.Snapshot().States
	return collectSessions(tables, func(protocol string) (lgSession, bool) {
		state, ok := states[protocol]
		return lgSession{LocalAS: state.LocalAS, NeighborAS: state.NeighborAS, SessionType: state.SessionType}, ok
	})
}

// collectSessions keeps only the protocols the routes name, so an answer cannot
// grow with the router's whole protocol list.
func collectSessions(tables []lgTable, lookup func(protocol string) (lgSession, bool)) map[string]lgSession {
	sessions := map[string]lgSession{}
	for _, table := range tables {
		for _, route := range table.Routes {
			if _, done := sessions[route.Protocol]; done {
				continue
			}
			if session, ok := lookup(route.Protocol); ok {
				sessions[route.Protocol] = session
			}
		}
	}
	if len(sessions) == 0 {
		return nil
	}
	return sessions
}

// traceSession is a session whose local and neighbor AS BIRD both printed.
type traceSession struct {
	localAS    uint32
	neighborAS uint32
	// role is "iBGP" or "eBGP", as bgpSessionRoleLabel reads it from BIRD's own
	// words.
	role string
}

func newTraceSession(raw lgSession) (traceSession, bool) {
	local, localValid := parseObservedASN(raw.LocalAS)
	neighbor, neighborValid := parseObservedASN(raw.NeighborAS)
	if !localValid || !neighborValid {
		return traceSession{}, false
	}
	role, _ := bgpSessionRoleLabel(raw.SessionType, raw.NeighborAS, raw.LocalAS)
	return traceSession{localAS: local, neighborAS: neighbor, role: role}, true
}

func (t traceSession) String() string {
	return fmt.Sprintf("%s, local AS%d, neighbor AS%d", t.role, t.localAS, t.neighborAS)
}

// startsPath reports whether the first path position is the neighbor itself. Only
// an eBGP session prepends the neighbor's AS; an iBGP session or a route server
// that keeps itself out of the path leaves another AS first, and then the
// neighbor stays its own node in front of the path.
func (t traceSession) startsPath(first tracePosition) bool {
	return t.role == "eBGP" && first.Kind == traceKindASN && first.Label == fmt.Sprintf("AS%d", t.neighborAS)
}

func (b *traceBuilder) sessionOf(protocol string) (traceSession, bool) {
	raw, ok := b.sessions[protocol]
	if !ok {
		return traceSession{}, false
	}
	return newTraceSession(raw)
}

func (b *traceBuilder) anySession(tables []lgTable) bool {
	for _, table := range tables {
		for _, route := range table.Routes {
			if _, ok := b.sessionOf(route.Protocol); ok {
				return true
			}
		}
	}
	return false
}

// traceNodeSpec is one node of one route's chain. Linked asks for an edge from
// the previous node, Session says that edge is session state, not AS_PATH.
type traceNodeSpec struct {
	Label    string
	Kind     string
	Role     string
	Detail   string
	Protocol string
	Column   int
	Group    bool
	Linked   bool
	Session  bool
	Repeat   int
}

// repeat is at least one: session nodes and grouped segments stand for one AS
// or one segment, never for a prepend.
func (s traceNodeSpec) repeat() int {
	return max(s.Repeat, 1)
}

// key identifies the node the spec merges into. A confirmed origin is shared by
// every route that ends in the same AS whatever its length, a neighbor that is
// not on the path stays per session, and path nodes stay per position so a
// prepend remains its own hop. A neighbor on the path is a path position too.
func (s traceNodeSpec) key() string {
	switch {
	case s.Role == traceRoleLocal, s.Role == traceRoleOrigin:
		return s.Role + "|" + s.Label
	case s.Role == traceRoleNeighbor && s.Protocol != "":
		return s.Role + "|" + s.Label + "|" + s.Protocol
	}
	return fmt.Sprintf("path|%d|%s|%s", s.Column, s.Kind, s.Label)
}

func (b *traceBuilder) routeSpecs(protocol string, session traceSession, hasSession bool, positions []tracePosition, complete bool) []traceNodeSpec {
	if len(positions) == 0 {
		return nil
	}
	if !hasSession {
		if b.sessionColumns {
			return pathSpecs(positions, traceSessionColumns, complete)
		}
		return pathSpecs(positions, 0, complete)
	}
	local := traceNodeSpec{Label: fmt.Sprintf("AS%d", session.localAS), Kind: traceKindASN, Role: traceRoleLocal, Detail: "Local AS"}
	neighborLabel := fmt.Sprintf("AS%d", session.neighborAS)
	detail := session.role + " neighbor"
	// The neighbor that starts the path sits in the first path column, so a route
	// that reached the same AS over iBGP or a route server meets it there.
	if session.startsPath(positions[0]) {
		specs := pathSpecs(positions, traceSessionColumns, complete)
		specs[0].Linked, specs[0].Session = true, true
		if specs[0].Role == traceRolePath {
			specs[0].Role, specs[0].Detail = traceRoleNeighbor, detail
		}
		return append([]traceNodeSpec{local}, specs...)
	}
	neighbor := traceNodeSpec{
		Label: neighborLabel, Kind: traceKindASN, Role: traceRoleNeighbor, Detail: detail,
		Protocol: protocol, Column: 1, Linked: true, Session: true,
	}
	if session.role == "iBGP" {
		neighbor.Column = 0
	}
	// The route still entered over this session, so the neighbor hands over to
	// the first path AS. Inside the local AS that is the AS adjacency the path
	// implies; past a route server it is only the session, not a hop.
	specs := pathSpecs(positions, traceSessionColumns, complete)
	specs[0].Linked, specs[0].Session = true, session.role != "iBGP"
	return append([]traceNodeSpec{local, neighbor}, specs...)
}

// The last position is an origin only when the path is complete and it is a
// single AS: a truncated path ends wherever BIRD's buffer did, and an AS_SET or
// confederation segment names no origin.
func pathSpecs(positions []tracePosition, firstColumn int, complete bool) []traceNodeSpec {
	specs := make([]traceNodeSpec, 0, len(positions))
	for i, p := range positions {
		specs = append(specs, traceNodeSpec{
			Label: p.Label, Kind: p.Kind, Role: traceRolePath,
			Column: firstColumn + p.Column, Group: p.Group, Linked: i > 0, Repeat: p.Repeat,
		})
	}
	if last := &specs[len(specs)-1]; complete && last.Kind == traceKindASN {
		last.Role = traceRoleOrigin
	}
	return specs
}

// placeOrigins puts every confirmed origin one column right of the rest, so
// paths of unequal length meet there.
func (b *traceBuilder) placeOrigins() {
	last := -1
	for _, node := range b.graph.Nodes {
		if node.Role != traceRoleOrigin && node.Column > last {
			last = node.Column
		}
	}
	for i := range b.graph.Nodes {
		if b.graph.Nodes[i].Role == traceRoleOrigin {
			b.graph.Nodes[i].Column = last + 1
		}
	}
}
