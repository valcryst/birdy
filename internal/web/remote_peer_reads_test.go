package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

// tokenGet sends a machine read (no Fetch Metadata) with the given bearer.
func tokenGet(t *testing.T, env *testEnv, path, bearer, host string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if host != "" {
		req.Host = host
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

// The target side: an instance token reads one session's detail and routes,
// and nothing else on the session paths.
func TestInstanceTokenReadsPeerDetailAndRoutesOnly(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("remote-secret")); err != nil {
		t.Fatal(err)
	}
	env.fc.details["edge_v4"] = birdc.ProtocolDetail{BGPState: "Established", RawLines: []string{"local-raw-line"}}
	env.fc.routes["export:edge_v4"] = []birdc.RouteTable{{Name: "master4", Routes: []birdc.RouteEntry{{Network: "192.0.2.0/24"}}}}

	if rec := tokenGet(t, env, "/api/peers/edge_v4", "remote-secret", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "local-raw-line") {
		t.Errorf("token detail read: %d %s", rec.Code, rec.Body)
	}
	if rec := tokenGet(t, env, "/api/peers/edge_v4/routes?dir=export", "remote-secret", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "192.0.2.0/24") {
		t.Errorf("token routes read: %d %s", rec.Code, rec.Body)
	}
	// By the router's name, as a federating Birdy may address it: exempt from
	// the host check like the dashboard; a browser by an unlisted name is not.
	if rec := tokenGet(t, env, "/api/peers/edge_v4/routes", "remote-secret", "router1.example.net:8080"); rec.Code != 200 {
		t.Errorf("machine token read by name: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/peers/edge_v4", nil)
	req.Host = "rebind.attacker.example"
	req.Header.Set("Authorization", "Bearer remote-secret")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("browser token read by an unlisted name: %d, want 403", rec.Code)
	}

	for _, bad := range []string{"wrong", ""} {
		if rec := tokenGet(t, env, "/api/peers/edge_v4", bad, ""); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusSeeOther {
			t.Errorf("token %q: %d, want refused", bad, rec.Code)
		}
	}

	// The token reaches neither the session pages nor any write.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/peers/edge_v4"}, {"GET", "/peer/edge_v4"}, {"GET", "/peers/edge_v4/edit"}, {"POST", "/peers/edge_v4/toggle"},
		{"POST", "/peers/edge_v4/delete"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer remote-secret")
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("token %s %s: %d %q, want redirect to /login", tc.method, tc.path, rec.Code, rec.Header().Get("Location"))
		}
	}

	// A token holder cannot make this instance relay another one: the
	// selection cookie is dropped, the answer is this instance's own session.
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("token read was relayed to %s", r.URL)
	}))
	defer relay.Close()
	id, err := env.store.CreateInstance("Other", relay.URL, strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	sel := &http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(id)}
	for _, path := range []string{"/api/peers/edge_v4", "/api/peers/edge_v4/routes?dir=export"} {
		if rec := tokenGet(t, env, path, "remote-secret", "", sel); rec.Code != 200 || strings.Contains(rec.Body.String(), "remote") {
			t.Errorf("token %s with selection cookie: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestTokenPeerReadPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/peers/edge_v4": true, "/api/peers/edge_v4/routes": true,
		"/api/peers/": false, "/api/peers": false, "/api/peers/edge_v4/": false,
		"/api/peers/edge_v4/routes/x": false, "/api/peers/edge_v4/edit": false, "/api/peers//routes": false,
	} {
		if got := tokenPeerRead(path); got != want {
			t.Errorf("tokenPeerRead(%q) = %v, want %v", path, got, want)
		}
	}
}

// The central side, end to end against a real target Birdy behind httptest:
// details and routes follow the router selection, keep the target's data, and
// never fall back to this instance's own sessions.
func TestRemotePeerDetailAndRoutesFollowTheSelection(t *testing.T) {
	target := newTestEnv(t, true)
	if err := target.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(strings.Repeat("t", 40))); err != nil {
		t.Fatal(err)
	}
	target.fc.protocols = append(target.fc.protocols, birdc.ProtocolSummary{Name: "remote_v4", Proto: "BGP", State: "up", Info: "Established"})
	target.fc.details["remote_v4"] = birdc.ProtocolDetail{
		BGPState: "Established", NeighborAS: "64500", RawLines: []string{"remote-raw-line"},
		Channels: []birdc.ChannelDetail{{AFI: "ipv4", ImportFilter: "remote_in"}},
	}
	target.fc.routes["export:remote_v4"] = []birdc.RouteTable{{Name: "master4", Routes: []birdc.RouteEntry{{Network: "203.0.113.0/24", Protocol: "remote_v4"}}}}
	targetSrv := httptest.NewServer(target.srv)
	defer targetSrv.Close()

	central := newTestEnv(t, false)
	central.fc.details["remote_v4"] = birdc.ProtocolDetail{RawLines: []string{"local-raw-line"}}
	central.fc.routes["export:remote_v4"] = []birdc.RouteTable{{Name: "master4", Routes: []birdc.RouteEntry{{Network: "198.51.100.0/24"}}}}
	if _, err := central.store.CreatePeer(store.Peer{Name: "remote_v4", Role: store.RoleUpstream, NeighborIP: "192.0.2.9", RemoteASN: 64500, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	id, err := central.store.CreateInstance("Edge 7", targetSrv.URL, strings.Repeat("t", 40))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, instance int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(central.cookie)
		req.AddCookie(&http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(instance)})
		rec := httptest.NewRecorder()
		central.srv.ServeHTTP(rec, req)
		return rec
	}

	page := get("/peers/remote_v4?tab=bird", id)
	body := page.Body.String()
	if viaSingular := get("/peer/remote_v4", id); viaSingular.Code != 200 || !strings.Contains(viaSingular.Body.String(), "remote-raw-line") {
		t.Errorf("singular detail path (%d) does not read the remote session", viaSingular.Code)
	}
	// A session named like a literal local route must still reach its detail.
	if shadowed := get("/peer/new", id); shadowed.Code != 200 || !strings.Contains(shadowed.Body.String(), "remote, read-only") {
		t.Errorf("session named like a literal route: %d, want a remote detail page", shadowed.Code)
	}
	for _, want := range []string{"remote-raw-line", "remote_in", "Edge 7", "remote, read-only", `data-remote="true"`} {
		if page.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("remote detail page (%d) misses %q", page.Code, want)
		}
	}
	for _, local := range []string{"local-raw-line", `/peers/remote_v4/edit`, "Edit configuration"} {
		if strings.Contains(body, local) {
			t.Errorf("remote detail page shows local %q", local)
		}
	}
	if peers := get("/peers", id).Body.String(); !strings.Contains(peers, `href="/peer/edge_v4"`) { // the target polled before remote_v4 was added
		t.Error("remote peers list does not link the session detail")
	}

	var routes PeerRoutesView
	rec := get("/api/peers/remote_v4/routes?dir=export&offset=0&limit=25", id)
	if err := json.Unmarshal(rec.Body.Bytes(), &routes); err != nil {
		t.Fatalf("routes JSON: %v %s", err, rec.Body)
	}
	if routes.Err != "" || len(routes.Tables) != 1 || routes.Tables[0].Routes[0].Network != "203.0.113.0/24" || routes.Limit != 25 {
		t.Errorf("remote routes = %+v, want the target's export page", routes)
	}
	if strings.Contains(rec.Body.String(), "198.51.100.0/24") {
		t.Error("remote routes include the local session's routes")
	}
	var detail map[string]any
	if err := json.Unmarshal(get("/api/peers/remote_v4", id).Body.Bytes(), &detail); err != nil || detail["name"] != "remote_v4" {
		t.Errorf("remote detail JSON: %v %v", detail, err)
	}

	// The same session on this Birdy is unchanged.
	if local := get("/peers/remote_v4?tab=bird", 0).Body.String(); !strings.Contains(local, "local-raw-line") || strings.Contains(local, "remote-raw-line") {
		t.Error("local detail page does not show the local session")
	}

	// A token the target no longer accepts is named, not papered over.
	if err := target.store.RevokeInstanceAPIToken(); err != nil {
		t.Fatal(err)
	}
	if body := get("/peers/remote_v4", id).Body.String(); !strings.Contains(body, "rejected the instance token") || strings.Contains(body, "local-raw-line") {
		t.Error("revoked token: page does not name the refusal or shows local data")
	}
}

