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

	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// configVersionRow is the only shape of a stored version that leaves this
// instance. The stored row carries the whole config with the real session
// passwords and is never encoded; a column added there cannot travel by default.
type configVersionRow struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Status    string    `json:"status"`
	Size      int       `json:"size"`
	SHA256    string    `json:"sha256"`
	Message   string    `json:"message"`
}

func configVersionRowOf(v store.ConfigVersion) configVersionRow {
	return configVersionRow{
		ID: v.ID, CreatedAt: v.CreatedAt, Status: v.Status,
		Size: v.Size, SHA256: v.SHA256, Message: v.Message,
	}
}

type historyView struct {
	remoteState

	Active   string             `json:"-"`
	ReadOnly bool               `json:"-"`
	Flash    string             `json:"-"`
	Versions []configVersionRow `json:"versions"`
	// Total travels so the instance that draws the table pages it with its own
	// links; the pager stays out because it would carry this router's links.
	Total int   `json:"total"`
	Pager Pager `json:"-"`
}

type versionView struct {
	Active   string
	ReadOnly bool
	Version  store.ConfigVersion
	Lines    []string // masked config, split for the numbered gutter
	Hunks    []birdconf.Hunk
	Added    int
	Removed  int
	OnDisk   bool // whether this version's text matches the file on disk now
	Pending  bool // a pending apply blocks re-applying an old version
}

// This instance's versions never stand in for a target that cannot answer.
const remoteHistoryFailure = "Could not read the remote apply history: "

var errRemoteHistoryPayload = errors.New("the remote Birdy returned invalid apply history")

// A null version list is an empty history; a null element would draw a row the
// target never reported, a null total would contradict the rows it counts.
var historyPayload = payloadShape{
	keys:   []string{"versions", "total"},
	strict: []string{"total"},
	rows:   []string{"versions"},
}

func (s *Server) buildHistoryView(r *http.Request) (historyView, error) {
	offset, limit := parsePageParams(r)
	total, err := s.store.CountConfigVersions()
	if err != nil {
		return historyView{}, fmt.Errorf("count config versions: %w", err)
	}
	versions, err := s.store.ListConfigVersionsPage(limit, offset)
	if err != nil {
		return historyView{}, fmt.Errorf("list config versions: %w", err)
	}
	rows := make([]configVersionRow, len(versions))
	for i, v := range versions {
		rows[i] = configVersionRowOf(v)
	}
	return historyView{
		Active: "changes", ReadOnly: s.readOnly,
		Versions: rows, Total: total,
		Pager: pagerFor(r, offset, limit, len(rows), total),
	}, nil
}

func (s *Server) selectedHistoryView(r *http.Request) (historyView, error) {
	id := selectedInstanceID(r)
	if id == 0 {
		return s.buildHistoryView(r)
	}
	v := historyView{Active: "changes", ReadOnly: true, remoteState: remoteState{Remote: true}}
	if err := s.remoteHistory(r, id, &v); err != nil {
		v.RemoteErr = remoteHistoryFailure + err.Error()
	}
	return v, nil
}

// The page the browser asked for is forwarded because only the target reads its
// rows; the pager is built here from the total the answer reported.
func (s *Server) remoteHistory(r *http.Request, id int64, v *historyView) error {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
	}
	if err != nil || !ok {
		return errRemoteInstanceGone
	}
	offset, limit := parsePageParams(r)
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchConfigHistory(ctx, offset, limit)
	if err != nil {
		return err
	}
	if err := checkPayload(body, historyPayload); err != nil {
		s.log.Error("incomplete remote apply history", "instance", id, "error", err)
		return errRemoteHistoryPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote apply history", "instance", id, "error", err)
		return errRemoteHistoryPayload
	}
	v.Pager = pagerFor(r, offset, limit, len(v.Versions), v.Total)
	return nil
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedHistoryView(r)
	if err != nil {
		s.serverError(w, "read the apply history", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	render(w, s.log, "history.html", v)
}

// The rows carry no config text: a stored version holds the whole config with the
// real session passwords and stays on the router that applied it.
func (s *Server) apiHistory(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedHistoryView(r)
	if err != nil {
		s.serverError(w, "read the apply history", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	writeJSON(w, v)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	v, err := s.versionFromPath(w, r)
	if err != nil {
		return
	}

	// Mask before anything reaches the browser: a stored version holds the real
	// session passwords that were written to disk.
	masked := birdconf.MaskPasswords(v.ConfigText)

	view := versionView{
		Active: "changes", ReadOnly: s.readOnly, Version: v,
		Lines: strings.Split(strings.TrimSuffix(masked, "\n"), "\n"),
	}
	if _, ok, err := s.store.PendingConfigVersion(); err == nil && ok {
		view.Pending = true
	}

	// Diff this version against what is on disk now, so "what would re-applying
	// change" is visible. Both sides masked, like the Changes diff. The on-disk
	// side is the logical config, reconstructed from the split files if needed.
	if live, exists, err := s.readLogicalConfig(); err == nil && exists {
		liveMasked := birdconf.MaskPasswords(live)
		view.OnDisk = liveMasked == masked
		view.Hunks = birdconf.Diff(liveMasked, masked, 3)
		view.Added, view.Removed = birdconf.Stat(view.Hunks)
	}

	render(w, s.log, "version.html", view)
}

// handleReapply feeds a stored version's config back through the apply pipeline.
// It is the emergency-rollback path: "the config from before worked, put it
// back", with the same timeout-armed safety as any apply.
func (s *Server) handleReapply(w http.ResponseWriter, r *http.Request) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if !s.canStartApply(w, r) {
		return
	}
	v, err := s.versionFromPath(w, r)
	if err != nil {
		return
	}
	set, err := s.fileSetFor(v)
	if err != nil {
		s.log.Error("stored version failed its checks at re-apply", "version", v.ID, "error", err)
		s.redirectChanges(w, r, "This version cannot be re-applied: what birdy stored for it does not pass its checks ("+
			err.Error()+"). Nothing was written.")
		return
	}
	// Emergency rollback defaults to soft: putting an old config back should not
	// bounce sessions that are currently fine.
	s.applyConfig(w, r, v.ConfigText, set, true)
}

func (s *Server) versionFromPath(w http.ResponseWriter, r *http.Request) (store.ConfigVersion, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return store.ConfigVersion{}, err
	}
	v, err := s.store.GetConfigVersion(id)
	if err == store.ErrNotFound {
		http.NotFound(w, r)
		return store.ConfigVersion{}, err
	}
	if err != nil {
		s.serverError(w, "get config version", err)
		return store.ConfigVersion{}, err
	}
	return v, nil
}
