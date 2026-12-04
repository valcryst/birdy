package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

// maxRemoteCommandBytes covers the three flags of an apply and one pending id.
const maxRemoteCommandBytes = 4 << 10

// apiApply answers POST /api/apply: the target builds its own candidate, checks
// it and arms BIRD, exactly as its own Apply button would. The command must name
// the hash of the candidate the operator previewed.
func (s *Server) apiApply(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeJSONError(w, http.StatusForbidden, readOnlyRefusal)
		return
	}
	command, ok := decodeRemoteCommand[federation.ApplyCommand](w, r)
	if !ok {
		return
	}
	if command.ExpectedHash == "" {
		writeJSONError(w, http.StatusBadRequest, "an apply needs the candidate hash from the preview")
		return
	}
	out := &applyOutcome{}
	answer := newAPIAnswer()
	form := applyCommandRequest(r, command)
	form = form.WithContext(context.WithValue(form.Context(), expectedHashKey, command.ExpectedHash))
	form = form.WithContext(context.WithValue(form.Context(), applyOutcomeKey, out))

	s.applyMu.Lock()
	s.runApply(answer, form)
	pending, hasPending, err := s.store.PendingConfigVersion()
	s.applyMu.Unlock()
	switch {
	case answer.wrote:
		s.writeApplyRefusal(w, answer, out)
	case err != nil:
		s.serverError(w, "read the pending apply", err)
	case out.pendingID == 0 || !hasPending || pending.ID != out.pendingID:
		s.writeApplyRefusal(w, answer, out)
	default:
		writeJSON(w, federation.ApplyOutcome{
			PendingID: pending.ID, PendingSecs: pendingSeconds(pending), Message: remotePendingMessage,
		})
	}
}

// apiApplyConfirm answers POST /api/apply/confirm for the pending apply the
// central named.
func (s *Server) apiApplyConfirm(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeJSONError(w, http.StatusForbidden, readOnlyRefusal)
		return
	}
	reference, ok := decodeRemoteCommand[federation.ApplyReference](w, r)
	if !ok {
		return
	}
	if reference.PendingID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "a confirm needs the id of the pending apply")
		return
	}
	out := &applyOutcome{}
	answer := newAPIAnswer()
	form := r.WithContext(context.WithValue(r.Context(), applyOutcomeKey, out))

	s.applyMu.Lock()
	pending, acting := s.pendingForCommand(answer, form, reference.PendingID, "Nothing to confirm: the apply already resolved.", s.currentPendingApply)
	if acting {
		s.confirmPendingApply(answer, form, pending)
	}
	confirmed := acting && s.configVersionStatus(pending.ID) == store.ConfigConfirmed
	s.applyMu.Unlock()

	if answer.wrote || !confirmed {
		s.writeApplyRefusal(w, answer, out)
		return
	}
	writeJSON(w, federation.ApplyOutcome{Message: "Confirmed."})
}

// apiApplyRollback answers POST /api/apply/rollback for the pending apply the
// central named.
func (s *Server) apiApplyRollback(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeJSONError(w, http.StatusForbidden, readOnlyRefusal)
		return
	}
	reference, ok := decodeRemoteCommand[federation.ApplyReference](w, r)
	if !ok {
		return
	}
	if reference.PendingID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "a rollback needs the id of the pending apply")
		return
	}
	out := &applyOutcome{}
	answer := newAPIAnswer()
	form := r.WithContext(context.WithValue(r.Context(), applyOutcomeKey, out))

	s.applyMu.Lock()
	pending, acting := s.pendingForCommand(answer, form, reference.PendingID, "Nothing to roll back.", s.readPendingApply)
	if acting {
		s.rollbackPendingApply(answer, form, pending)
	}
	reverted := acting && s.configVersionStatus(pending.ID) == store.ConfigReverted
	s.applyMu.Unlock()

	if answer.wrote || !reverted {
		s.writeApplyRefusal(w, answer, out)
		return
	}
	writeJSON(w, federation.ApplyOutcome{Message: "Rolled back."})
}

// readOnlyRefusal is the target's own boundary, answered as a 403 to a token
// and a browser alike: read-only mode on the target refuses every write.
const readOnlyRefusal = "birdy is running in read-only mode; writes are disabled"

type pendingApplyReader func(http.ResponseWriter, *http.Request, string) (store.ConfigVersion, bool)

// The caller holds applyMu so a stale ID cannot act on a newer apply.
func (s *Server) pendingForCommand(w http.ResponseWriter, r *http.Request, pendingID int64, nothing string, read pendingApplyReader) (store.ConfigVersion, bool) {
	pending, ok := read(w, r, nothing)
	if !ok {
		return store.ConfigVersion{}, false
	}
	if pending.ID != pendingID {
		s.redirectChangesPublic(w, r, "The pending apply is not the one this page showed, so nothing was sent. Reload and review it.")
		return store.ConfigVersion{}, false
	}
	return pending, true
}

// configVersionStatus reads a version's status, "" when it cannot be read. The
// caller has already reported the refusal by then; this only decides the answer.
func (s *Server) configVersionStatus(id int64) string {
	version, err := s.store.GetConfigVersion(id)
	if err != nil {
		return ""
	}
	return version.Status
}

// The shared flow is also used locally, where a rejection may quote BIRD output.
func (s *Server) writeApplyRefusal(w http.ResponseWriter, answer *apiAnswer, out *applyOutcome) {
	status, message := http.StatusConflict, out.publicMessage
	if answer.wrote {
		status = answer.status
	}
	if message == "" {
		message = "The target refused the command. Review Changes on the target for details."
	}
	writeJSONError(w, status, message)
}

// applyCommandRequest puts a command's flags where the shared apply flow reads
// them, so the browser's form and the API's JSON body run one flow. The body is
// dropped: the flow reads those two flags and nothing else from the request.
func applyCommandRequest(r *http.Request, command federation.ApplyCommand) *http.Request {
	query := url.Values{}
	if command.Soft {
		query.Set("soft", "on")
	}
	if command.AckRisks {
		query.Set("ackRisks", "on")
	}
	clone := r.Clone(r.Context())
	clone.URL.RawQuery = query.Encode()
	clone.Body = http.NoBody
	clone.ContentLength = 0
	return clone
}

// decodeRemoteCommand reads one JSON command off the request body.
func decodeRemoteCommand[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var command T
	if err := json.NewDecoder(io.LimitReader(r.Body, maxRemoteCommandBytes)).Decode(&command); err != nil {
		writeJSONError(w, http.StatusBadRequest, "the command is not readable JSON")
		return command, false
	}
	return command, true
}

// Preserve the HTTP status, never the local response body.
type apiAnswer struct {
	header http.Header
	status int
	wrote  bool
}

func newAPIAnswer() *apiAnswer { return &apiAnswer{header: http.Header{}} }

func (a *apiAnswer) Header() http.Header { return a.header }

func (a *apiAnswer) WriteHeader(status int) {
	if a.wrote {
		return
	}
	a.status = status
	a.wrote = true
}

func (a *apiAnswer) Write(b []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	return len(b), nil
}