func TestRemotePeerDetailExplainsAnUnavailableTarget(t *testing.T) {
	// Birdy v0.7.1 keeps /api/peers/* behind its login and redirects a token.
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}))
	defer old.Close()
	offline := httptest.NewServer(http.NotFoundHandler())
	offlineURL := offline.URL
	offline.Close()

	env := newTestEnv(t, false)
	env.fc.details["edge_v4"] = birdc.ProtocolDetail{RawLines: []string{"local-raw-line"}}
	env.fc.routes["protocol:edge_v4"] = []birdc.RouteTable{{Name: "master4", Routes: []birdc.RouteEntry{{Network: "198.51.100.0/24"}}}}
	for _, tc := range []struct{ name, url, want string }{
		{"older Birdy", old.URL, "does not offer this read-only view"},
		{"offline", offlineURL, "Could not read the remote"},
	} {
		id, err := env.store.CreateInstance(tc.name, tc.url, strings.Repeat("d", 40))
		if err != nil {
			t.Fatal(err)
		}
		sel := &http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(id)}
		for _, path := range []string{"/peers/edge_v4", "/api/peers/edge_v4", "/api/peers/edge_v4/routes?" + url.Values{"dir": {"protocol"}}.Encode()} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(env.cookie)
			req.AddCookie(sel)
			rec := httptest.NewRecorder()
			env.srv.ServeHTTP(rec, req)
			body := rec.Body.String()
			if rec.Code != 200 || !strings.Contains(body, tc.want) {
				t.Errorf("%s %s: %d, want %q in %s", tc.name, path, rec.Code, tc.want, body)
			}
			if strings.Contains(body, "local-raw-line") || strings.Contains(body, "198.51.100.0/24") {
				t.Errorf("%s %s fell back to local data", tc.name, path)
			}
		}
	}
}

