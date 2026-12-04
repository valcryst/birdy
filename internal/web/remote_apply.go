package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

// remoteWriteTimeout bounds one write from this panel. It must outlast the
// target's own apply path: render, bird -p, configure check, and the configure
// timeout command that arms BIRD's revert timer. BIRD's safety timeout runs
// after the target has answered, so it is not part of this bound.
const remoteWriteTimeout = 3 * time.Minute

var (
	errRemoteCapabilitiesPayload = errors.New("the remote Birdy returned invalid capabilities")
	errRemotePreviewPayload      = errors.New("the remote Birdy returned an invalid change preview")
)

// remoteCapabilitiesPayload is what a capability answer must carry. readOnly is
// checked as a present key before it is decoded: a missing bool would read as
// false, and that would offer a write to a router that never said it accepts
// one.
var remoteCapabilitiesPayload = payloadShape{
	keys:   []string{"version", "birdMode", "readOnly", "configMode", "pendingApply"},
	strict: []string{"version", "birdMode", "readOnly", "configMode"},
}

// remotePreviewPayload is the redacted preview a target must answer with. A null
// check would read as rejected, and a null hash as "no candidate", so both are
// strict.
var remotePreviewPayload = payloadShape{
	keys: []string{
		"configMode", "ownership", "inSync", "renderErr", "draftErrs", "candidateHash",
		"runningHash", "added", "removed", "identical", "hunks", "check", "warnings", "wouldRemove",
	},
	strict: []string{
		"configMode", "ownership", "inSync", "renderErr", "candidateHash",
		"runningHash", "added", "removed", "identical", "check",
	},
	rows: []string{"hunks", "warnings", "wouldRemove"},
}

// remoteTargetView is what the selected target says about itself and what its
// redacted preview shows. It is nil when the target predates the capability API:
// such a router is observed only, because nothing on it would accept a remote
// apply.
type remoteTargetView struct {
	InstanceID int64
	Name       string
	Version    string
	BirdMode   string
	ConfigMode string
	ReadOnly   bool
	Pending    *remotePendingApply
	Preview    *remotePreview
	PreviewErr string
}

// fillRemoteTarget reads the target's capabilities and preview into v. A target
// that does not offer the capability API stays a read-only view; any other
// failure of the capability read fails the page, because the selection cannot be
// trusted to describe that router. A preview that fails is reported beside the
// change state it belongs to: without it the page offers no apply.
func (s *Server) fillRemoteTarget(ctx context.Context, instance store.Instance, v *changesView) error {
	client := s.remote(instance.BaseURL, instance.Token)
	caps, err := s.fetchRemoteCapabilities(ctx, instance.ID, client)
	if errors.Is(err, federation.ErrNotOffered) {
		v.ReadOnly = true
		return nil
	}
	if err != nil {
		return err
	}
	v.ReadOnly = caps.ReadOnly
	v.ConfigMode = caps.ConfigMode
	v.RemoteTarget = &remoteTargetView{
		InstanceID: instance.ID,
		Name:       instance.Name,
		Version:    caps.Version,
		BirdMode:   caps.BirdMode,
		ConfigMode: caps.ConfigMode,
		ReadOnly:   caps.ReadOnly,
		Pending:    caps.PendingApply,
	}
	s.fillRemotePreview(ctx, client, instance.ID, v.RemoteTarget)
	return nil
}

// fetchRemoteCapabilities reads and shape-checks the target's self-description.
// Every page that offers a remote write gates on this answer, so the payload check
// lives here rather than beside each caller. ErrNotOffered is returned as it came:
// each page says in its own words what such a target serves.
func (s *Server) fetchRemoteCapabilities(ctx context.Context, instanceID int64, client federation.Client) (remoteCapabilities, error) {
	body, err := client.FetchCapabilities(ctx)
	if err != nil {
		return remoteCapabilities{}, err
	}
	if err := checkPayload(body, remoteCapabilitiesPayload); err != nil {
		s.log.Error("incomplete remote capabilities", "instance", instanceID, "error", err)
		return remoteCapabilities{}, errRemoteCapabilitiesPayload
	}
	var caps remoteCapabilities
	if err := json.Unmarshal(body, &caps); err != nil {
		s.log.Error("invalid remote capabilities", "instance", instanceID, "error", err)
		return remoteCapabilities{}, errRemoteCapabilitiesPayload
	}
	return caps, nil
}

// fillRemotePreview attaches the target's redacted diff. Its failure is not the
// page's failure: the change state above it is still what the target reported,
// and the page then offers no apply because there is no hash to release.
func (s *Server) fillRemotePreview(ctx context.Context, client federation.Client, instanceID int64, target *remoteTargetView) {
	body, err := client.FetchPreview(ctx)
	if err != nil {
		target.PreviewErr = err.Error()
		return
	}
	if err := checkPayload(body, remotePreviewPayload); err != nil {
		s.log.Error("incomplete remote change preview", "instance", instanceID, "error", err)
		target.PreviewErr = errRemotePreviewPayload.Error()
		return
	}
	var preview remotePreview
	if err := json.Unmarshal(body, &preview); err != nil {
		s.log.Error("invalid remote change preview", "instance", instanceID, "error", err)
		target.PreviewErr = errRemotePreviewPayload.Error()
		return
	}
	target.Preview = &preview
}

// pinnedRemoteInstance resolves the router a rendered remote form was built for.
func (s *Server) pinnedRemoteInstance(w http.ResponseWriter, r *http.Request) (store.Instance, bool) {
	return s.pinRemoteFormTarget(w, r, "/changes",
		"The selected router changed while this page was open, so nothing was sent. Review it again.")
}

