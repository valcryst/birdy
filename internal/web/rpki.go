package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/birdversion"
	"github.com/floreabogdan/birdy/internal/poller"
	"github.com/floreabogdan/birdy/internal/store"
)

// rpkiInvalidLimit is the page size of the live-invalids list. It used to be a hard
// cap — the first 200 and no way to see the rest — which is no good when the whole
// point is counting what you would lose by switching to reject.
const rpkiInvalidLimit = 50

// isROATable reports whether a table name is an RPKI ROA table (birdy renders them
// as rpki4/rpki6). Their entries are ROAs, not routes: they appear in a "show route
// count" and would otherwise pollute any total taken from it.
func isROATable(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "rpki")
}

type rpkiView struct {
	remoteState

	Active   string             `json:"-"`
	ReadOnly bool               `json:"-"`
	Servers  []store.RPKIServer `json:"servers"`
	// Live indexes the running BIRD protocols so an RTR session's state shows
	// up here once a config carrying it has been applied.
	Live map[string]protoRow `json:"live"`
	// Feeds is what each running RTR session says about its data, by name.
	Feeds map[string]rpkiFeedRow `json:"feeds"`

	// Policies is every import policy and what it does about RPKI — including the
	// ones doing nothing, because "which of my policies is not validating, and who
	// does it carry?" is the question this page should answer. HasLogging gates the
	// dry-run panel: only a log-only policy tags invalids for it to count.
	Policies   []rpkiPolicyRow `json:"policies"`
	HasLogging bool            `json:"hasLogging"`

	// Invalids are the routes BIRD is currently tagging RPKI-invalid in log-only
	// mode — exactly what a policy would drop if switched to reject. Populated
	// only when a policy is in log-only mode (that is what tags them).
	Invalids    []birdc.RouteEntry `json:"invalids"`
	InvalidsErr string             `json:"invalidsErr,omitempty"`
	// InvalidTotal is how many routes carry the tag, across every routing table —
	// the number the dry run exists to produce. BIRD counts them itself, so asking
	// costs one command, not a walk of the whole RIB across the socket.
	// InvalidByTable breaks it down (master4 / master6), because "600 of them are
	// v6" is the next thing you want to know.
	InvalidTotal   int                     `json:"invalidTotal"`
	InvalidByTable []birdc.RouteCountEntry `json:"invalidByTable"`
	// InvalidsHasMore travels so the reading side rebuilds the pager; a pager
	// built here would carry this router's own links.
	InvalidsHasMore bool `json:"invalidsHasMore"`

	// ServerPager pages the RTR list; Pager pages the dry run.
	ServerPager Pager  `json:"-"`
	Pager       Pager  `json:"-"`
	Flash       string `json:"-"`
}

// rpkiPolicyRow is one import policy on the "which policies validate" table: what
// it does about RPKI, and — the part a list of names could never tell you — which
// peers ride on it. That is the blast radius of switching it to reject.
type rpkiPolicyRow struct {
	Name  string   `json:"name"`
	ROV   string   `json:"rov"` // off | log | reject
	Peers []string `json:"peers"`
}

func (r rpkiPolicyRow) Validates() bool { return r.ROV == store.ROVLog || r.ROV == store.ROVReject }

// rpkiFeedRow is one RTR session as the RPKI page shows it: whether its data is
// moving (session, serial and how long that serial has stood still) and how much
// of it there is. The ROA count is the number to hold against another router on
// the same cache; the age alone does not say "stale", because a healthy cache can
// go hours without a new serial.
type rpkiFeedRow struct {
	Live        bool   `json:"live"`
	Status      string `json:"status"`
	Established bool   `json:"established"`
	Version     int    `json:"version"`
	HasSession  bool   `json:"hasSession"`
	SessionID   int64  `json:"sessionId"`
	Serial      int64  `json:"serial"`
	ROAs4       int    `json:"roas4"`
	ROAs6       int    `json:"roas6"`
	SerialAge   string `json:"serialAge"`
}

func feedRows(feeds map[string]poller.RPKIFeed, now time.Time) map[string]rpkiFeedRow {
	rows := make(map[string]rpkiFeedRow, len(feeds))
	for name, f := range feeds {
		rows[name] = rpkiFeedRow{
			Live: true, Status: f.Cache.Status, Established: f.Cache.Status == "Established",
			Version: f.Cache.Version, HasSession: f.Cache.SessionID >= 0 && f.Cache.Serial >= 0,
			SessionID: f.Cache.SessionID, Serial: f.Cache.Serial,
			ROAs4: f.ROAs4, ROAs6: f.ROAs6, SerialAge: ageText(f.SerialAge(now)),
		}
	}
	return rows
}

