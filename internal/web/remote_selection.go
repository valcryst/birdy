package web

import (
	"net/http"
	"slices"
)

// remoteUnavailable is returned for a page a remote instance cannot back. It is
// a plain 403 rather than a page: the navigation only offers what the selected
// router can serve (see the sidebar and command palette).
const remoteUnavailable = "Not available for a remote instance."

// remotePage is one request the selected remote instance can answer.
type remotePage struct {
	pattern string // exact http.ServeMux pattern, e.g. "GET /lg"
	nav     string // sidebar and command-palette key; "" when the page has no entry
	href    string // link target of that entry; "" when there is none
}

// remotePages is the single source of truth for what a remote instance can
// serve: the guard admits exactly these patterns, and the sidebar and command
// palette offer exactly the rows carrying a nav key. Curating the menu and the
// guard separately is what produced entries that led to a 403.
var remotePages = []remotePage{
	{pattern: "GET /{$}", nav: "dashboard", href: "/"},
	{pattern: "GET /timeline", nav: "timeline", href: "/timeline"},
	{pattern: "GET /peers", nav: "peers", href: "/peers"},
	{pattern: "GET /peers/{name}"},
	{pattern: "GET /peer/{name}"},
	{pattern: "GET /sessions/{name}"},
	{pattern: "GET /api/dashboard"},
	{pattern: "GET /api/events"},
	{pattern: "GET /api/peers/{name}"},
	{pattern: "GET /api/peers/{name}/routes"},
	{pattern: "GET /export/sessions"},
	{pattern: "GET /export/events"},
	{pattern: "GET /api/instances"},
	{pattern: "GET /instances/select"},
	{pattern: "GET /api/me"},
	{pattern: "POST /logout"},
}

// remotePageServed reports whether the page table backs one mux pattern. The
// match is exact: r.Pattern is the mux's own pick of the winning route, so a
// prefix or method test could admit a route that only resembles a table row.
func remotePageServed(pattern string) bool {
	return slices.ContainsFunc(remotePages, func(p remotePage) bool { return p.pattern == pattern })
}

// remoteNavOffered reports whether the page table backs a sidebar or
// command-palette entry with that key. The templates ask per entry, so a remote
// view offers an entry exactly when its page would pass the guard.
func remoteNavOffered(key string) bool {
	return slices.ContainsFunc(remotePages, func(p remotePage) bool { return p.nav == key && p.href != "" })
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
