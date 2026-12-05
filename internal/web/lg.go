package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
)

// lgRoute is a route decorated with its decoded communities for display.
type lgRoute struct {
	birdc.RouteEntry
	Comms []commChip
}

// lgTable groups decorated routes for one BIRD table.
type lgTable struct {
	Name   string
	Routes []lgRoute
}

type LGView struct {
	Active   string `json:"-"`
	ReadOnly bool   `json:"readOnly"`
	// Remote stays out of the JSON: a token holder reads a router's routes, not
	// this view's origin.
	Remote bool   `json:"-"`
	Type   string `json:"type"`
	Target string `json:"target"`
	All    bool   `json:"all"`
	// Table restricts a prefix lookup to one routing table; empty keeps BIRD's
	// default tables. A target echoes it back so a node that ignores it is caught.
	Table string `json:"table,omitempty"`
	// TableNames is the routing-table inventory, filled only by the API when a
	// caller asks for it with tables=1.
	TableNames []string  `json:"tableNames,omitempty"`
	Tables     []lgTable `json:"tables,omitempty"`
	Err        string    `json:"err,omitempty"`
	Ran        bool      `json:"ran"`
	Offset     int       `json:"offset"`
	Limit      int       `json:"limit"`
	HasMore    bool      `json:"hasMore"`
	// Sessions is the BIRD session state of the protocols the routes came from.
	// A caller opts in with sessions=1, and an older Birdy that does not know the
	// parameter answers without it.
	Sessions     map[string]lgSession `json:"sessions,omitempty"`
	WantSessions bool                 `json:"-"`
	// Pager draws the page controls, the same ones every other table in birdy has.
	Pager Pager `json:"-"`
}

var lgTypes = map[string]string{
	"for":      "Route for prefix / IP",
	"protocol": "Imported from peer",
	"export":   "Exported to peer",
	"noexport": "Rejected on export to peer",
}

func (s *Server) runLookingGlass(r *http.Request) LGView {
	offset, limit := parsePageParams(r)
	v := LGView{
		Active:   "lg",
		ReadOnly: s.readOnly,
		Type:     r.URL.Query().Get("type"),
		Target:   strings.TrimSpace(r.URL.Query().Get("target")),
		All:      r.URL.Query().Get("all") == "1",
		Table:    strings.TrimSpace(r.URL.Query().Get("table")),
		Offset:   offset,
		Limit:    limit,
		// Opt-in, so a caller that never asks pays for no snapshot read.
		WantSessions: r.URL.Query().Get("sessions") == "1",
	}
	if v.Type == "" {
		v.Type = "for"
	}
	return s.answerLookingGlass(r, v)
}

// answerLookingGlass runs one settled query against this router or the selected
// instance, for the Routes tab and for the AS-path trace, which asks the same
// question with "all" for the per-route attributes.
func (s *Server) answerLookingGlass(r *http.Request, v LGView) LGView {
	// Settle the form before asking either side: a blank target or an unknown type
	// must not spend a query, on the target any more than on this router.
	id := selectedInstanceID(r)
	if id != 0 {
		v.ReadOnly, v.Remote = true, true
	}
	if v.Target == "" {
		return v
	}
	if _, ok := lgTypes[v.Type]; !ok {
		v.Err = "unknown query type"
		return v
	}
	if v.Table != "" {
		if v.Type != "for" {
			v.Err = "a routing table applies to a prefix lookup only"
			return v
		}
		if birdc.ValidateRoutingTableName(v.Table) != nil {
			v.Err = "invalid routing table name"
			return v
		}
	}
	if id != 0 {
		return s.remoteLookingGlass(r, id, v)
	}
	return s.localLookingGlass(r, v)
}

func (s *Server) localLookingGlass(r *http.Request, v LGView) LGView {
	var page birdc.RoutePage
	var err error
	switch v.Type {
	case "for":
		if v.Table != "" {
			page, err = s.client.RoutesForTablePage(r.Context(), v.Target, v.Table, v.All, v.Offset, v.Limit)
			break
		}
		page, err = s.client.RoutesForPage(r.Context(), v.Target, v.All, v.Offset, v.Limit)
	case "protocol":
		page, err = s.client.RoutesByProtocolPage(r.Context(), v.Target, v.All, v.Offset, v.Limit)
	case "export":
		page, err = s.client.RoutesExportPage(r.Context(), v.Target, v.All, v.Offset, v.Limit)
	case "noexport":
		page, err = s.client.RoutesNoExportPage(r.Context(), v.Target, v.All, v.Offset, v.Limit)
	}
	v.Ran = true
	if err != nil {
		v.Err = err.Error()
		return v
	}
	v.Tables = s.decorateRoutes(page.Tables)
	if v.WantSessions {
		v.Sessions = s.localSessionContexts(v.Tables)
	}
	v.HasMore = page.HasMore
	v.Pager = lookingGlassPager(r, v)
	return v
}