// ageText renders a duration at the precision an operator reads it at: "4d 2h",
// "3h 10m", "7m".
func ageText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}

type rpkiFormView struct {
	Active   string
	ReadOnly bool
	IsNew    bool
	Server   store.RPKIServer
	Errs     map[string]string
	// StoredName is the name the server is saved under. A form re-rendered
	// after a failed rename posts back to it, not to the name the operator typed.
	StoredName string
}

// rpkiInvalidPage fixes the dry run's page size here so the page asked of the
// target matches the pager drawn from its answer.
func rpkiInvalidPage(r *http.Request) (offset, limit int) {
	offset, limit = parsePageParams(r)
	if limit == defaultPageSize {
		limit = rpkiInvalidLimit
	}
	return offset, limit
}

// rpkiDryRunFailedOnWire replaces the target's dry-run error in every answer that
// travels: BIRD's sentence can quote the control socket on the target's host.
const rpkiDryRunFailedOnWire = "the router did not answer the dry-run query; run it on that router to see why."

const remoteRPKIFailure = "Could not read the remote RPKI state: "

var errRemoteRPKIPayload = errors.New("the remote Birdy returned invalid RPKI state")

// A list may be null (the empty state); a null element would draw a server,
// policy or route the target never named, a null dry-run fact as "nothing to drop".
var rpkiPayload = payloadShape{
	keys:   []string{"servers", "live", "feeds", "policies", "hasLogging", "invalids", "invalidTotal", "invalidByTable", "invalidsHasMore"},
	strict: []string{"hasLogging", "invalidTotal", "invalidsHasMore"},
	rows:   []string{"servers", "policies", "invalids", "invalidByTable"},
}

func (s *Server) buildRPKIView(r *http.Request) (rpkiView, error) {
	servers, err := s.store.ListRPKIServers()
	if err != nil {
		return rpkiView{}, fmt.Errorf("list RPKI servers: %w", err)
	}
	policies, err := s.store.ListPolicies()
	if err != nil {
		return rpkiView{}, fmt.Errorf("list policies: %w", err)
	}
	v := rpkiView{Active: "rpki", ReadOnly: s.readOnly, Servers: servers,
		Live: s.liveStates(), Feeds: feedRows(s.poller.RPKIFeeds(), time.Now())}
	// Which peers ride on each import policy. A policy that validates nothing but
	// carries every session is a very different thing from one nobody uses, and the
	// old list of names could not tell them apart.
	peerNames := map[int64][]string{}
	if peers, err := s.store.ListPeers(); err == nil {
		for _, peer := range peers {
			imports, _, err := s.store.PeerPolicies(peer.ID)
			if err != nil {
				continue
			}
			for _, pol := range imports {
				peerNames[pol.ID] = append(peerNames[pol.ID], peer.Name)
			}
		}
	}
	for _, p := range policies {
		if !p.IsImport() {
			continue // RPKI validation is an import-side check; export policies cannot do it
		}
		v.Policies = append(v.Policies, rpkiPolicyRow{Name: p.Name, ROV: p.ROV, Peers: peerNames[p.ID]})
		if p.ROV == store.ROVLog {
			v.HasLogging = true
		}
	}

	// The dry-run: while a policy is in log-only mode, BIRD tags invalids with
	// RPKI_INVALID instead of dropping them. List them so the operator can count
	// what they would lose before switching to reject.
	if v.HasLogging {
		if settings, ok, err := s.store.GetSettings(); err == nil && ok && settings.LocalASN.Valid {
			asn := settings.LocalASN.Int64

			// Ask BIRD how many there are before asking for a page of them. This is
			// the answer the dry run is for — "742 routes would be dropped" — and it
			// also gives the pager a real page count.
			if counts, err := s.client.RoutesRPKIInvalidCount(r.Context(), asn); err != nil {
				v.InvalidsErr = err.Error()
			} else {
				for _, c := range counts {
					if isROATable(c.Table) {
						continue // the ROA tables hold ROAs, not routes; they never match
					}
					v.InvalidTotal += c.Routes
					if c.Routes > 0 {
						v.InvalidByTable = append(v.InvalidByTable, c)
					}
				}
			}

			offset, limit := rpkiInvalidPage(r)
			page, err := s.client.RoutesRPKIInvalidPage(r.Context(), asn, offset, limit)
			if err != nil {
				v.InvalidsErr = err.Error()
			} else {
				for _, tbl := range page.Tables {
					v.Invalids = append(v.Invalids, tbl.Routes...)
				}
				v.InvalidsHasMore = page.HasMore
				v.Pager = newPager(r, offset, limit, len(v.Invalids), v.InvalidTotal, page.HasMore)
			}
		}
	}
	return v, nil
}

