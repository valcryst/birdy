package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/valcryst/birdy-ng/internal/birdc"
)

// SessionDetailView is the live view of one BIRD protocol, served at
// /peers/{name}. A peer is what birdy's model says should run; this page shows
// what BIRD is actually doing with it, which is not always the same thing.
type SessionDetailView struct {
	Active   string               `json:"-"`
	ReadOnly bool                 `json:"readOnly"`
	Tab      string               `json:"-"`
	Name     string               `json:"name"`
	Detail   birdc.ProtocolDetail `json:"detail"`
	Err      string               `json:"err,omitempty"`
	// Configured reports whether birdy's model has a peer of this name, so the
	// page can offer a link to its configuration instead of a dead end — and so
	// a peer BIRD has never heard of reads as "not applied" rather than an error.
	Configured bool `json:"configured"`

	// Imported/Exported are the recent route-count history for this session, drawn
	// as sparklines. Empty until the poller has recorded at least two samples. Each
	// point keeps its timestamp: hovering the chart names the count and the moment.
	Imported Series `json:"imported,omitempty"`
	Exported Series `json:"exported,omitempty"`

	// Set only on a central Birdy showing another instance's session; never
	// part of the JSON, so what a token holder reads is unchanged.
	InstanceRemote bool   `json:"-"`
	InstanceName   string `json:"-"`
}

// HasHistory reports whether there are enough samples to draw a trend.
func (v SessionDetailView) HasHistory() bool { return len(v.Imported) >= 2 }

func (s *Server) buildSessionDetailView(ctx context.Context, name string) SessionDetailView {
	v := SessionDetailView{Active: "peers/all", ReadOnly: s.readOnly, Name: name}
	if _, err := s.store.GetPeerByName(name); err == nil {
		v.Configured = true
	}
	if samples, err := s.store.ListSamples(name, time.Now().Add(-peerHistoryWindow)); err == nil {
		for _, sm := range samples {
			v.Imported = append(v.Imported, Point{Ts: sm.Ts.UnixMilli(), V: sm.Imported})
			v.Exported = append(v.Exported, Point{Ts: sm.Ts.UnixMilli(), V: sm.Exported})
		}
		v.Imported = downsample(v.Imported, peerHistoryPoints)
		v.Exported = downsample(v.Exported, peerHistoryPoints)
	}
	detail, err := s.client.ProtocolDetail(ctx, name)
	if err != nil {
		v.Err = err.Error()
		return v
	}
	v.Detail = detail
	return v
}

func (s *Server) handlePeerDetail(w http.ResponseWriter, r *http.Request) {
	v := s.selectedSessionDetailView(r)
	v.Tab = tabParam(r, "general", "bird")
	render(w, s.log, "peer_detail.html", v)
}

func (s *Server) apiPeerDetail(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.selectedSessionDetailView(r))
}

// selectedSessionDetailView follows the router selection. A token read never
// has one (requireDashboardAuth drops its cookies), so it always gets the
// local session. A remote failure is reported as such, never filled with this
// instance's data.
func (s *Server) selectedSessionDetailView(r *http.Request) SessionDetailView {
	name := r.PathValue("name")
	id := selectedInstanceID(r)
	if id == 0 {
		return s.buildSessionDetailView(r.Context(), name)
	}
	v := SessionDetailView{Active: "peers/all", ReadOnly: true, Name: name, InstanceRemote: true}
	instance, ok, err := s.store.GetInstance(id)
	if err != nil || !ok {
		v.Err = "The selected Birdy instance is unavailable."
		return v
	}
	v.InstanceName = instance.Name
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchPeerDetail(ctx, name)
	if err != nil {
		v.Err = "Could not read the remote session: " + err.Error()
		return v
	}
	var remote SessionDetailView
	if err := json.Unmarshal(body, &remote); err != nil || remote.Name != name {
		v.Err = "The remote Birdy returned invalid peer data."
		return v
	}
	remote.Active, remote.ReadOnly, remote.Name = "peers/all", true, name
	remote.InstanceRemote, remote.InstanceName = true, instance.Name
	if remote.Err != "" {
		remote.Err = "The remote BIRD reported: " + remote.Err
	}
	return remote
}

// handleLegacySessionDetail keeps /sessions/{name} bookmarks alive now that the
// live view lives beside the peer it belongs to.
func (s *Server) handleLegacySessionDetail(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/peers/"+url.PathEscape(r.PathValue("name")), http.StatusMovedPermanently)
}

// liveStates indexes the poll snapshot by protocol name, so the peers list can
// show whether each configured peer is actually running.
func (s *Server) liveStates() map[string]protoRow {
	rows, _, _ := buildProtoRows(s.poller.Snapshot())
	out := make(map[string]protoRow, len(rows))
	for _, r := range rows {
		out[r.Name] = r
	}
	return out
}