const remoteLGFailure = "Could not read the remote looking glass: "

// remoteLGQueryFailed replaces the target's own sentence in transit: it comes
// from BIRD and can quote a path on the target's host.
const remoteLGQueryFailed = "The remote router could not run this query. Run it on that router to see why."

// errRemoteLGView keeps the decoder's message out: it quotes payload bytes.
var errRemoteLGView = errors.New("the remote Birdy returned invalid looking-glass data")

// remoteLGAnswer is what a target's /api/lg body is decoded into before any of it
// reaches the page. The echo fields are pointers so a missing one is told apart
// from a zero value, and the elements so a null is told apart from an empty table.
type remoteLGAnswer struct {
	Type    *string          `json:"type"`
	Target  *string          `json:"target"`
	All     *bool            `json:"all"`
	Table   *string          `json:"table"`
	Offset  *int             `json:"offset"`
	Limit   *int             `json:"limit"`
	Ran     *bool            `json:"ran"`
	HasMore *bool            `json:"hasMore"`
	Err     string           `json:"err"`
	Tables  []*remoteLGTable `json:"tables"`
	// Sessions is absent from an older Birdy, which leaves the graph without
	// session context.
	Sessions map[string]lgSession `json:"sessions"`
}

// remoteLGTable is one table of a remote answer.
type remoteLGTable struct {
	Name   string     `json:"Name"`
	Routes []*lgRoute `json:"Routes"`
}

// The pager is not on the wire and is rebuilt from the page the target reported;
// this router's BIRD is never asked and a failed read stays an error.
func (s *Server) remoteLookingGlass(r *http.Request, id int64, v LGView) LGView {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
	}
	if err != nil || !ok {
		v.Err = remoteLGFailure + errRemoteInstanceGone.Error()
		return v
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchLookingGlass(ctx, lookingGlassQuery(v))
	if err != nil {
		v.Err = remoteLGFailure + err.Error()
		return v
	}
	answer, err := decodeRemoteLG(body, v)
	if err != nil {
		s.log.Error("invalid remote looking-glass answer", "instance", id, "error", err)
		v.Err = remoteLGFailure + errRemoteLGView.Error()
		return v
	}
	// The target's BIRD refused the query: keep it an error so the empty-result
	// text does not claim the query found nothing.
	if answer.Err != "" {
		v.Err = remoteLGQueryFailed
		return v
	}
	v.Tables = answer.tables()
	if v.WantSessions {
		v.Sessions = collectSessions(v.Tables, func(protocol string) (lgSession, bool) {
			session, ok := answer.Sessions[protocol]
			return session, ok
		})
	}
	v.HasMore = *answer.HasMore
	v.Ran = true
	v.Pager = lookingGlassPager(r, v)
	return v
}

// An answer that names another query is not this query's result, and a null
// table or route would panic the template that walks it.
func decodeRemoteLG(body []byte, sent LGView) (remoteLGAnswer, error) {
	var answer remoteLGAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		return remoteLGAnswer{}, err
	}
	if answer.Type == nil || answer.Target == nil || answer.All == nil ||
		answer.Offset == nil || answer.Limit == nil || answer.Ran == nil || answer.HasMore == nil {
		return remoteLGAnswer{}, errors.New("the answer does not echo the query")
	}
	// This instance sends the trimmed target, so a padded echo is the same query.
	if *answer.Type != sent.Type || strings.TrimSpace(*answer.Target) != sent.Target ||
		*answer.All != sent.All || *answer.Offset != sent.Offset || *answer.Limit != sent.Limit {
		return remoteLGAnswer{}, fmt.Errorf("the answer echoes another query: type %q target %q offset %d limit %d",
			*answer.Type, *answer.Target, *answer.Offset, *answer.Limit)
	}
	// An older Birdy drops the unknown parameter and answers its default tables;
	// taking that for the chosen table would show the wrong routes as right.
	if sent.Table != "" && (answer.Table == nil || *answer.Table != sent.Table) {
		return remoteLGAnswer{}, errors.New("the answer does not echo the routing table")
	}
	if !*answer.Ran {
		return remoteLGAnswer{}, errors.New("the answer reports no finished query")
	}
	for i, table := range answer.Tables {
		if table == nil {
			return remoteLGAnswer{}, fmt.Errorf("table %d is null", i)
		}
		for j, route := range table.Routes {
			if route == nil {
				return remoteLGAnswer{}, fmt.Errorf("table %d route %d is null", i, j)
			}
		}
	}
	return answer, nil
}