func (s *Server) selectedRPKIView(r *http.Request) (rpkiView, error) {
	id := selectedInstanceID(r)
	if id == 0 {
		return s.buildRPKIView(r)
	}
	v := rpkiView{Active: "rpki", ReadOnly: true, remoteState: remoteState{Remote: true}}
	if err := s.remoteRPKI(r, id, &v); err != nil {
		v.RemoteErr = remoteRPKIFailure + err.Error()
	}
	return v, nil
}

// remoteRPKI asks for the page the browser requested, because only the target can
// read its BIRD; the pager is built here from the total the answer reported.
func (s *Server) remoteRPKI(r *http.Request, id int64, v *rpkiView) error {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
	}
	if err != nil || !ok {
		return errRemoteInstanceGone
	}
	offset, limit := rpkiInvalidPage(r)
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchRPKI(ctx, offset, limit)
	if err != nil {
		return err
	}
	if err := checkPayload(body, rpkiPayload); err != nil {
		s.log.Error("incomplete remote RPKI payload", "instance", id, "error", err)
		return errRemoteRPKIPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote RPKI payload", "instance", id, "error", err)
		return errRemoteRPKIPayload
	}
	v.Pager = newPager(r, offset, limit, len(v.Invalids), v.InvalidTotal, v.InvalidsHasMore)
	return nil
}

