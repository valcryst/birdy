package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

const (
	remoteModelPeerTimeout = 12 * time.Second

	remoteModelPeerOlderTarget    = "This target does not offer the adaptive peer contract, so no neighbor is read or changed from here."
	remoteModelPeerTargetReadOnly = "This target runs --read-only, so it refuses changes to its config files. Drop that flag on the router itself to change a neighbor from here."
	remoteModelPeerTargetNative   = "This target runs native mode: its peers come from birdy's own model, not from config files a neighbor change could rewrite."
	remoteModelPeerNotEditable    = "The target will not change this peer's neighbor right now: the peer may inherit its address, its files may not be the ones birdy adopted, or a draft may be waiting for an apply."
	remoteModelPeerPinChanged     = "The selected router changed while this page was open, so nothing was sent. Review it again."
	remoteModelPeerNotAnAddress   = "A neighbor must be a single IPv4 or IPv6 address."
)

// ReadOnly describes the selected target, not this panel.
type remoteModelPeerView struct {
	Active string
	remoteState
	InstanceName string
	InstanceID   int64
	Name         string
	Neighbor     string
	ConfigMode   string
	Version      string
	ReadOnly     bool
	CanSave      bool
	Why          string
	Err          string
	Flash        string
}

type remoteModelPeerState struct {
	caps   remoteCapabilities
	peer   federation.ModelPeer
	reason string
}

func (s *Server) handleRemoteModelPeer(w http.ResponseWriter, r *http.Request) {
	v := remoteModelPeerView{
		Active: "peers", remoteState: remoteState{Remote: true},
		InstanceID: selectedInstanceID(r), Name: r.PathValue("name"), Flash: s.flashMsg(w, r),
	}
	instance, ok, err := s.store.GetInstance(v.InstanceID)
	if err != nil {
		s.serverError(w, "resolve the selected instance", err)
		return
	}
	if !ok {
		v.Err = errRemoteInstanceGone.Error()
		render(w, s.log, "remote_peer_model.html", v)
		return
	}
	v.InstanceName = instance.Name
	ctx, cancel := context.WithTimeout(r.Context(), remoteModelPeerTimeout)
	defer cancel()
	state, stateErr := s.readRemoteModelPeerState(ctx, instance.ID, s.remote(instance.BaseURL, instance.Token), v.Name)
	v.ConfigMode, v.Version, v.ReadOnly = state.caps.ConfigMode, state.caps.Version, state.caps.ReadOnly
	if stateErr != nil {
		s.log.Warn("cannot read the remote peer", "instance", instance.ID, "peer", v.Name, "error", stateErr)
		v.Err = "Could not read " + v.Name + " from " + instance.Name + ": " + stateErr.Error()
		render(w, s.log, "remote_peer_model.html", v)
		return
	}
	v.Neighbor, v.Why = state.peer.Neighbor, state.reason
	v.CanSave = state.reason == ""
	render(w, s.log, "remote_peer_model.html", v)
}

func (s *Server) remoteNeighborEditOffered(r *http.Request, instanceID int64) bool {
	instance, ok, err := s.store.GetInstance(instanceID)
	if err != nil {
		s.log.Warn("cannot resolve the selected instance for the neighbor link", "instance", instanceID, "error", err)
		return false
	}
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteModelPeerTimeout)
	defer cancel()
	caps, err := s.fetchRemoteCapabilities(ctx, instance.ID, s.remote(instance.BaseURL, instance.Token))
	if err != nil {
		s.log.Warn("cannot read the remote capabilities for the neighbor link", "instance", instance.ID, "error", err)
		return false
	}
	return caps.ConfigMode == store.ConfigModeAdaptive && !caps.ReadOnly
}

// A target refusal is view state; it need not hide the rest of the page.
func (s *Server) readRemoteModelPeerState(ctx context.Context, instanceID int64, client federation.Client, name string) (remoteModelPeerState, error) {
	caps, err := s.fetchRemoteCapabilities(ctx, instanceID, client)
	if errors.Is(err, federation.ErrNotOffered) {
		return remoteModelPeerState{reason: remoteModelPeerOlderTarget}, nil
	}
	if err != nil {
		return remoteModelPeerState{}, err
	}
	state := remoteModelPeerState{caps: caps}
	if caps.ConfigMode != store.ConfigModeAdaptive {
		// Native files are not the source of truth, so there is no neighbor to
		// read; a native target that is also read-only must not be asked for one.
		state.reason = remoteModelPeerTargetNative
		return state, nil
	}
	if caps.ReadOnly {
		// The peer is still read, so the page can show it beside the refusal.
		state.reason = remoteModelPeerTargetReadOnly
	}
	peer, err := client.FetchModelPeer(ctx, name)
	if errors.Is(err, federation.ErrNotOffered) {
		state.reason = remoteModelPeerOlderTarget
		return state, nil
	}
	if err != nil {
		var refusal *federation.RemoteRefusal
		if errors.As(err, &refusal) {
			state.reason = refusal.Message
			return state, nil
		}
		return state, err
	}
	state.peer = peer
	if state.reason == "" && !peer.Editable {
		state.reason = remoteModelPeerNotEditable
	}
	return state, nil
}

func (s *Server) handleRemoteModelPeerSave(w http.ResponseWriter, r *http.Request) {
	instance, ok := s.pinRemoteFormTarget(w, r, "/peers", remoteModelPeerPinChanged)
	if !ok {
		return
	}
	name := r.PathValue("name")
	neighbor := strings.TrimSpace(r.FormValue("neighbor"))
	if !isAddress(neighbor) {
		s.flashRedirect(w, r, remoteModelPeerPath(name), remoteModelPeerNotAnAddress, true)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteWriteTimeout)
	defer cancel()
	saved, err := s.remote(instance.BaseURL, instance.Token).SaveModelPeer(ctx, name, neighbor)
	if err != nil {
		s.remoteModelPeerSaveFailed(w, r, instance, name, err)
		return
	}
	s.audit(r, fmt.Sprintf("staged neighbor %s for peer %s on %s from this panel (draft revision %d)",
		neighbor, name, instance.Name, saved.Revision))
	s.flashRedirect(w, r, remoteModelPeerPath(name), fmt.Sprintf(
		"%s staged neighbor %s for %s (draft revision %d). Review it under Changes on that router and apply it there.",
		instance.Name, neighbor, name, saved.Revision), false)
}

func (s *Server) remoteModelPeerSaveFailed(w http.ResponseWriter, r *http.Request, instance store.Instance, name string, err error) {
	var refusal *federation.RemoteRefusal
	if errors.As(err, &refusal) {
		s.log.Warn("remote peer change refused", "instance", instance.ID, "peer", name,
			"status", refusal.Status, "reason", refusal.Message)
		s.flashRedirect(w, r, remoteModelPeerPath(name), instance.Name+" refused the change: "+refusal.Message, true)
		return
	}
	s.log.Error("remote peer change failed", "instance", instance.ID, "peer", name, "error", err)
	s.flashRedirect(w, r, remoteModelPeerPath(name), "Could not change the peer on "+instance.Name+": "+err.Error(), true)
}

func remoteModelPeerPath(name string) string {
	return "/peers/" + url.PathEscape(name) + "/edit"
}
