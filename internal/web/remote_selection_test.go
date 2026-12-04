package web

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

const remoteTargetToken = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

const (
	remoteCandidateHash = "1111111111111111111111111111111111111111111111111111111111111111"
	remoteRunningHash   = "2222222222222222222222222222222222222222222222222222222222222222"
)

const (
	localOnlyPeer    = "edge_v4"
	localOnlyEvent   = "local-only-event"
	localOnlyLGRoute = "198.51.100.0/24"
)

const (
	localOnlyPolicy    = "local_only_policy"
	localOnlyPrefixSet = "LOCAL_ONLY_PREFIXES"
	localOnlyASSet     = "AS_LOCAL_ONLY"
	localOnlyCommunity = "local_only_community"
	localOnlyRoute     = "198.18.0.0/15"
	localOnlyTemplate  = "local_only_template"
)

func newRemoteFederationTarget(t *testing.T) *httptest.Server {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
			t.Errorf("unexpected federation request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/dashboard":
			fmt.Fprint(w, `{"protocols":[{"name":"remote_v4","proto":"BGP","state":"up","info":"Established","up":true,"imported":42},{"name":"zero_routes","proto":"BGP","hasCounts":true}],`+
				`"recentEvents":[{"id":7,"ts":"2026-01-01T10:00:00Z","kind":"session_up","protocol":"remote_v4","message":"remote event"}],"sessionUnmanaged":1}`)
		case "/api/events":
			fmt.Fprint(w, `{"events":[{"id":7,"ts":"2026-01-01T10:00:00Z","kind":"session_up","protocol":"remote_v4","message":"remote event"}]}`)
		case "/api/peers/remote_v4":
			fmt.Fprint(w, `{"name":"remote_v4","detail":{"Summary":{"Name":"remote_v4","Proto":"BGP","State":"up","Info":"Established"},"BGPState":"Established"}}`)
		case "/api/peers/remote_v4/routes":
			fmt.Fprint(w, `{"name":"remote_v4","dir":"protocol","tables":[{"Name":"master4","Routes":[{"Network":"192.0.2.0/24","Type":"unicast","Protocol":"remote_v4"}]}]}`)
		case "/api/model/policies":
			fmt.Fprint(w, `{"imports":[{"ID":11,"Name":"remote_in","Direction":"import","DefaultRoute":"reject","MinLenV4":8,"MaxLenV4":24,"BogonASNs":"all","ROV":"off","AcceptOnlySetID":{"Int64":12,"Valid":true}}],`+
				`"exports":[{"ID":13,"Name":"remote_out","Direction":"export","AnnounceFromCustomer":true}],`+
				`"inUse":{"11":1},"templateUse":{},"setNames":{"12":"REMOTE_POLICY_SET"}}`)
		case "/api/model/prefix-sets":
			fmt.Fprint(w, `{"sets":[{"ID":21,"Name":"REMOTE_PREFIXES","Family":"ipv4","Originate":true,"OriginateAction":"blackhole",`+
				`"Entries":[{"ID":1,"Prefix":"100.64.0.0/10"},{"ID":2,"Prefix":"100.128.0.0/9"}]}],"inUse":{"21":2}}`)
		case "/api/model/as-sets":
			fmt.Fprint(w, `{"bgpq4":true,"sets":[{"ID":31,"Name":"AS_REMOTE","Source":"AS-REMOTE","AutoRefresh":true,`+
				`"Entries":[{"ID":1,"Low":64500,"High":64500},{"ID":2,"Low":64510,"High":64520}]}],"inUse":{}}`)
		case "/api/model/communities":
			fmt.Fprint(w, `{"defs":[{"ID":41,"Name":"remote_community","Large":false,"A":65535,"B":666,"Builtin":true}]}`)
		case "/api/model/static-routes":
			fmt.Fprint(w, `{"routes":[{"ID":51,"Prefix":"203.0.113.0/24","Action":"via","NextHop":"192.0.2.1","Enabled":true}]}`)
		case "/api/model/peer-templates":
			fmt.Fprint(w, `{"templates":[{"ID":61,"Name":"remote_template","Role":"ix_peer","ImportLimit":2000,`+
				`"ImportLimitAction":"restart","EnforceFirstAS":true,"GTSM":true}],"usage":{"61":1}}`)
		case "/api/lg":
			q := r.URL.Query()
			offset, _ := strconv.Atoi(q.Get("offset"))
			limit, _ := strconv.Atoi(q.Get("limit"))
			if limit <= 0 {
				limit = defaultPageSize
			}
			fmt.Fprintf(w, `{"readOnly":true,"type":%q,"target":%q,"all":%t,"ran":true,`+
				`"offset":%d,"limit":%d,"hasMore":true,"tables":[`+
				`{"Name":"master4","Routes":[{"Network":"203.0.113.0/24","Type":"unicast","Protocol":"remote_v4","Since":"2026-07-08","Primary":true,"Preference":100,"ASPath":"64496 64500","NextHop":"via 192.0.2.1 on eno1","LocalPref":"100","Origin":"IGP",`+
				`"Comms":[{"Text":"(65535, 666)","Name":"BLACKHOLE","Kind":"wellknown"},{"Text":"(65551, 1, 3000)","Name":"FROM_CUSTOMER","Kind":"origin"}]}]},`+
				`{"Name":"master6","Routes":[{"Network":"2001:db8::/32","Type":"unicast","Protocol":"remote_v4","Since":"2026-07-09","Primary":true,"Preference":100,"ASPath":"64496 64500","NextHop":"via 2001:db8::1 on eno1",`+
				`"Comms":[{"Text":"(65535, 65281)","Name":"NO_EXPORT","Kind":"wellknown"}]}]}]}`,
				q.Get("type"), q.Get("target"), q.Get("all") == "1", offset, limit)
		case "/api/rpki":
			fmt.Fprint(w, `{"servers":[`+
				`{"ID":1,"Name":"remote_rtr_off","Description":"Cold standby","Host":"192.0.2.53","Port":3323,"Enabled":false,"Refresh":900,"Retry":90,"Expire":172800},`+
				`{"ID":2,"Name":"remote_rtr_on","Description":"Validator","Host":"192.0.2.54","Port":3323,"Enabled":true,"Refresh":900,"Retry":90,"Expire":172800,"MaxVersion":1}],`+
				`"live":{"remote_rtr_on":{"name":"remote_rtr_on","proto":"RPKI","table":"---","state":"up","since":"2026-11-12","info":"Established","up":true}},`+
				`"feeds":{"remote_rtr_on":{"live":true,"status":"Established","established":true,"version":2,"hasSession":true,"sessionId":25012,"serial":41,"roas4":795569,"roas6":237784,"serialAge":"3h 10m"}},`+
				`"policies":[{"name":"REMOTE_IMPORT","rov":"log","peers":["remote_v4"]},{"name":"REMOTE_UNCHECKED","rov":"off","peers":[]}],`+
				`"hasLogging":true,`+
				`"invalids":[{"Network":"203.0.113.0/24","Type":"unicast","Protocol":"remote_v4","ASPath":"64496 64500"},`+
				`{"Network":"2001:db8:dead::/48","Type":"unicast","Protocol":"remote_v4","ASPath":"64496 64501"}],`+
				`"invalidTotal":2,`+
				`"invalidByTable":[{"Table":"master4","Routes":1},{"Table":"master6","Routes":1}],`+
				`"invalidsHasMore":false}`)
		case "/api/bmp":
			fmt.Fprint(w, `{"stations":[`+
				`{"ID":1,"Name":"remote_bmp_off","Description":"Cold standby","Address":"192.0.2.60","Port":1790,"Enabled":false},`+
				`{"ID":2,"Name":"remote_bmp_on","Description":"Collector","Address":"192.0.2.61","Port":1790,"Enabled":true,"PrePolicy":true,"PostPolicy":true,"TxBufferLimit":64}],`+
				`"live":{"remote_bmp_on":{"name":"remote_bmp_on","proto":"BMP","table":"---","state":"up","since":"2026-11-12","info":"Established","up":true}}}`)
		case "/api/changes":
			fmt.Fprint(w, remoteChangesBody())
		case "/api/capabilities":
			// Read-only on purpose: this stand-in predates nobody, but the page
			// tests here assert what a target that refuses writes renders.
			fmt.Fprint(w, `{"version":"0.8.0-dev","birdMode":"bird3","readOnly":true,"configMode":"adaptive",`+
				`"pendingApply":{"id":17,"secs":47,"message":"Applied from the central panel"}}`)
		case "/api/changes/preview":
			fmt.Fprint(w, `{"configMode":"adaptive","ownership":"edited","inSync":false,"renderErr":"","draftErrs":[],`+
				`"candidateHash":"`+remoteCandidateHash+`","runningHash":"`+remoteRunningHash+`",`+
				`"added":3,"removed":1,"identical":false,`+
				`"hunks":[{"OldStart":1,"OldCount":1,"NewStart":1,"NewCount":1,"Lines":[`+
				`{"Op":45,"Text":"-neighbor 192.0.2.9;"},{"Op":43,"Text":"+neighbor 10.77.3.4;"}]}],`+
				`"check":{"OK":true,"Output":"","Skipped":""},`+
				`"warnings":[{"Severity":"danger","Peer":"remote_v4","Message":"remote danger finding"}],`+
				`"wouldRemove":[]}`)
		case "/api/changes/history":
			fmt.Fprint(w, `{"versions":[`+
				`{"id":2,"createdAt":"2026-11-20T10:00:00Z","status":"confirmed","size":4096,"sha256":"`+remoteRunningHash+`","message":"remote apply two"},`+
				`{"id":1,"createdAt":"2026-11-19T10:00:00Z","status":"reverted","size":2048,"sha256":"`+remoteCandidateHash+`","message":"remote apply one"}],`+
				`"total":2}`)
		default:
			t.Errorf("unexpected remote path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(target.Close)
	return target
}

func remoteChangesBody() string {
	return `{"ownership":"edited","pending":true,"pendingSecs":47,"pendingMessage":"Applied from the central panel",` +
		`"inSync":false,"applyTimeout":120,` +
		`"liveSessions":[{"name":"remote_v4","proto":"BGP","table":"---","state":"up","since":"2026-11-12","info":"Established","up":true}],` +
		`"regressed":["remote_v4"],` +
		`"renderErr":"","liveErr":"",` +
		`"added":3,"removed":1,"identical":false,` +
		`"check":{"OK":true,"Output":"","Skipped":""},` +
		`"warnings":[{"Severity":"danger","Peer":"remote_v4","Message":"remote danger finding"}],` +
		`"wouldRemove":[` +
		`{"name":"remote_orphan_a","proto":"BGP","table":"---","state":"up","since":"2026-11-12","info":"Established","up":true},` +
		`{"name":"remote_orphan_b","proto":"BGP","table":"---","state":"idle","since":"2026-11-12","info":"Idle","up":false}],` +
		`"peerCount":1,"setCount":2,"policyCount":3,` +
		`"candidateHash":"` + remoteCandidateHash + `","runningHash":"` + remoteRunningHash + `"}`
}

type remoteSelectionEnv struct {
	env      *testEnv
	instance int64
}

func newRemoteSelectionEnv(t *testing.T, target *httptest.Server, opts ...func(*Config)) *remoteSelectionEnv {
	t.Helper()
	env := newTestEnv(t, false, opts...)
	instance, err := env.store.CreateInstance("Remote edge", target.URL, remoteTargetToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.InsertEvent(store.EventSessionUp, localOnlyPeer, localOnlyEvent); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreatePolicy(store.Policy{
		Name: localOnlyPolicy, Direction: store.DirImport, DefaultRoute: store.DefaultReject,
		BogonASNs: store.BogonASNsAll, ROV: store.ROVOff,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreatePrefixSet(store.PrefixSet{
		Name: localOnlyPrefixSet, Family: store.FamilyV4,
		Entries: []store.PrefixEntry{{Prefix: "10.0.0.0/8"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateASSet(store.ASSet{
		Name: localOnlyASSet, Entries: []store.ASNRange{{Low: 64500, High: 64500}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateCommunityDef(store.CommunityDef{
		Name: localOnlyCommunity, A: 65535, B: 666,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateStaticRoute(store.StaticRoute{
		Prefix: localOnlyRoute, Action: store.StaticVia, NextHop: "198.19.0.1", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreatePeerTemplate(store.PeerTemplate{
		Name: localOnlyTemplate, Role: store.RoleIXPeer, ImportLimit: 5000,
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	env.fc.routes["protocol:remote_v4"] = []birdc.RouteTable{
		{Name: "master4", Routes: []birdc.RouteEntry{{Network: localOnlyLGRoute, Protocol: localOnlyPeer}}},
	}
	return &remoteSelectionEnv{env: env, instance: instance}
}

func (e *remoteSelectionEnv) do(t *testing.T, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	return e.send(t, method, path, e.instance)
}

// Each call mints its own session: POST /logout ends the session it arrives with, so a shared one would tie the cases to their order.
func (e *remoteSelectionEnv) send(t *testing.T, method, path string, instance int64) *httptest.ResponseRecorder {
	t.Helper()
	token, err := newSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.env.store.CreateSession(token, 1, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	if instance != 0 {
		r.AddCookie(&http.Cookie{Name: instanceCookieName, Value: strconv.FormatInt(instance, 10)})
	}
	w := httptest.NewRecorder()
	e.env.srv.ServeHTTP(w, r)
	return w
}

// Spelled out instead of derived from remotePages, so a gate that silently stops working fails here.
var localOnlyMarkers = []string{
	localOnlyEvent, localOnlyPeer, localOnlyLGRoute,
	localOnlyPolicy, localOnlyPrefixSet, localOnlyASSet, localOnlyCommunity, localOnlyRoute, localOnlyTemplate,
	`href="/lg?tab=diag"`,
	`href="/settings"`, `href="/instances"`, `href="/updates"`,
	`href="/rpki/new"`, `href="/bmp/new"`, `href="/profile"`,
	`href="/peers/new"`, `href="/peers/seed"`,
}

var lookingGlassAbsentMarkers = slices.DeleteFunc(slices.Clone(localOnlyMarkers), func(marker string) bool {
	return marker == localOnlyPeer
})

func TestRemoteSelectionServesTablePages(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	type pageCase struct {
		path     string
		status   int
		contains []string
		location string
		absent   []string
		menu     bool
	}
	cases := map[string]pageCase{
		"GET /{$}":  {path: "/", status: http.StatusOK, contains: []string{"remote_v4"}, menu: true},
		"GET /lg":   {path: "/lg?type=protocol&target=remote_v4&all=1", status: http.StatusOK, contains: []string{"203.0.113.0/24", "2001:db8::/32", "BLACKHOLE", "remote_v4"}, absent: lookingGlassAbsentMarkers, menu: true},
		"GET /rpki": {path: "/rpki", status: http.StatusOK, contains: []string{"remote_rtr_on", "remote_rtr_off", "795,569", "237,784", "RTR v2", "REMOTE_IMPORT", "log only", "203.0.113.0/24", "2 would be dropped"}, menu: true},
		"GET /bmp":  {path: "/bmp", status: http.StatusOK, contains: []string{"remote_bmp_on", "remote_bmp_off", "192.0.2.61", "pre-policy", "post-policy", "Established"}, menu: true},
		"GET /changes": {path: "/changes", status: http.StatusOK, contains: []string{
			"remote_orphan_a", "remote_orphan_b", "remote danger finding", "remote_v4",
			`data-secs="47"`, "regressed since you applied", "diverges",
			remoteCandidateHash[:12], remoteRunningHash[:12], "1 peers, 2 prefix sets, 3 policies",
		}, menu: true},
		"GET /changes/history": {path: "/changes/history", status: http.StatusOK, contains: []string{
			"remote apply one", "remote apply two", "confirmed", "reverted", remoteRunningHash[:12],
		}, menu: true},
		"GET /timeline":                 {path: "/timeline", status: http.StatusOK, contains: []string{"remote event"}, menu: true},
		"GET /peers":                    {path: "/peers", status: http.StatusOK, contains: []string{"remote_v4", "<td>&mdash;</td><td>&mdash;</td>", "<td>0</td><td>0</td>"}, menu: true},
		"GET /peers/{name}":             {path: "/peers/remote_v4", status: http.StatusOK, contains: []string{"remote_v4", "Established"}, menu: true},
		"GET /peer/{name}":              {path: "/peer/remote_v4", status: http.StatusOK, contains: []string{"remote_v4", "Established"}, menu: true},
		"GET /sessions/{name}":          {path: "/sessions/remote_v4", status: http.StatusMovedPermanently, location: "/peers/remote_v4"},
		"GET /api/dashboard":            {path: "/api/dashboard", status: http.StatusOK, contains: []string{`"remote_v4"`}},
		"GET /api/events":               {path: "/api/events", status: http.StatusOK, contains: []string{"remote event"}},
		"GET /api/peers/{name}":         {path: "/api/peers/remote_v4", status: http.StatusOK, contains: []string{`"BGPState":"Established"`}},
		"GET /api/peers/{name}/routes":  {path: "/api/peers/remote_v4/routes", status: http.StatusOK, contains: []string{`"192.0.2.0/24"`}},
		"GET /api/rpki":                 {path: "/api/rpki", status: http.StatusOK, contains: []string{`"remote_rtr_on"`, `"invalidsHasMore":false`, `"invalidTotal":2`}},
		"GET /api/bmp":                  {path: "/api/bmp", status: http.StatusOK, contains: []string{`"remote_bmp_on"`, `"stations"`}},
		"GET /api/changes":              {path: "/api/changes", status: http.StatusOK, contains: []string{`"remote_orphan_a"`, `"candidateHash":"` + remoteCandidateHash + `"`, `"regressed":["remote_v4"]`}},
		"POST /changes/remote/apply":    {path: "/changes/remote/apply", status: http.StatusSeeOther, location: "/changes"},
		"POST /changes/remote/confirm":  {path: "/changes/remote/confirm", status: http.StatusSeeOther, location: "/changes"},
		"POST /changes/remote/rollback": {path: "/changes/remote/rollback", status: http.StatusSeeOther, location: "/changes"},
		"GET /api/changes/history":      {path: "/api/changes/history", status: http.StatusOK, contains: []string{`"remote apply one"`, `"total":2`}},
		"GET /policies":                 {path: "/policies", status: http.StatusOK, contains: []string{"remote_in", "remote_out", "only REMOTE_POLICY_SET"}, menu: true},
		"GET /library/prefix-sets":      {path: "/library/prefix-sets", status: http.StatusOK, contains: []string{"REMOTE_PREFIXES", "2 policies"}, menu: true},
		"GET /library/as-sets":          {path: "/library/as-sets", status: http.StatusOK, contains: []string{"AS_REMOTE", "AS-REMOTE"}, menu: true},
		"GET /library/communities":      {path: "/library/communities", status: http.StatusOK, contains: []string{"remote_community", "(65535, 666)"}, menu: true},
		"GET /library/static-routes":    {path: "/library/static-routes", status: http.StatusOK, contains: []string{"203.0.113.0/24", "192.0.2.1"}, menu: true},
		"GET /peers/templates":          {path: "/peers/templates", status: http.StatusOK, contains: []string{"remote_template", "IX peer", "1 peer"}, menu: true},
		"GET /api/model/policies":       {path: "/api/model/policies", status: http.StatusOK, contains: []string{`"remote_in"`, `"inUse":{"11":1}`}},
		"GET /api/model/prefix-sets":    {path: "/api/model/prefix-sets", status: http.StatusOK, contains: []string{`"REMOTE_PREFIXES"`, `"100.64.0.0/10"`}},
		"GET /api/model/as-sets":        {path: "/api/model/as-sets", status: http.StatusOK, contains: []string{`"AS_REMOTE"`, `"bgpq4":true`}},
		"GET /api/model/communities":    {path: "/api/model/communities", status: http.StatusOK, contains: []string{`"remote_community"`}},
		"GET /api/model/static-routes":  {path: "/api/model/static-routes", status: http.StatusOK, contains: []string{`"203.0.113.0/24"`}},
		"GET /api/model/peer-templates": {path: "/api/model/peer-templates", status: http.StatusOK, contains: []string{`"remote_template"`, `"usage":{"61":1}`}},
		"GET /export/sessions":          {path: "/export/sessions", status: http.StatusOK, contains: []string{"remote_v4"}},
		"GET /export/events":            {path: "/export/events", status: http.StatusOK, contains: []string{"remote event"}},
		"GET /api/instances":            {path: "/api/instances", status: http.StatusOK, contains: []string{"Remote edge"}},
		"GET /instances/select":         {path: "/instances/select?id=0", status: http.StatusSeeOther, location: "/"},
		"GET /api/me":                   {path: "/api/me", status: http.StatusOK, contains: []string{`"username":"admin"`}},
		"POST /logout":                  {path: "/logout", status: http.StatusSeeOther, location: "/login"},
	}

	tried := make(map[string]bool, len(cases))
	for _, pattern := range remotePages {
		c, ok := cases[pattern]
		if !ok {
			t.Errorf("remotePages row %q has no case here: name the request it serves and the target data it shows", pattern)
			continue
		}
		tried[pattern] = true
		t.Run(pattern, func(t *testing.T) {
			method, _, _ := strings.Cut(pattern, " ")
			w := env.do(t, method, c.path)
			if w.Code != c.status {
				t.Fatalf("%s %s => %d, want %d", method, c.path, w.Code, c.status)
			}
			if c.location != "" && w.Header().Get("Location") != c.location {
				t.Errorf("%s %s redirects to %q, want %q", method, c.path, w.Header().Get("Location"), c.location)
			}
			body := w.Body.String()
			for _, want := range c.contains {
				if !strings.Contains(body, want) {
					t.Errorf("%s %s does not show %q from the target", method, c.path, want)
				}
			}
			absent := c.absent
			if absent == nil {
				absent = localOnlyMarkers
			}
			for _, marker := range absent {
				if strings.Contains(body, marker) {
					t.Errorf("%s %s carries %q, which only this instance can serve", method, c.path, marker)
				}
			}
			if c.menu {
				assertRemoteNavOffered(t, body)
			}
		})
	}
	for pattern := range cases {
		if !tried[pattern] {
			t.Errorf("case %q is stale: no remotePages row serves that page", pattern)
		}
	}
}

func assertRemoteNavOffered(t *testing.T, body string) {
	t.Helper()
	for _, section := range remoteNavSections() {
		nav := navSection(t, body, section.open)
		for _, href := range section.hrefs {
			if got := strings.Count(nav, `href="`+href+`"`); got != 1 {
				t.Errorf("the %s links to %s %d times, want exactly 1", section.name, href, got)
			}
		}
	}
}

func navSection(t *testing.T, body, open string) string {
	t.Helper()
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatalf("the page has no %s section", open)
	}
	end := strings.Index(body[start:], "</nav>")
	if end < 0 {
		t.Fatalf("%s is never closed", open)
	}
	return body[start : start+end]
}

type muxRoute struct {
	pattern     string
	line        int
	behindLogin bool
}

// Public by design: the login form, a liveness probe, embedded assets, and the
// metrics scrape when it is enabled.
var publicRoutes = []string{
	"GET /login",
	"POST /login",
	"GET /healthz",
	"GET /static/",
	"GET /metrics",
}

func TestRemoteSelectionRefusesUnlistedRoutes(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t), func(c *Config) {
		c.PeeringDB = true
		c.Bgpq4Bin = "bgpq4-not-installed"
	})

	routes := registeredMuxRoutes(t)
	for _, want := range []string{"GET /login", "GET /settings", "GET /api/peers/{name}/routes", "POST /apply", "GET /api/peeringdb/{asn}"} {
		if !slices.ContainsFunc(routes, func(r muxRoute) bool { return r.pattern == want }) {
			t.Fatalf("the route scan missed %s; it collected %d routes", want, len(routes))
		}
	}
	rows := make(map[string]bool, len(remotePages))
	for _, pattern := range remotePages {
		rows[pattern] = true
	}
	for _, route := range routes {
		if !route.behindLogin {
			continue
		}
		if rows[route.pattern] {
			continue
		}
		method, path := requestForPattern(t, route.pattern)
		w := env.do(t, method, path)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), remoteUnavailable) {
			t.Errorf("%s (server.go:%d) is no remotePages row, yet it answered %d instead of 403 %q", route.pattern, route.line, w.Code, remoteUnavailable)
		}
	}
}

func registeredMuxRoutes(t *testing.T) []muxRoute {
	t.Helper()
	const source = "server.go"
	src, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read %s: %v", source, err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, source, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", source, err)
	}
	var routes []muxRoute
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		register, ok := muxRegistration(call)
		if !ok {
			return true
		}
		where := fset.Position(call.Pos())
		if len(call.Args) != 2 {
			t.Fatalf("%s: s.mux.%s takes %d arguments, want a pattern and a handler", where, register, len(call.Args))
		}
		literal, ok := call.Args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			t.Fatalf("%s: s.mux.%s pattern is not a string literal, so the route inventory cannot read it", where, register)
		}
		pattern, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatalf("%s: unquote mux pattern %s: %v", where, literal.Value, err)
		}
		behindLogin := authWrapped(call.Args[1])
		if !behindLogin && !slices.Contains(publicRoutes, pattern) {
			t.Fatalf("%s: s.mux.%s %s is neither wrapped in s.requireAuth/s.requireDashboardAuth nor listed in publicRoutes", where, register, pattern)
		}
		routes = append(routes, muxRoute{pattern: pattern, line: where.Line, behindLogin: behindLogin})
		return true
	})
	if len(routes) == 0 {
		t.Fatalf("the scan found no s.mux registrations in %s", source)
	}
	return routes
}

func muxRegistration(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
		return "", false
	}
	recv, ok := sel.X.(*ast.SelectorExpr)
	if !ok || recv.Sel.Name != "mux" {
		return "", false
	}
	base, ok := recv.X.(*ast.Ident)
	if !ok || base.Name != "s" {
		return "", false
	}
	return sel.Sel.Name, true
}

func authWrapped(handler ast.Expr) bool {
	call, ok := handler.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "requireAuth" && sel.Sel.Name != "requireDashboardAuth") {
		return false
	}
	recv, ok := sel.X.(*ast.Ident)
	return ok && recv.Name == "s"
}

func requestForPattern(t *testing.T, pattern string) (method, path string) {
	t.Helper()
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || method == "" || !strings.HasPrefix(path, "/") {
		t.Fatalf("unexpected ServeMux pattern %q", pattern)
	}
	path = strings.ReplaceAll(path, "{$}", "")
	for {
		start := strings.Index(path, "{")
		if start < 0 {
			break
		}
		end := strings.Index(path[start:], "}")
		if end < 0 {
			t.Fatalf("unclosed wildcard in ServeMux pattern %q", pattern)
		}
		path = path[:start] + "x" + path[start+end+1:]
	}
	if path == "" {
		path = "/"
	}
	return method, path
}

var anchorHref = regexp.MustCompile(`<a\s[^>]*href="([^"]+)"`)

func anchorLinks(body string) []string {
	var links []string
	for _, m := range anchorHref.FindAllStringSubmatch(body, -1) {
		if strings.HasPrefix(m[1], "/") {
			links = append(links, m[1])
		}
	}
	return links
}

// An unmanaged session may be called "new", "seed" or "templates"; those literal
// /peers routes outrank the wildcard, so a remote dashboard has to link /peer/.
func TestRemoteDashboardLinksSessionNamesToPeerDetail(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	body := env.do(t, http.MethodGet, "/").Body.String()

	if !strings.Contains(body, `href="/peer/remote_v4"`) {
		t.Error("the remote dashboard does not link the session name to /peer/remote_v4")
	}
	if strings.Contains(body, `href="/peers/remote_v4"`) {
		t.Error("the remote dashboard links /peers/remote_v4, a path a session named \"new\" or \"seed\" would shadow with a literal route")
	}
}

func TestLocalDashboardLinksSessionNamesToPeersDetail(t *testing.T) {
	env := newTestEnv(t, false)

	body := env.do(t, http.MethodGet, "/", nil).Body.String()

	if !strings.Contains(body, `href="/peers/edge_v4"`) {
		t.Error("the local dashboard does not link the session name to /peers/edge_v4")
	}
}

func TestRemoteSelectionLinksOnlyServedPages(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	mux := http.NewServeMux()
	for _, route := range registeredMuxRoutes(t) {
		mux.Handle(route.pattern, http.NotFoundHandler())
	}
	served := make(map[string]bool, len(remotePages))
	for _, pattern := range remotePages {
		served[pattern] = true
	}
	for _, path := range []string{"/", "/lg?type=protocol&target=remote_v4", "/timeline", "/peers", "/peers/remote_v4",
		"/policies", "/library/prefix-sets", "/library/as-sets", "/library/communities", "/library/static-routes",
		"/peers/templates", "/rpki", "/bmp", "/changes", "/changes/history"} {
		body := env.do(t, http.MethodGet, path).Body.String()
		links := anchorLinks(body)
		if len(links) == 0 {
			t.Fatalf("%s yielded no links at all", path)
		}
		for _, link := range links {
			u, err := url.Parse(link)
			if err != nil {
				t.Errorf("%s has an unparsable link %q: %v", path, link, err)
				continue
			}
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodGet, u.Path, nil))
			if pattern == "" {
				t.Errorf("%s links to %s, which no route in server.go answers", path, link)
				continue
			}
			if !served[pattern] {
				t.Errorf("%s links to %s, which the mux ranks as %q; no remotePages row serves that", path, link, pattern)
			}
		}
	}
}

// Spelled out by hand: deriving these from remotePages would let a row that loses its nav key shrink the expectation and the menu together.
var (
	remoteSidebarHrefs = []string{"/", "/bmp", "/changes", "/lg", "/library/prefix-sets", "/peers", "/policies", "/rpki", "/timeline"}
	remotePaletteHrefs = []string{"/", "/changes", "/lg", "/library/prefix-sets", "/peers", "/peers/templates", "/policies", "/timeline"}
)

type navSectionUnderTest struct {
	name  string
	open  string
	hrefs []string
}

func remoteNavSections() []navSectionUnderTest {
	return []navSectionUnderTest{
		{name: "sidebar", open: `<nav class="sidebar-nav">`, hrefs: remoteSidebarHrefs},
		{name: "command palette", open: `<nav class="command-list">`, hrefs: remotePaletteHrefs},
	}
}

func TestRemoteSelectionPinsRemoteNavigation(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, page := range []struct{ name, path string }{
		{"dashboard", "/"},
		{"looking glass", "/lg?type=protocol&target=remote_v4"},
		{"timeline", "/timeline"},
		{"peers list", "/peers"},
		{"peer detail", "/peers/remote_v4"},
		{"peer templates", "/peers/templates"},
		{"rpki", "/rpki"},
		{"bmp", "/bmp"},
		{"changes", "/changes"},
		{"apply history", "/changes/history"},
	} {
		t.Run(page.name, func(t *testing.T) {
			body := env.do(t, http.MethodGet, page.path).Body.String()
			for _, section := range remoteNavSections() {
				got := anchorLinks(navSection(t, body, section.open))
				slices.Sort(got)
				if !slices.Equal(got, section.hrefs) {
					t.Errorf("the %s offers %v, want exactly %v", section.name, got, section.hrefs)
				}
			}
			if got := strings.Count(body, `href="/instances/select?id=0"`); got != 1 {
				t.Errorf("%s has %d ways back to the local instance, want exactly 1", page.path, got)
			}
		})
	}
}

func TestRemoteSidebarFollowsTableRows(t *testing.T) {
	original := remotePages
	t.Cleanup(func() { remotePages = original })
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	pages := []struct{ name, path string }{
		{"dashboard", "/"},
		{"timeline", "/timeline"},
		{"peers list", "/peers"},
		{"peer detail", "/peers/remote_v4"},
	}
	check := func(t *testing.T, want bool) {
		t.Helper()
		for _, page := range pages {
			body := env.do(t, http.MethodGet, page.path).Body.String()
			sidebar := navSection(t, body, `<nav class="sidebar-nav">`)
			for _, href := range []string{`href="/rpki"`, `href="/bmp"`} {
				if got := strings.Contains(sidebar, href); got != want {
					t.Errorf("the sidebar on %s offers %s: %v, want %v", page.path, href, got, want)
				}
			}
			if !strings.Contains(sidebar, `href="/lg"`) {
				t.Errorf("the sidebar on %s does not offer the looking glass", page.path)
			}
			if got := strings.Contains(body, ">Protect</div>"); got != want {
				t.Errorf("the sidebar on %s shows the Protect label: %v, want %v", page.path, got, want)
			}
			palette := navSection(t, body, `<nav class="command-list">`)
			if !strings.Contains(palette, `href="/lg"`) {
				t.Errorf("the command palette on %s does not offer the looking glass", page.path)
			}
		}
	}

	check(t, true)

	remotePages = slices.DeleteFunc(slices.Clone(original), func(pattern string) bool {
		return pattern == "GET /rpki" || pattern == "GET /bmp"
	})
	check(t, false)
	remotePages = slices.Clone(original)
	check(t, true)

	for _, page := range []struct{ active, parent, child string }{
		{"policies", `href="/policies"`, `href="/policies/new"`},
		{"library", `href="/library/prefix-sets"`, `href="/library/as-sets"`},
	} {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "sidebar", DashboardView{Active: page.active, InstanceRemote: true}); err != nil {
			t.Fatalf("render the %s sidebar: %v", page.active, err)
		}
		html := buf.String()
		if !strings.Contains(html, page.parent) {
			t.Errorf("the %s sidebar does not offer %s although remotePages has a row for it", page.active, page.parent)
		}
		if strings.Contains(html, page.child) {
			t.Errorf("the %s sidebar offers %s, a local-only write behind a shared parent", page.active, page.child)
		}
	}

	remotePages = slices.Clone(original)
	check(t, true)
}

func TestRemoteLinkGateFollowsOneDestination(t *testing.T) {
	original := remotePages
	t.Cleanup(func() { remotePages = original })
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, tc := range []struct{ name, dropped, hidden, kept string }{
		{name: "peers row removed", dropped: "GET /peers", hidden: `href="/peers"`, kept: `href="/policies"`},
		{name: "policies row removed", dropped: "GET /policies", hidden: `href="/policies"`, kept: `href="/peers"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remotePages = slices.DeleteFunc(slices.Clone(original), func(pattern string) bool { return pattern == tc.dropped })
			body := env.do(t, http.MethodGet, "/timeline").Body.String()
			for _, section := range []struct{ name, open string }{
				{"sidebar", `<nav class="sidebar-nav">`},
				{"command palette", `<nav class="command-list">`},
			} {
				nav := navSection(t, body, section.open)
				if strings.Contains(nav, tc.hidden) {
					t.Errorf("the %s on a remote page still offers %s after its row was removed", section.name, tc.hidden)
				}
				if got := strings.Count(nav, tc.kept); got != 1 {
					t.Errorf("the %s links to %s %d times, want exactly 1", section.name, tc.kept, got)
				}
			}
		})
	}
}

func TestRemoteSelectionKeepsLocalNavigation(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	body := env.send(t, http.MethodGet, "/", 0).Body.String()
	for _, want := range []string{`href="/settings"`, `href="/lg"`, `href="/policies"`, `href="/changes"`, `href="/library/prefix-sets"`, `href="/rpki"`, `href="/bmp"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the local view lost %s", want)
		}
	}
}

var libraryTabs = []string{"/library/prefix-sets", "/library/as-sets", "/library/communities", "/library/static-routes"}

func subnavSection(t *testing.T, body string) string {
	t.Helper()
	const open = `<div class="subnav">`
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatalf("the page has no %s strip", open)
	}
	end := strings.Index(body[start:], "</div>")
	if end < 0 {
		t.Fatalf("%s is never closed", open)
	}
	return body[start : start+end]
}

func TestRemoteLibraryPagesPinTheLibraryTabs(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, page := range libraryTabs {
		t.Run(page, func(t *testing.T) {
			nav := subnavSection(t, env.do(t, http.MethodGet, page).Body.String())
			for _, tab := range libraryTabs {
				if got := strings.Count(nav, `href="`+tab+`"`); got != 1 {
					t.Errorf("the tab strip links to %s %d times, want exactly 1", tab, got)
				}
			}
			if got := strings.Count(nav, `class="active"`); got != 1 {
				t.Errorf("the tab strip marks %d tabs open, want exactly 1", got)
			}
			if want := `href="` + page + `" class="active"`; !strings.Contains(nav, want) {
				t.Errorf("the tab strip does not mark %s open: %s", page, nav)
			}
		})
	}
}

var templateGate = regexp.MustCompile(`remoteLink [^"{}]*"([^"]*)"`)

func TestRemoteLinkGatesMatchTheirAnchor(t *testing.T) {
	templates, err := filepath.Glob("templates/*.html")
	if err != nil || len(templates) == 0 {
		t.Fatalf("no templates found: %v", err)
	}
	linked := map[string]bool{}
	contents := make(map[string]string, len(templates))
	for _, file := range templates {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		contents[file] = string(src)
		for _, m := range anchorHref.FindAllStringSubmatch(contents[file], -1) {
			linked[m[1]] = true
		}
	}

	gates := 0
	for _, file := range templates {
		for i, line := range strings.Split(contents[file], "\n") {
			for _, m := range templateGate.FindAllStringSubmatch(line, -1) {
				gates++
				path := m[1]
				// The gate names the mux path while an anchor may carry a query, so compare the parsed path.
				if strings.Contains(line, "<a ") && !lineAnchorsPath(t, line, path) {
					t.Errorf("%s:%d gates %q, but no anchor on that line links there", file, i+1, path)
				}
				if !linked[path] {
					t.Errorf("%s:%d gates %q, which no template links to", file, i+1, path)
				}
			}
		}
	}
	if gates == 0 {
		t.Fatal("no remoteLink gate was found: the check proved nothing")
	}
}

func lineAnchorsPath(t *testing.T, line, want string) bool {
	t.Helper()
	for _, m := range anchorHref.FindAllStringSubmatch(line, -1) {
		u, err := url.Parse(m[1])
		if err != nil {
			t.Errorf("unparsable anchor target %q: %v", m[1], err)
			continue
		}
		if u.Path == want {
			return true
		}
	}
	return false
}

func TestRemoteSelectionReportsUnreachableTarget(t *testing.T) {
	target := newRemoteFederationTarget(t)
	env := newRemoteSelectionEnv(t, target)
	target.Close()

	for _, path := range []string{"/peers", "/timeline"} {
		body := env.do(t, http.MethodGet, path).Body.String()
		if !strings.Contains(body, "Could not read the remote") {
			t.Errorf("%s does not say that the remote read failed", path)
		}
		for _, marker := range []string{localOnlyEvent, localOnlyPeer} {
			if strings.Contains(body, marker) {
				t.Errorf("%s fell back to this instance: it shows %q", path, marker)
			}
		}
	}
}