// decodeRemoteLG has ruled out the nulls, so the pointers can be dereferenced here.
func (a remoteLGAnswer) tables() []lgTable {
	out := make([]lgTable, 0, len(a.Tables))
	for _, table := range a.Tables {
		routes := make([]lgRoute, 0, len(table.Routes))
		for _, route := range table.Routes {
			routes = append(routes, *route)
		}
		out = append(out, lgTable{Name: table.Name, Routes: routes})
	}
	return out
}

// Only the five query-form parameters travel: a tab marker or a stray parameter
// from the browser never reaches the target.
func lookingGlassQuery(v LGView) url.Values {
	all := "0"
	if v.All {
		all = "1"
	}
	q := url.Values{}
	q.Set("type", v.Type)
	q.Set("target", v.Target)
	q.Set("all", all)
	q.Set("offset", strconv.Itoa(v.Offset))
	q.Set("limit", strconv.Itoa(v.Limit))
	if v.Table != "" {
		q.Set("table", v.Table)
	}
	if v.WantSessions {
		q.Set("sessions", "1")
	}
	return q
}

// localTableNames returns no names when BIRD cannot list them: the inventory is a
// convenience, and the default lookup must keep working without it.
func (s *Server) localTableNames(ctx context.Context) []string {
	names, err := s.client.RoutingTables(ctx)
	if err != nil {
		s.log.Warn("could not list the routing tables", "error", err)
		return nil
	}
	return names
}

// remoteTableNames asks the selected instance for its inventory through the
// looking-glass contract. An older Birdy ignores tables=1 and sends none, which
// leaves the table choice out rather than guessing it.
func (s *Server) remoteTableNames(r *http.Request, id int64) []string {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil || !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchLookingGlass(ctx, url.Values{"type": {"for"}, "tables": {"1"}})
	if err != nil {
		s.log.Warn("could not list the remote routing tables", "instance", id, "error", err)
		return nil
	}
	var answer struct {
		TableNames []string `json:"tableNames"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		s.log.Warn("invalid remote routing-table inventory", "instance", id, "error", err)
		return nil
	}
	names := make([]string, 0, len(answer.TableNames))
	for _, name := range answer.TableNames {
		if birdc.ValidateRoutingTableName(name) == nil {
			names = append(names, name)
		}
	}
	return names
}

// Neither side knows a total, so the pager offers only the pages it can prove
// exist.
func lookingGlassPager(r *http.Request, v LGView) Pager {
	shown := 0
	for _, t := range v.Tables {
		shown += len(t.Routes)
	}
	return newPager(r, v.Offset, v.Limit, shown, TotalUnknown, v.HasMore)
}

// decorateRoutes annotates every route's communities with decoded labels so the
// looking glass can show what a route is tagged with, not just the raw tuples.
func (s *Server) decorateRoutes(tables []birdc.RouteTable) []lgTable {
	var localASN int64
	if st, ok, err := s.store.GetSettings(); err == nil && ok && st.LocalASN.Valid {
		localASN = st.LocalASN.Int64
	}
	semantic := s.semanticLabels(localASN)
	named := s.namedCommunities()
	out := make([]lgTable, 0, len(tables))
	for _, t := range tables {
		dt := lgTable{Name: t.Name, Routes: make([]lgRoute, 0, len(t.Routes))}
		for _, r := range t.Routes {
			dt.Routes = append(dt.Routes, lgRoute{RouteEntry: r, Comms: decodeCommunities(r.Communities, semantic, named)})
		}
		out = append(out, dt)
	}
	return out
}

// blankLG is the looking-glass view with no query run — just the form, for when
// the Routes tab is not the active one.
func (s *Server) blankLG() LGView {
	return LGView{Active: "lg", ReadOnly: s.readOnly, Type: "for"}
}

func (s *Server) apiLookingGlass(w http.ResponseWriter, r *http.Request) {
	v := s.runLookingGlass(r)
	// Only the API carries the inventory; the HTML looking glass has no table choice.
	if r.URL.Query().Get("tables") == "1" && selectedInstanceID(r) == 0 {
		v.TableNames = s.localTableNames(r.Context())
	}
	writeJSON(w, v)
}