func (s *Server) handleRPKIPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedRPKIView(r)
	if err != nil {
		s.serverError(w, "read the RPKI page", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	offset, limit := parsePageParamsNamed(r, "soffset")
	page := pageSlice(v.Servers, offset, limit)
	v.ServerPager = pagerForNamed(r, "soffset", offset, limit, len(page), len(v.Servers))
	v.Servers = page
	render(w, s.log, "rpki.html", v)
}

// A dry-run failure is replaced here, not in the builder: this is the only surface
// that leaves the router, and BIRD's sentence quotes a socket path on this host.
func (s *Server) apiRPKI(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedRPKIView(r)
	if err != nil {
		s.serverError(w, "read the RPKI state", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	if v.InvalidsErr != "" {
		v.InvalidsErr = rpkiDryRunFailedOnWire
	}
	writeJSON(w, v)
}

func (s *Server) handleRPKINew(w http.ResponseWriter, r *http.Request) {
	// Timers that match what most operators run: refresh every 15 minutes,
	// retry after 90 seconds, expire after two days.
	srv := store.RPKIServer{Port: 323, Enabled: true, Refresh: 900, Retry: 90, Expire: 172800}
	render(w, s.log, "rpki_form.html", rpkiFormView{Active: "rpki", ReadOnly: s.readOnly, IsNew: true, Server: srv})
}

func (s *Server) handleRPKIEdit(w http.ResponseWriter, r *http.Request) {
	srv, ok := namedEntity(s, w, r, s.store.GetRPKIServerByName, "RPKI server")
	if !ok {
		return
	}
	render(w, s.log, "rpki_form.html", rpkiFormView{Active: "rpki", ReadOnly: s.readOnly, Server: srv})
}

func rpkiFromForm(r *http.Request) store.RPKIServer {
	return store.RPKIServer{
		Name:        r.FormValue("name"),
		Description: strings.TrimSpace(r.FormValue("description")),
		Host:        r.FormValue("host"),
		Port:        formInt(r, "port"),
		Enabled:     r.FormValue("enabled") == "on",
		Refresh:     formInt(r, "refresh"),
		Retry:       formInt(r, "retry"),
		Expire:      formInt(r, "expire"),
		MaxVersion:  formInt(r, "maxVersion"),
	}
}

func (s *Server) handleRPKISave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	isNew := r.PathValue("name") == ""
	srv := rpkiFromForm(r)

	if !isNew {
		existing, ok := namedEntity(s, w, r, s.store.GetRPKIServerByName, "RPKI server")
		if !ok {
			return
		}
		srv.ID = existing.ID
	}

	errs := srv.Validate()
	keepStoredName(errs, r.PathValue("name"), srv.Name)
	if err := s.refuseTemplateName(srv.Name, errs); err != nil {
		s.serverError(w, "check name", err)
		return
	}
	// Disabling the last RTR server while a policy still validates would render
	// a config in which nothing is checked. Refuse, and say why.
	if len(errs) == 0 && !srv.Enabled {
		if msg := s.lastEnabledServerGuard(srv); msg != "" {
			errs["enabled"] = msg
		}
	}

	if len(errs) == 0 {
		var err error
		if isNew {
			_, err = s.store.CreateRPKIServer(srv)
		} else {
			err = s.store.UpdateRPKIServer(srv)
		}
		if err != nil {
			if isUniqueViolation(err) {
				errs["name"] = "An RPKI server with this name already exists."
			} else {
				s.serverError(w, "save RPKI server", err)
				return
			}
		}
	}
	if len(errs) == 0 {
		s.audit(r, savedVerb(isNew)+" RPKI server "+srv.Name)
		s.flashRedirect(w, r, "/rpki", "Saved "+srv.Name, false)
		return
	}
	render(w, s.log, "rpki_form.html", rpkiFormView{Active: "rpki", ReadOnly: s.readOnly, IsNew: isNew, StoredName: r.PathValue("name"), Server: srv, Errs: errs})
}

// lastEnabledServerGuard returns a message when turning this server off would
// leave a validating policy with no ROA data at all.
func (s *Server) lastEnabledServerGuard(srv store.RPKIServer) string {
	servers, err := s.store.ListRPKIServers()
	if err != nil {
		return ""
	}
	for _, other := range servers {
		if other.ID != srv.ID && other.Enabled {
			return "" // another server still feeds the ROA tables
		}
	}
	policies, err := s.store.ListPolicies()
	if err != nil {
		return ""
	}
	var validating []string
	for _, p := range policies {
		if p.ROV == store.ROVReject || p.ROV == store.ROVLog {
			validating = append(validating, p.Name)
		}
	}
	if len(validating) == 0 {
		return ""
	}
	return "This is the last enabled RTR server, and " + strings.Join(validating, ", ") +
		" still validates against it. Without ROA data every route would be \"unknown\" and nothing would be checked. Turn RPKI off on those policies first."
}

// handleRPKIRestart bounces one RTR session: a new TCP connection to the cache,
// which against an anycast cache may land on a healthier backend. It is the
// remedy for a feed that stays connected and refreshing while its serial and ROA
// count stand still. birdy leaves the decision to the operator, who can see the
// serial, its age and the ROA count on this page: a healthy public cache has been
// seen to go hours without a new serial, so a timer cannot tell stale from quiet.
func (s *Server) handleRPKIRestart(w http.ResponseWriter, r *http.Request) {
	srv, ok := namedEntity(s, w, r, s.store.GetRPKIServerByName, "RPKI server")
	if !ok {
		return
	}
	if s.readOnly {
		s.flashRedirect(w, r, "/rpki", "birdy is running read-only, so it sends no commands to BIRD.", true)
		return
	}
	if !srv.Enabled {
		s.flashRedirect(w, r, "/rpki", srv.Name+" is disabled, so BIRD is not running it.", true)
		return
	}
	// The name comes from the model, and the command acts on whatever BIRD has
	// under that name right now. Restart only what the last poll saw running as
	// an RPKI protocol of exactly this name: not a BGP session that happens to
	// share it, and not a name BIRD does not have — for which BIRD's answer is
	// an error at best, and for a keyword such as "all" every protocol at once.
	if row, live := s.liveStates()[srv.Name]; !live || row.Proto != "RPKI" {
		s.flashRedirect(w, r, "/rpki", "BIRD is not running an RPKI protocol named "+srv.Name+
			" (as of birdy's last poll), so there is nothing to restart. Apply the config first if this server is new.", true)
		return
	}
	if s.bird3Writer() != nil {
		if err := birdversion.CheckBinary(r.Context(), s.birdBinary); err != nil {
			s.flashRedirect(w, r, "/rpki", "BIRD write blocked: "+err.Error(), true)
			return
		}
	}
	if err := s.client.RestartProtocol(r.Context(), srv.Name); err != nil {
		s.flashRedirect(w, r, "/rpki", "Could not restart "+srv.Name+": "+err.Error(), true)
		return
	}
	if err := s.store.InsertAudit(s.actor(r), store.EventRPKIRestart, "Restarted the RTR session "+srv.Name); err != nil {
		s.log.Warn("could not record the RTR restart", "error", err)
	}
	s.poller.RefreshRPKISoon()
	s.flashRedirect(w, r, "/rpki", "Restarted "+srv.Name+". BIRD is reconnecting to the cache; the new session shows here within seconds.", false)
}

func (s *Server) handleRPKIDelete(w http.ResponseWriter, r *http.Request) {
	srv, ok := namedEntity(s, w, r, s.store.GetRPKIServerByName, "RPKI server")
	if !ok {
		return
	}
	if srv.Enabled {
		if msg := s.lastEnabledServerGuard(srv); msg != "" {
			s.flashRedirect(w, r, "/rpki", "Could not delete "+srv.Name+": "+msg, false)
			return
		}
	}
	if err := s.store.DeleteRPKIServer(srv.ID); err != nil {
		s.serverError(w, "delete RPKI server", err)
		return
	}
	s.audit(r, "deleted RPKI server "+srv.Name)
	s.flashRedirect(w, r, "/rpki", "Deleted "+srv.Name, false)
}