// pinRemoteFormTarget is the one place a rendered form's router is checked: the
// form's selection is compared with the one selected now before the target is
// resolved or contacted. A mismatch means the operator moved the switcher while
// the page was open, so the write must not land on the router selected now.
func (s *Server) pinRemoteFormTarget(w http.ResponseWriter, r *http.Request, back, changed string) (store.Instance, bool) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return store.Instance{}, false
	}
	pinned, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("instance")), 10, 64)
	if err != nil || pinned <= 0 || pinned != selectedInstanceID(r) {
		s.flashRedirect(w, r, back, changed, true)
		return store.Instance{}, false
	}
	instance, ok, err := s.store.GetInstance(pinned)
	if err != nil {
		s.serverError(w, "resolve the selected instance", err)
		return store.Instance{}, false
	}
	if !ok {
		s.flashRedirect(w, r, back, errRemoteInstanceGone.Error(), true)
		return store.Instance{}, false
	}
	return instance, true
}

// remotePinnedFormOnLocalSelection reports whether a form rendered for a remote
// router reached this instance's own save path. Switching to Local while that page
// is open leaves the form's instance field in the body, and a local record of the
// same name would otherwise take a change meant for the target.
func remotePinnedFormOnLocalSelection(r *http.Request) bool {
	if selectedInstanceID(r) != 0 {
		return false
	}
	pinned, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("instance")), 10, 64)
	return err == nil && pinned > 0
}

// handleRemoteApply sends the apply command to the target whose preview the page
// showed. The local --read-only mode does not stop it: that flag covers this
// node's own BIRD, and the target decides with its own.
func (s *Server) handleRemoteApply(w http.ResponseWriter, r *http.Request) {
	instance, ok := s.pinnedRemoteInstance(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteWriteTimeout)
	defer cancel()
	outcome, err := s.remote(instance.BaseURL, instance.Token).Apply(ctx, federation.ApplyCommand{
		Soft:         r.FormValue("soft") == "on",
		AckRisks:     r.FormValue("ackRisks") == "on",
		ExpectedHash: strings.TrimSpace(r.FormValue("expectedHash")),
	})
	if err != nil {
		s.remoteWriteFailed(w, r, instance, "apply", err)
		return
	}
	s.auditAs(r, store.EventConfigApply,
		fmt.Sprintf("Applied the config on %s from this panel (version %d)", instance.Name, outcome.PendingID))
	s.flashRedirect(w, r, "/changes", instance.Name+": "+outcome.Message, false)
}

// remotePendingAction is the two commands that act on an apply the target holds
// armed, in the words the audit trail uses for them.
type remotePendingAction struct {
	name      string // the command and its refusal wording
	auditVerb string // "Confirmed" or "Rolled back"
	kind      string // store.EventConfigApply or store.EventConfigRevert
	invoke    func(federation.Client, context.Context, int64) (federation.ApplyOutcome, error)
}

var (
	remoteConfirmAction = remotePendingAction{
		name: "confirm", auditVerb: "Confirmed",
		kind: store.EventConfigApply,
		invoke: func(c federation.Client, ctx context.Context, id int64) (federation.ApplyOutcome, error) {
			return c.ConfirmApply(ctx, id)
		},
	}
	remoteRollbackAction = remotePendingAction{
		name: "rollback", auditVerb: "Rolled back",
		kind: store.EventConfigRevert,
		invoke: func(c federation.Client, ctx context.Context, id int64) (federation.ApplyOutcome, error) {
			return c.RollbackApply(ctx, id)
		},
	}
)

func (s *Server) handleRemoteConfirm(w http.ResponseWriter, r *http.Request) {
	s.remotePendingCommand(w, r, remoteConfirmAction)
}

func (s *Server) handleRemoteRollback(w http.ResponseWriter, r *http.Request) {
	s.remotePendingCommand(w, r, remoteRollbackAction)
}

// remotePendingCommand confirms or rolls back the pending apply the rendered
// page named. Both the instance and the pending id are pinned: the target
// compares the id again under its own apply lock.
func (s *Server) remotePendingCommand(w http.ResponseWriter, r *http.Request, action remotePendingAction) {
	instance, ok := s.pinnedRemoteInstance(w, r)
	if !ok {
		return
	}
	pendingID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("pendingId")), 10, 64)
	if err != nil || pendingID <= 0 {
		s.flashRedirect(w, r, "/changes",
			"This form did not name the apply it was rendered for, so nothing was sent. Reload and review it.", true)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteWriteTimeout)
	defer cancel()
	outcome, err := action.invoke(s.remote(instance.BaseURL, instance.Token), ctx, pendingID)
	if err != nil {
		s.remoteWriteFailed(w, r, instance, action.name, err)
		return
	}
	s.auditAs(r, action.kind, fmt.Sprintf("%s the apply on %s from this panel (version %d)", action.auditVerb, instance.Name, pendingID))
	s.flashRedirect(w, r, "/changes", instance.Name+": "+outcome.Message, false)
}

// remoteWriteFailed reports a refused or unreachable write. A refusal is the
// target's own sentence, which its apply flow shapes and masks; anything else is
// an error the federation client already stripped of the URL and answer bytes.
func (s *Server) remoteWriteFailed(w http.ResponseWriter, r *http.Request, instance store.Instance, action string, err error) {
	var refusal *federation.RemoteRefusal
	if errors.As(err, &refusal) {
		s.log.Warn("remote write refused", "instance", instance.ID, "action", action,
			"status", refusal.Status, "reason", refusal.Message)
		s.flashRedirect(w, r, "/changes", instance.Name+" refused the "+action+": "+refusal.Message, true)
		return
	}
	s.log.Error("remote write failed", "instance", instance.ID, "action", action, "error", err)
	s.flashRedirect(w, r, "/changes", "Could not "+action+" on "+instance.Name+": "+err.Error(), true)
}
