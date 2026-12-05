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

	// Columns the session context takes in front of the path: the local AS, then
	// the neighbor.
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
// session and the path are not claimed to meet.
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
}

// key identifies the node the spec merges into. A confirmed origin is shared by
// every route that ends in the same AS whatever its length, a neighbor that is
// not on the path stays per session, and path nodes stay per position so a
// prepend remains its own hop.
func (s traceNodeSpec) key() string {
	switch s.Role {
	case traceRoleLocal, traceRoleOrigin:
		return s.Role + "|" + s.Label
	case traceRoleNeighbor:
		return s.Role + "|" + s.Label + "|" + s.Protocol
	}
	return fmt.Sprintf("%s|%d|%s|%s", s.Role, s.Column, s.Kind, s.Label)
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
	if session.startsPath(positions[0]) {
		specs := pathSpecs(positions, 1, complete)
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
	specs := pathSpecs(positions, traceSessionColumns, complete)
	specs[0].Linked = false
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
			Column: firstColumn + p.Column, Group: p.Group, Linked: i > 0,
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
