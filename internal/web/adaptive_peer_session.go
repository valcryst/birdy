package web

import (
	"net/http"

	"github.com/floreabogdan/birdy/internal/birdversion"
	"github.com/floreabogdan/birdy/internal/store"
)

func (s *Server) handleAdaptivePeerEnable(w http.ResponseWriter, r *http.Request) {
	s.adaptivePeerSessionAction(w, r, true)
}

func (s *Server) handleAdaptivePeerDisable(w http.ResponseWriter, r *http.Request) {
	s.adaptivePeerSessionAction(w, r, false)
}

// adaptivePeerSessionAction sends one enable or disable command for a peer's running
// session. It stores no draft and writes no config file, so the session returns to
// what the block declares as soon as BIRD loads the configuration again.
func (s *Server) adaptivePeerSessionAction(w http.ResponseWriter, r *http.Request, enable bool) {
	verb, past, done, effect := "disable", "Disabled", "disabled", "is shut now"
	if enable {
		verb, past, done, effect = "enable", "Enabled", "enabled", "starts now"
	}
	adaptive, ok := s.adaptiveConfigMode(w)
	if !ok {
		return
	}
	if !adaptive {
		s.flashRedirect(w, r, "/peers", "Switching a session at run time is an adaptive-mode action."+
			" Native mode switches the peer in birdy's model; use the toggle in the list and apply it to reach BIRD.", true)
		return
	}
	if s.readOnly {
		s.flashRedirect(w, r, "/peers", "birdy is running read-only, so it sends no commands to BIRD.", true)
		return
	}
	name := r.PathValue("name")
	// The command addresses one protocol by name, so it goes only to a BGP session the
	// last poll read under exactly this name. A name BIRD does not run is an error at
	// best, and a pattern or "all" would hit protocols that are not this peer.
	live, polled := s.adaptiveLiveSessions()
	switch {
	case !polled:
		s.flashRedirect(w, r, "/peers", "birdy has no completed poll, so it cannot tell whether BIRD runs "+
			name+"; nothing was sent.", true)
		return
	case live[name].Name == "":
		s.flashRedirect(w, r, "/peers", "BIRD is not running a BGP protocol named "+name+
			" (as of birdy's last poll), so there is nothing to "+verb+".", true)
		return
	}
	if s.bird3Writer() != nil {
		if err := birdversion.CheckBinary(r.Context(), s.birdBinary); err != nil {
			s.flashRedirect(w, r, "/peers", "BIRD write blocked: "+err.Error(), true)
			return
		}
	}
	changed, err := s.client.SetProtocolEnabled(r.Context(), name, enable)
	if err != nil {
		s.flashRedirect(w, r, "/peers", "Could not "+verb+" "+name+": "+err.Error(), true)
		return
	}
	if !changed {
		s.flashRedirect(w, r, "/peers", "BIRD reported "+name+" was already "+done+
			". The config files are unchanged.", false)
		return
	}
	s.auditAs(r, store.EventSessionToggle, done+" the BGP session "+name+" in BIRD; the config files are unchanged")
	s.flashRedirect(w, r, "/peers", past+" "+name+" in BIRD. The session "+effect+
		"; the config files are unchanged, so a reconfigure or restart puts it back to what the block declares.", false)
}
