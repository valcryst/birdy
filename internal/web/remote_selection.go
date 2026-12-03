package web

import (
	"net/http"
)

// remoteUnavailable is returned for a page a remote instance cannot back. It is
// a plain 403 rather than a page: the navigation only offers what the selected
// router can serve (see the sidebar and command palette).
const remoteUnavailable = "Not available for a remote instance."

// handleRemoteSelection keeps the router switcher from silently mixing a remote
// dashboard with local tools or writes. Only pages backed by the existing
// federation contract (and local navigation/account plumbing) are available.
func (s *Server) handleRemoteSelection(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if selectedInstanceID(r) == 0 {
		next(w, r)
		return
	}
	switch r.Pattern {
	case "GET /{$}", "GET /api/dashboard", "GET /api/events", "GET /timeline", "GET /peers",
		"GET /peers/{name}", "GET /peer/{name}", "GET /api/peers/{name}", "GET /api/peers/{name}/routes",
		"GET /sessions/{name}", "GET /export/sessions", "GET /export/events",
		"GET /api/instances", "GET /instances/select", "GET /api/me", "POST /logout":
		next(w, r)
	default:
		http.Error(w, remoteUnavailable, http.StatusForbidden)
	}
}

func (s *Server) handleRemotePeers(w http.ResponseWriter, r *http.Request) {
	v := s.selectedDashboardView(r)
	v.Active, v.ReadOnly = "peers", true
	render(w, s.log, "remote_peers.html", v)
}
