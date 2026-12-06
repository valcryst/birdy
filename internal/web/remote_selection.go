package web

import (
	"net/http"
	"slices"
)

// remoteUnavailable is returned for a page a remote instance cannot back. It is
// a plain 403 rather than a page: the navigation only offers what the selected
// router can serve (see the sidebar and command palette).
const remoteUnavailable = "Not available for a remote instance."

// remotePages is the single source of truth for what a remote instance serves, as
// exact mux patterns. Menu and guard read it together, or they drift into 403s.
// The remote apply commands are rows too: they are aimed at the selected router,
// so the guard must let them through while this instance's own --read-only only
// covers the local write routes.
var remotePages = remotePagePatterns()

// remotePagePatterns adds one browser page and one JSON read per collection row,
// so neither is added to one side only.
func remotePagePatterns() []string {
	patterns := []string{
		"GET /{$}",
		"GET /lg",
		"GET /rpki",
		"GET /bmp",
		"GET /changes",
		"GET /changes/history",
		"GET /timeline",
		"GET /peers",
		"GET /peers/{name}",
		"GET /peers/{name}/edit",
		"POST /peers/{name}/edit",
		"GET /peer/{name}",
		"GET /sessions/{name}",
		"GET /api/dashboard",
		"GET /api/events",
		"GET /api/rpki",
		"GET /api/bmp",
		"GET /api/changes",
		"GET /api/changes/history",
		"GET /api/peers/{name}",
		"GET /api/peers/{name}/routes",
		"GET /export/sessions",
		"GET /export/events",
		"GET /api/instances",
		"GET /instances/select",
		"GET /api/me",
		"POST /logout",
		// The remote apply commands. They act on the selected router, never on
		// this one, so they are also served while this instance is read-only;
		// the target refuses them itself when it is.
		"POST /changes/remote/apply",
		"POST /changes/remote/confirm",
		"POST /changes/remote/rollback",
	}
	for _, c := range modelCollections {
		patterns = append(patterns, "GET "+c.page)
		if api, ok := c.apiPattern(); ok {
			patterns = append(patterns, api)
		}
	}
	return patterns
}

// Exact match only: r.Pattern is the mux's own pick of the winning route, and a
// prefix or method test could admit a route that only resembles a table row.
func remotePageServed(pattern string) bool {
	return slices.Contains(remotePages, pattern)
}

func remoteLinkServed(path string) bool {
	if path == "/" {
		// "GET /" would be a subtree match; the dashboard is "GET /{$}".
		return remotePageServed("GET /{$}")
	}
	return remotePageServed("GET " + path)
}

// handleRemoteSelection keeps the router switcher from silently mixing a remote
// dashboard with local tools or writes. Only pages backed by the existing
// federation contract (and the local navigation and account plumbing around it)
// are available.
func (s *Server) handleRemoteSelection(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if selectedInstanceID(r) == 0 {
		next(w, r)
		return
	}
	if !remotePageServed(r.Pattern) {
		http.Error(w, remoteUnavailable, http.StatusForbidden)
		return
	}
	next(w, r)
}

type remotePeersView struct {
	DashboardView
	remoteState
	// NeighborEdit gates the pencil on the target's own state; this instance's
	// --read-only covers its own BIRD only.
	NeighborEdit bool
	Flash        string
}

func (s *Server) handleRemotePeers(w http.ResponseWriter, r *http.Request) {
	v := remotePeersView{DashboardView: s.selectedDashboardView(r), remoteState: remoteState{Remote: true}}
	v.Active, v.ReadOnly = "peers/all", true
	v.Flash = s.flashMsg(w, r)
	// A failed session read already says the target is unreachable; asking it for
	// its capabilities as well would only add a second failure to the same page.
	if v.PollErr == "" {
		v.NeighborEdit = s.remoteNeighborEditOffered(r, selectedInstanceID(r))
	}
	render(w, s.log, "remote_peers.html", v)
}
