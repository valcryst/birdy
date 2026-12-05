package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/poller"
	"github.com/floreabogdan/birdy/internal/store"
)

// Seeding RTR servers follows the peer seed: a router birdy did not build
// already runs RPKI protocols, and adopting it means describing them by hand.
// This page reads them from what the poller already holds (the protocol list
// and the per-feed detail, so opening it costs the router no extra socket round
// trip), and importing writes only birdy's model, never BIRD.

// rpkiSeedView is both the template data for GET /rpki/seed and the result of
// discovery.
type rpkiSeedView struct {
	Active   string
	ReadOnly bool
	Rows     []rpkiSeedRow
	// Message explains an empty table: BIRD unreachable, or nothing left to seed.
	Message string
}

// Importable counts the rows the operator can actually bring in, so the page can
// disable the button when there is nothing to do.
func (v rpkiSeedView) Importable() int {
	n := 0
	for _, r := range v.Rows {
		if r.Invalid == "" {
			n++
		}
	}
	return n
}

// rpkiSeedRow is one live RPKI protocol the model does not name. Feed is the
// presence-aware row the RPKI page shows, so the operator reads the same numbers
// in the same sense on both pages.
type rpkiSeedRow struct {
	Name   string
	Remote string
	Feed   rpkiFeedRow
	// Established is BIRD's RTR cache state, not the protocol state.
	Established bool
	State       string

	// Note carries review hints for a row birdy can import but had to assume
	// something about, such as a timer BIRD does not print.
	Note string
	// Invalid, when set, is why this session cannot be imported as-is; the row is
	// shown for context but has no checkbox.
	Invalid string
}

// rtrTransportSupported reports whether birdy can render the RTR transport BIRD
// reports. The model knows plain TCP only: a session over SSH or with TCP-MD5
// keys would lose its transport in the generated config, so it is not imported
// as if it were plain TCP. An empty transport is BIRD that predates them.
func rtrTransportSupported(transport string) bool {
	return transport == "" || strings.EqualFold(transport, "Unprotected over TCP")
}

// importRPKISeedSession re-reads one session from BIRD and creates the model
// server it describes. It reports false when the session is not importable as it
// stands (unreadable, down, another transport than plain TCP, or already taken by
// a name); the caller counts that as skipped.
func (s *Server) importRPKISeedSession(ctx context.Context, name string) (bool, error) {
	detail, err := s.client.ProtocolDetail(ctx, name)
	if err != nil || detail.RPKI == nil || detail.RPKI.CacheServer == "" {
		return false, nil
	}
	if !rtrTransportSupported(detail.RPKI.Transport) {
		return false, nil
	}
	srv, _ := seedRPKIServerFromCache(name, *detail.RPKI)
	errs := srv.Validate()
	if err := s.refuseTemplateName(srv.Name, errs); err != nil {
		return false, err
	}
	if len(errs) > 0 {
		return false, nil
	}
	if _, err := s.store.CreateRPKIServer(srv); err != nil {
		return false, nil
	}
	return true, nil
}

// seedRPKIServerFromCache maps one live RTR session to a proposed model server.
// It is pure so the mapping can be tested without a socket.
//
// The negotiated RTR version is deliberately not pinned: BIRD 2.16+ offers
// version 2 and steps down on its own, and a pin taken from one session would
// change behaviour when the cache next answers differently. An interval BIRD
// prints is pinned at the value it printed; one it hides because it is inactive
// is pinned at birdy's default. Either way the saved server carries all three
// intervals, and the note names the ones that came from the default, because the
// live config may differ there.
func seedRPKIServerFromCache(name string, c birdc.RPKICache) (store.RPKIServer, string) {
	srv := store.DefaultRPKIServer()
	srv.Name = name
	srv.Host = strings.TrimSpace(c.CacheServer)
	srv.Port = c.CachePort
	if srv.Port == 0 {
		// BIRD omits the port line only when the endpoint is on its transport default.
		srv.Port = defaultRTRPort(c.Transport)
	}

	var assumed []string
	for _, timer := range []struct {
		field string
		live  int
		set   *int
	}{
		{"refresh", c.Refresh, &srv.Refresh},
		{"retry", c.Retry, &srv.Retry},
		{"expire", c.Expire, &srv.Expire},
	} {
		if timer.live > 0 {
			*timer.set = timer.live
		} else {
			assumed = append(assumed, timer.field)
		}
	}

	note := ""
	if len(assumed) > 0 {
		note = "BIRD prints only an active timer; birdy's default applies to " +
			strings.Join(assumed, "/") + " and is pinned with the others"
	}
	return srv, note
}

