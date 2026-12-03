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

func (s *Server) handleRemotePeers(w http.ResponseWriter, r *http.Request) {
	v := s.selectedDashboardView(r)
	v.Active, v.ReadOnly = "peers", true
	render(w, s.log, "remote_peers.html", v)
}