// A session BIRD reports but birdy does not model can be named like one of the
// literal local routes. The list has to link it through /peer/{name}, because
// /peers/new, /peers/seed and /peers/templates answer with the local pages.
func TestRemotePeersListLinksNamesThatShadowLocalRoutes(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	render(&nopHeaderWriter{&buf}, log, "remote_peers.html", remotePeersView{
		DashboardView: DashboardView{
			Active:         "peers",
			ReadOnly:       true,
			InstanceRemote: true,
			InstanceName:   "Edge 7",
			Sessions:       []protoRow{{Name: "new"}, {Name: "seed"}, {Name: "templates"}, {Name: "edge_v4"}},
		},
		remoteState: remoteState{Remote: true},
	})
	body := buf.String()
	for _, name := range []string{"new", "seed", "templates", "edge_v4"} {
		if !strings.Contains(body, `href="/peer/`+name+`"`) {
			t.Errorf("remote peers list does not link %q through /peer/", name)
		}
	}
	for _, shadowed := range []string{`href="/peers/new"`, `href="/peers/seed"`, `href="/peers/templates"`} {
		// The command palette is left out: it offers the peer template page to a remote view on purpose.
		if strings.Contains(strings.Replace(body, sectionOf(t, body, `<nav class="command-list">`, "</nav>"), "", 1), shadowed) {
			t.Errorf("remote peers list links the local route %q", shadowed)
		}
	}
}
