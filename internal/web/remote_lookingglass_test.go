package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

// The channel gives the test a happens-before edge to the handler goroutine, so the race detector stays quiet.
func newRecordingLookingGlassTarget(t *testing.T) (*httptest.Server, chan url.Values) {
	t.Helper()
	queries := make(chan url.Values, 4)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/lg" {
			t.Errorf("the remote read asked for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
			t.Errorf("the looking-glass read carried %q", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		queries <- q
		offset, _ := strconv.Atoi(q.Get("offset"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"type":%q,"target":%q,"all":%t,"ran":true,"offset":%d,"limit":%d,"hasMore":false,`+
			`"tables":[{"Name":"master4","Routes":[{"Network":"203.0.113.0/24","Protocol":"remote_v4"}]}]}`,
			q.Get("type"), q.Get("target"), q.Get("all") == "1", offset, limit)
	}))
	t.Cleanup(target.Close)
	return target, queries
}

func newAnsweringLookingGlassTarget(t *testing.T, body string) *httptest.Server {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/lg" {
			t.Errorf("the remote read asked for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
			t.Errorf("the looking-glass read carried %q", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(target.Close)
	return target
}

func TestRemoteLookingGlassForwardsTheQueryAndNothingElse(t *testing.T) {
	target, queries := newRecordingLookingGlassTarget(t)
	env := newRemoteSelectionEnv(t, target)

	w := env.do(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&all=1&offset=50&limit=10&tab=diag&junk=1")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /lg: %d", w.Code)
	}
	var got url.Values
	select {
	case got = <-queries:
	default:
		t.Fatal("the remote page never asked the target")
	}
	select {
	case extra := <-queries:
		t.Errorf("the page asked the target a second time: %q", extra.Encode())
	default:
	}
	want := url.Values{
		"type": {"protocol"}, "target": {"remote_v4"}, "all": {"1"}, "offset": {"50"}, "limit": {"10"},
	}
	if encoded := got.Encode(); encoded != want.Encode() {
		t.Errorf("the target was asked %q, want %q", encoded, want.Encode())
	}

	body := w.Body.String()
	if !strings.Contains(body, "203.0.113.0/24") {
		t.Error("the page does not show the target's route")
	}
	for _, absent := range []string{"Diagnostics", `data-tab-panel="diag"`} {
		if strings.Contains(body, absent) {
			t.Errorf("the remote page offers the diagnostics tool (%q)", absent)
		}
	}
}

func TestRemoteLookingGlassFormChecksComeFirst(t *testing.T) {
	target, queries := newRecordingLookingGlassTarget(t)
	env := newRemoteSelectionEnv(t, target)

	for _, tc := range []struct {
		name    string
		path    string
		value   string
		wantErr string
	}{
		{name: "no target", path: "/lg?type=protocol&offset=50&limit=10", value: ""},
		{name: "unknown type", path: "/lg?type=bogus&target=remote_v4", value: "remote_v4", wantErr: "unknown query type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(env.env.fc.routeCalls)
			w := env.do(t, http.MethodGet, tc.path)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: %d", tc.path, w.Code)
			}
			select {
			case q := <-queries:
				t.Errorf("the page asked the target without a query to run: %q", q.Encode())
			default:
			}
			if len(env.env.fc.routeCalls) != before {
				t.Errorf("the page asked this router's BIRD: %v", env.env.fc.routeCalls[before:])
			}
			page := w.Body.String()
			if !strings.Contains(page, `data-tab-panel="trace" hidden data-tab-load`) {
				t.Error("the trace panel, rendered without the target's tables, is not loaded from the server")
			}
			if !strings.Contains(page, `id="target"`) || !strings.Contains(page, `name="target" value="`+tc.value+`"`) {
				t.Errorf("the page does not render the form with target %q", tc.value)
			}
			if strings.Contains(page, "203.0.113.0/24") || strings.Contains(page, "No matching routes") {
				t.Error("the page drew a result although no query ran")
			}
			if tc.wantErr == "" && strings.Contains(page, "card-danger") {
				t.Error("the blank form carries an error card")
			}
			if tc.wantErr != "" && !strings.Contains(page, tc.wantErr) {
				t.Errorf("the page does not reject the query with %q", tc.wantErr)
			}
			if strings.Contains(page, `href="/lg?tab=diag"`) {
				t.Error("the remote page offers the diagnostics tab")
			}
		})
	}
}

func TestRemoteLookingGlassRejectsAnAnswerThatIsNotTheQuery(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{name: "another target", body: `{"type":"protocol","target":"other_v4","all":false,"offset":50,"limit":10,"ran":true,"hasMore":false,"tables":[]}`},
		{name: "another offset", body: `{"type":"protocol","target":"remote_v4","all":false,"offset":0,"limit":10,"ran":true,"hasMore":false,"tables":[]}`},
		{name: "missing paging fields", body: `{"type":"protocol","target":"remote_v4","all":false,"ran":true,"hasMore":false,"tables":[]}`},
		{name: "ran false", body: `{"type":"protocol","target":"remote_v4","all":false,"offset":50,"limit":10,"ran":false,"hasMore":false,"tables":[]}`},
		{name: "null table", body: `{"type":"protocol","target":"remote_v4","all":false,"offset":50,"limit":10,"ran":true,"hasMore":false,"tables":[null]}`},
		{name: "null route", body: `{"type":"protocol","target":"remote_v4","all":false,"offset":50,"limit":10,"ran":true,"hasMore":false,"tables":[{"Name":"master4","Routes":[null]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newRemoteSelectionEnv(t, newAnsweringLookingGlassTarget(t, tc.body))
			before := len(env.env.fc.routeCalls)
			page := env.do(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&offset=50&limit=10").Body.String()
			if !strings.Contains(page, remoteLGFailure) || !strings.Contains(page, errRemoteLGView.Error()) {
				t.Error("the page does not report the invalid answer")
			}
			if strings.Contains(page, "No matching routes") {
				t.Error("the rejected answer is drawn as an empty result")
			}
			if !strings.Contains(page, `name="target" value="remote_v4"`) {
				t.Error("the page lost the query the operator typed")
			}
			if strings.Contains(page, localOnlyLGRoute) {
				t.Errorf("the page fell back to this instance: it shows %q", localOnlyLGRoute)
			}
			if len(env.env.fc.routeCalls) != before {
				t.Errorf("the page asked this router's BIRD: %v", env.env.fc.routeCalls[before:])
			}
		})
	}
}

func TestRemoteLookingGlassEmptyQueryIsAResult(t *testing.T) {
	const answer = `{"type":"protocol","target":"remote_v4","all":false,"offset":50,"limit":10,"ran":true,"hasMore":false}`
	env := newRemoteSelectionEnv(t, newAnsweringLookingGlassTarget(t, answer))

	page := env.do(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&offset=50&limit=10").Body.String()
	if !strings.Contains(page, "No matching routes") {
		t.Error("the completed empty query does not say that nothing matched")
	}
	for _, unwanted := range []string{remoteLGFailure, errRemoteLGView.Error(), localOnlyLGRoute} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the empty result carries %q", unwanted)
		}
	}
	if want := `href="/lg?limit=10&amp;offset=0&amp;target=remote_v4&amp;type=protocol"`; !strings.Contains(page, want) {
		t.Errorf("the pager does not carry the query: it lacks %q", want)
	}
}

func TestRemoteLookingGlassPagesTheTargetsRoutes(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	body := env.do(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&offset=50&limit=50").Body.String()
	for _, want := range []string{
		`href="/lg?limit=50&amp;offset=0&amp;target=remote_v4&amp;type=protocol"`,
		`href="/lg?limit=50&amp;offset=100&amp;target=remote_v4&amp;type=protocol"`,
		`<span class="pager-page is-current" aria-current="page">2</span>`,
		"rows 51–52 · more available",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the remote pager does not carry %q", want)
		}
	}
}

func TestRemoteLookingGlassReportsFailuresWithoutFallback(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	offline := httptest.NewServer(http.NotFoundHandler())
	offlineURL := offline.URL
	offline.Close()

	for _, tc := range []struct {
		name    string
		url     string
		handler http.HandlerFunc
		want    string
	}{
		{name: "target offline", url: offlineURL, want: "the target refused the connection"},
		{name: "older Birdy login redirect", handler: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}, want: "does not offer this read-only view"},
		{name: "unknown path", handler: http.NotFound, want: "does not offer this read-only view"},
		{name: "a login page instead of JSON", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		}, want: "does not offer this read-only view"},
		{name: "JSON that is not the view", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"readOnly":true}`))
		}, want: "returned invalid looking-glass data"},
		{name: "over the size limit", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`"` + strings.Repeat("x", 4<<20) + `"`))
		}, want: "exceeds 4096 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targetURL := tc.url
			if targetURL == "" {
				target := httptest.NewServer(tc.handler)
				defer target.Close()
				targetURL = target.URL
			}
			id, err := env.env.store.CreateInstance(tc.name, targetURL, remoteTargetToken)
			if err != nil {
				t.Fatal(err)
			}
			before := len(env.env.fc.routeCalls)
			body := env.send(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&offset=50&limit=50", id).Body.String()
			if !strings.Contains(body, remoteLGFailure) || !strings.Contains(body, tc.want) {
				t.Errorf("the page does not say %q", tc.want)
			}
			if strings.Contains(body, localOnlyLGRoute) {
				t.Errorf("the page fell back to this instance: it shows %q", localOnlyLGRoute)
			}
			if len(env.env.fc.routeCalls) != before {
				t.Errorf("the remote page asked this router's BIRD: %v", env.env.fc.routeCalls[before:])
			}
			if !strings.Contains(body, `value="remote_v4"`) {
				t.Error("the failure page lost the query the operator typed")
			}
		})
	}
}

func TestRemoteLookingGlassHidesTheTargetsOwnError(t *testing.T) {
	const (
		targetOnlyPath = "/run/bird/target-only.sock"
		sentinelRoute  = "192.0.2.222/32"
	)
	answer := fmt.Sprintf(`{"type":"protocol","target":"remote_v4","all":false,"offset":50,"limit":10,"ran":true,"hasMore":true,`+
		`"err":"connect to %s: no such file or directory",`+
		`"tables":[{"Name":"master4","Routes":[{"Network":%q,"Protocol":"remote_v4"}]}]}`,
		targetOnlyPath, sentinelRoute)
	env := newRemoteSelectionEnv(t, newAnsweringLookingGlassTarget(t, answer))

	before := len(env.env.fc.routeCalls)
	page := env.do(t, http.MethodGet, "/lg?type=protocol&target=remote_v4&offset=50&limit=10").Body.String()
	if !strings.Contains(page, remoteLGQueryFailed) {
		t.Errorf("the page does not report the failed query: it lacks %q", remoteLGQueryFailed)
	}
	for _, unwanted := range []string{targetOnlyPath, sentinelRoute, "No matching routes", `class="pager"`, localOnlyLGRoute} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the failed page carries %q", unwanted)
		}
	}
	if !strings.Contains(page, `name="target" value="remote_v4"`) {
		t.Error("the failed page lost the query the operator typed")
	}
	if len(env.env.fc.routeCalls) != before {
		t.Errorf("the failed page asked this router's BIRD: %v", env.env.fc.routeCalls[before:])
	}
}

func TestLookingGlassCopyFollowsTheMode(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, tc := range []struct {
		name     string
		instance int64
		has      []string
		absent   []string
	}{
		{
			name: "local",
			has: []string{
				"Looking Glass and diagnostics",
				"the control plane (routes) and the data plane (reachability)",
				`href="/lg?tab=diag"`,
			},
		},
		{
			name:     "remote",
			instance: env.instance,
			has:      []string{"Route looking glass", "read-only route queries on the selected router"},
			absent: []string{
				"Looking Glass and diagnostics",
				"data plane (reachability)",
				`href="/lg?tab=diag"`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := env.send(t, http.MethodGet, "/lg?type=protocol&target=remote_v4", tc.instance).Body.String()
			for _, want := range tc.has {
				if !strings.Contains(page, want) {
					t.Errorf("the %s page does not offer %q", tc.name, want)
				}
			}
			for _, unwanted := range tc.absent {
				if strings.Contains(page, unwanted) {
					t.Errorf("the %s page offers %q", tc.name, unwanted)
				}
			}
		})
	}
}

func TestInstanceTokenReadsTheLocalLookingGlass(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("remote-secret")); err != nil {
		t.Fatal(err)
	}
	env.fc.routes["protocol:remote_v4"] = []birdc.RouteTable{
		{Name: "master4", Routes: []birdc.RouteEntry{{Network: localOnlyLGRoute, Protocol: localOnlyPeer}}},
	}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a token read was relayed to %s", r.URL)
	}))
	defer relay.Close()
	id, err := env.store.CreateInstance("Other", relay.URL, strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	selection := &http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(id)}

	rec := tokenGet(t, env, "/api/lg?type=protocol&target=remote_v4", "remote-secret", "", selection)
	if rec.Code != http.StatusOK {
		t.Fatalf("token read of /api/lg: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), localOnlyLGRoute) {
		t.Errorf("the token read did not answer with this router's routes: %s", rec.Body)
	}
}
