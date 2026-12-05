package web

import "net/http"

// exploreView merges birdy's read-only investigative tools onto one tabbed page:
// the route looking glass, the ping/traceroute diagnostics and the AS-path
// trace.
type exploreView struct {
	Active   string
	ReadOnly bool
	Tab      string // "routes" | "diag" | "trace"
	LG       LGView
	Diag     diagView
	Trace    asPathTraceView
	remoteState
}

// explore renders the merged page. Only the active tab's query runs; the other
// tabs show a blank form. Both /lg and /diagnostics land here (each with its own
// default tab), and every form submits back to /lg with a tab marker.
func (s *Server) explore(w http.ResponseWriter, r *http.Request, defaultTab string) {
	tab := r.URL.Query().Get("tab")
	if tab != "routes" && tab != "diag" && tab != "trace" {
		tab = defaultTab
	}
	if tab == "diag" && selectedInstanceID(r) != 0 {
		// ping and traceroute run on this router, so a hand-typed ?tab=diag must
		// not start them here. The trace reads the selected router's RIB through
		// the same contract the Routes tab uses, so it is offered remotely.
		tab = "routes"
	}
	v := exploreView{Active: "lg", ReadOnly: s.readOnly, Tab: tab, LG: s.blankLG(), Diag: s.blankDiag()}
	switch tab {
	case "diag":
		v.Diag = s.runDiagnostics(r)
		v.Trace = s.blankTrace(r)
	case "trace":
		v.Trace = s.runAsPathTrace(r)
		v.Remote = v.Trace.Remote
	default:
		v.LG = s.runLookingGlass(r)
		v.Remote = v.LG.Remote
		v.Trace = s.blankTrace(r)
	}
	render(w, s.log, "explore.html", v)
}

func (s *Server) handleLookingGlass(w http.ResponseWriter, r *http.Request) {
	s.explore(w, r, "routes")
}

// handleDiagnostics keeps the /diagnostics URL working (bookmarks, old links); it
// renders the same merged page with the Diagnostics tab active.
func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	s.explore(w, r, "diag")
}