// discoverRPKISeedRows lists the live RPKI protocols birdy's model does not name,
// each mapped to a proposed server. The second return is a message to show when
// the table is empty.
func (s *Server) discoverRPKISeedRows() ([]rpkiSeedRow, string) {
	state := s.poller.RPKIState()
	if state.Err != nil {
		return nil, "birdy could not read BIRD: " + state.Err.Error()
	}
	servers, err := s.store.ListRPKIServers()
	if err != nil {
		return nil, "birdy could not read its own RTR servers: " + err.Error()
	}

	var rows []rpkiSeedRow
	feeds := feedRows(state.Feeds, time.Now())
	for _, session := range unmanagedRPKISessions(rpkiLiveRows(state.Protocols), feeds, servers) {
		rows = append(rows, s.rpkiSeedRowForSession(session, state.Feeds[session.Name]))
	}

	msg := ""
	if len(rows) == 0 {
		msg = "birdy already models every RPKI protocol BIRD is running. Nothing to import."
	}
	return rows, msg
}

// rpkiSeedRowForSession proposes one unmodelled session as a model server, or
// says why it cannot be imported as-is. It reads the poller's feed rather than
// the control socket, so opening the page costs the router no extra query: the
// presence-aware row is for display, the raw cache for the server it would save.
func (s *Server) rpkiSeedRowForSession(session rpkiSession, feed poller.RPKIFeed) rpkiSeedRow {
	row := rpkiSeedRow{Name: session.Name, Feed: session.Feed, Established: session.Established, State: session.State}
	if !session.Feed.Live {
		row.Invalid = "birdy has not read this session yet; reload in a moment"
		return row
	}

	srv, note := seedRPKIServerFromCache(session.Name, feed.Cache)
	row.Note = note
	row.Remote = session.Feed.RemoteEndpoint()
	if feed.Cache.CacheServer == "" {
		// BIRD prints no cache block for a protocol that is administratively down,
		// so there is no endpoint to import.
		row.Invalid = "BIRD reports no cache for this protocol (it is down)"
		return row
	}
	if !rtrTransportSupported(feed.Cache.Transport) {
		row.Invalid = "BIRD runs this session over " + feed.Cache.Transport +
			"; birdy's model renders plain TCP only, so it cannot be imported as-is"
		return row
	}
	errs := srv.Validate()
	// A session named like a template would declare that name twice.
	if err := s.refuseTemplateName(srv.Name, errs); err != nil {
		row.Invalid = "could not check the name: " + err.Error()
	} else if len(errs) > 0 {
		row.Invalid = firstFieldError(errs)
	}
	return row
}

// adaptiveRPKISeedRefusal answers the seed page and its save in adaptive mode. The seed
// imports what BIRD runs into birdy's model, and these config files never read that
// model, so a stored row would only look like a change that never reaches BIRD.
const adaptiveRPKISeedRefusal = "birdy's RTR seed imports sessions into its own database, and these config files " +
	"never read that database. Add the protocol rpki block to the files by hand; it then shows up on the RPKI page."

func (s *Server) handleRPKISeedPage(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.flashRedirect(w, r, adaptiveRPKIPath, adaptiveRPKISeedRefusal, true)
		return
	}
	rows, msg := s.discoverRPKISeedRows()
	render(w, s.log, "rpki_seed.html", rpkiSeedView{
		Active: "rpki", ReadOnly: s.readOnly, Rows: rows, Message: msg,
	})
}

// handleRPKISeedSave imports the checked sessions. It re-reads each one from BIRD
// rather than trusting the posted values, so what lands in the model is what the
// router actually has; a session already modelled (or gone) since the page loaded
// is skipped, not duplicated. This writes only birdy's model, so like the peer
// seed it works in read-only mode.
func (s *Server) handleRPKISeedSave(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.flashRedirect(w, r, adaptiveRPKIPath, adaptiveRPKISeedRefusal, true)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	include := map[string]bool{}
	for _, name := range r.Form["include"] {
		include[name] = true
	}

	modelled := map[string]bool{}
	if servers, err := s.store.ListRPKIServers(); err == nil {
		for _, srv := range servers {
			modelled[srv.Name] = true
		}
	}

	var created, skipped []string
	state := s.poller.RPKIState()
	for _, proto := range state.Protocols {
		name := proto.Summary.Name
		if !include[name] || modelled[name] {
			continue
		}
		imported, err := s.importRPKISeedSession(r.Context(), name)
		if err != nil {
			s.serverError(w, "check RTR server name", err)
			return
		}
		if !imported {
			skipped = append(skipped, name)
			continue
		}
		created = append(created, name)
	}

	if len(created) > 0 {
		s.audit(r, fmt.Sprintf("imported %d RTR server(s) from BIRD: %s", len(created), strings.Join(created, ", ")))
	}
	msg := fmt.Sprintf("Imported %d RTR server(s) from BIRD", len(created))
	if len(skipped) > 0 {
		msg += fmt.Sprintf("; skipped %d (%s)", len(skipped), strings.Join(skipped, ", "))
	}
	s.flashRedirect(w, r, "/rpki", msg, false)
}
