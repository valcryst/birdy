package web

import (
	"context"
	"net/http"
	"strings"
)

// writeGuard turns away every apply endpoint in read-only mode. Read-only is the
// hard boundary between viewing and touching the router.
func (s *Server) writeGuard(w http.ResponseWriter) bool {
	if s.readOnly {
		http.Error(w, "birdy is running in read-only mode; writes are disabled", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) lockConfigOperation(w http.ResponseWriter, r *http.Request) (func(), bool) {
	release, err := s.store.LockConfigOperation()
	if err != nil {
		s.log.Warn("cannot lock config operation", "error", err)
		s.redirectChangesPublic(w, r, "Cannot start a config operation while the local config lock is unavailable. Nothing was written.")
		return nil, false
	}
	return release, true
}

// The caller holds both locks so a mode switch cannot bypass this check while
// the apply stages files but has not yet recorded its pending version.
func (s *Server) canStartApply(w http.ResponseWriter, r *http.Request) bool {
	if err := s.reconcilePending(); err != nil {
		s.serverError(w, "reconcile pending", err)
		return false
	}
	if _, ok, err := s.store.PendingConfigVersion(); err != nil {
		s.serverError(w, "pending check", err)
		return false
	} else if ok {
		s.redirectChangesPublic(w, r, "There is already a pending apply; confirm or roll it back first.")
		return false
	}
	return true
}

// establishedSessions is the set of BGP sessions up right now, captured as the
// baseline before an apply so the pending panel can flag any that go down.
func (s *Server) establishedSessions() []string {
	var out []string
	for _, row := range s.liveStates() {
		if row.IsBGP() && row.Up {
			out = append(out, row.Name)
		}
	}
	return out
}

// emitEvent records an event and forwards it to the alert destinations, so an
// apply, a confirm, and especially an auto-revert reach whoever is on call —
// not just the timeline. Mirrors the poller's own emit.
func (s *Server) emitEvent(kind, protocol, message string) {
	if err := s.store.InsertEvent(kind, protocol, message); err != nil {
		s.log.Warn("failed to record event", "error", err)
	}
	if s.notifier != nil {
		s.notifier.Notify(kind, protocol, message)
	}
}

// emitAuditedEvent is emitEvent for an operator-initiated config action: it
// records the acting user on the timeline (the audit trail for who touched the
// router) and still alerts.
func (s *Server) emitAuditedEvent(r *http.Request, kind, message string) {
	if err := s.store.InsertAudit(s.actor(r), kind, message); err != nil {
		s.log.Warn("failed to record event", "error", err)
	}
	if s.notifier != nil {
		s.notifier.Notify(kind, "", message)
	}
}

// alwaysUnreloadable is the protocol birdy renders into every config that BIRD
// can never reload: a direct protocol has no import to re-run, so `reload all`
// lists it as failed every time (verified on BIRD 2.17.5).
const alwaysUnreloadable = "direct1"

// reloadFilters re-runs import/export filters on the routes already in the table,
// so a soft reconfigure's filter changes actually take hold without restarting —
// and so without bouncing — any session. It is best-effort: a peer that does not
// support route-refresh cannot be re-imported without a restart, which BIRD
// reports per protocol while reloading the rest, so a non-OK result is a warning,
// not a failure — the config birdy applied stands either way. Returns a note
// when something was off, for the operator-facing flash.
func (s *Server) reloadFilters(ctx context.Context, reason string) (ok bool, note string) {
	res, err := s.client.Reload(ctx)
	if err != nil {
		s.log.Warn("reload failed", "when", reason, "error", err)
		return false, ""
	}
	if !res.OK {
		s.log.Warn("reload reported an issue", "when", reason, "message", res.Message)
		return false, res.Message
	}
	var failed []string
	for _, p := range res.Failed {
		if p != alwaysUnreloadable {
			failed = append(failed, p)
		}
	}
	if len(failed) > 0 {
		s.log.Warn("BIRD could not reload some protocols", "when", reason, "protocols", failed)
		return false, "BIRD could not reload " + strings.Join(failed, ", ")
	}
	return true, ""
}
