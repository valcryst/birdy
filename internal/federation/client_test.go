package federation

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestFetchDashboardUsesBearerAndBoundsResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"statusOK":true}`))
	}))
	defer srv.Close()
	body, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchDashboard(context.Background())
	if err != nil || !strings.Contains(string(body), "statusOK") {
		t.Fatalf("body=%s err=%v", body, err)
	}
}

func TestFetchDashboardDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchDashboard(context.Background()); err == nil {
		t.Fatal("expected redirect status error")
	}
}

func TestFetchEventsUsesReadOnlyEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/events" || r.URL.Query().Get("limit") != "8" {
			t.Fatalf("request = %s", r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"events":[{"id":7,"ts":"2026-07-18T10:00:00Z","kind":"session_up","message":"peer up"}]}`))
	}))
	defer srv.Close()
	events, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchEvents(context.Background(), 8)
	if err != nil || len(events) != 1 || events[0].Message != "peer up" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

// BlockedAddr is the one predicate both the save-time URL check and the
// dial-time check use, so the two cannot drift.
func TestBlockedAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1":              true,
		"127.8.9.10":             true,
		"::1":                    true,
		"169.254.169.254":        true, // cloud metadata
		"fe80::1":                true,
		"fe80::1%eth0":           true,
		"0.0.0.0":                true,
		"::":                     true,
		"224.0.0.1":              true,
		"ff02::1":                true,
		"::ffff:127.0.0.1":       true, // IPv4-mapped forms of the above
		"::ffff:169.254.169.254": true,
		"::ffff:0.0.0.0":         true,
		"10.0.0.5":               false, // private management networks stay reachable
		"172.16.3.4":             false,
		"192.168.1.2":            false,
		"fd00::1":                false,
		"::ffff:10.0.0.5":        false,
		"192.0.2.10":             false,
		"2001:db8::1":            false,
	} {
		if got := BlockedAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("BlockedAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}

// The save-time check only sees the URL the operator typed. The production
// client refuses the address it is actually about to connect to, whatever a
// name resolved to at that moment — here the httptest server on loopback
// stands in for a name that was re-pointed after it was saved.
func TestDefaultClientRefusesBlockedAddressAtDialTime(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]

	// By literal, and by a name that resolves to loopback without any DNS query.
	for _, base := range []string{srv.URL, "http://localhost" + port} {
		c := Client{BaseURL: base, Token: "secret"}
		if _, err := c.FetchDashboard(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot be a remote Birdy target") {
			t.Errorf("FetchDashboard(%s) err = %v, want the dial-time refusal", base, err)
		}
		if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot be a remote Birdy target") {
			t.Errorf("Check(%s) err = %v, want the dial-time refusal", base, err)
		}
		if _, err := c.FetchEvents(context.Background(), 8); err == nil || !strings.Contains(err.Error(), "cannot be a remote Birdy target") {
			t.Errorf("FetchEvents(%s) err = %v, want the dial-time refusal", base, err)
		}
	}
	if reached {
		t.Fatal("the default client connected to a loopback address")
	}
}

// The dial check must not get in the way of an address that is allowed: the
// same guarded client, told (as only a test can) that loopback is fine, still
// completes the request.
func TestGuardedClientReachesAnAllowedAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"statusOK":true}`))
	}))
	defer srv.Close()
	seen := 0
	guarded := newHTTPClient(func(addr netip.Addr) bool {
		seen++
		return !addr.IsLoopback() && BlockedAddr(addr)
	}, 5*time.Second)
	if _, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: guarded}).FetchDashboard(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("the dial check never ran")
	}
}

// A captured v0.7.1 dashboard from BIRD 2.17.1 and one from BIRD 3.3.4 in
// --bird-mode=3 must reach the caller byte for byte. This is the guard against
// a future "helpful" normalisation step: the consumer unmarshals the payload
// itself, and a version-conditional rewrite here would silently change what an
// unchanged v0.7.1 panel sees. The fixtures are real responses, see
// testdata/README.md.
func TestFetchDashboardKeepsCapturedBird2AndBird3Payloads(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
	}{
		{name: "bird2-v071", fixture: "testdata/dashboard-bird2-v071.json"},
		{name: "bird3-worktree", fixture: "testdata/dashboard-bird3-worktree.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := readFederationFixture(t, tc.fixture)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(want)
			}))
			defer srv.Close()
			got, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchDashboard(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("dashboard payload from %s changed: got %d bytes, want %d", tc.fixture, len(got), len(want))
			}
		})
	}
}

// The v0.7.1 timeline response carries top-level fields beyond "events"
// (readOnly, hasMore). The federation client must ignore them and still decode
// the identical event projection for both BIRD dialects; a decoder that starts
// rejecting unknown fields would break against an unchanged target.
func TestFetchEventsDecodesCapturedBird2AndBird3Timelines(t *testing.T) {
	cases := []struct {
		name        string
		fixture     string
		firstID     int64
		lastID      int64
		firstKind   string
		firstText   string
		lastMessage string
	}{
		{
			name:        "bird2-v071",
			fixture:     "testdata/events-bird2-v071.json",
			firstID:     17,
			lastID:      10,
			firstKind:   "flap",
			firstText:   "PEER_V4 (BGP) flapped (down for 5s)",
			lastMessage: "PEER_V4 (BGP) established",
		},
		{
			name:        "bird3-worktree",
			fixture:     "testdata/events-bird3-worktree.json",
			firstID:     18,
			lastID:      11,
			firstKind:   "flap",
			firstText:   "PEER_V4 (BGP) flapped (down for 5s)",
			lastMessage: "PEER_V4 (BGP) established",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := readFederationFixture(t, tc.fixture)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(payload)
			}))
			defer srv.Close()
			events, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchEvents(context.Background(), 8)
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 8 {
				t.Fatalf("%s: decoded %d events, want 8", tc.fixture, len(events))
			}
			if events[0].ID != tc.firstID || events[0].Kind != tc.firstKind || events[0].Message != tc.firstText {
				t.Errorf("%s: first event = %+v, want id=%d kind=%s message=%q", tc.fixture, events[0], tc.firstID, tc.firstKind, tc.firstText)
			}
			last := events[len(events)-1]
			if last.ID != tc.lastID || last.Kind != "session_up" || last.Message != tc.lastMessage {
				t.Errorf("%s: last event = %+v, want id=%d kind=session_up message=%q", tc.fixture, last, tc.lastID, tc.lastMessage)
			}
			if events[0].Actor != "" {
				t.Errorf("%s: token read exposed actor %q", tc.fixture, events[0].Actor)
			}
		})
	}
}

// The target's host check exempts these endpoints from the name allow-list
// only for a bearer-token request that is not a browser. The client therefore
// has to look like a machine client: Authorization, Accept and a birdy
// User-Agent, with no cookie and no Fetch Metadata. Sending either one would
// make a target reached by DNS name answer 403, which the panel would show as
// an unreachable instance.
func TestFederationReadsKeepTheHostCheckExemptRequestShape(t *testing.T) {
	type observed struct {
		method, path, authorization, accept, userAgent, cookie, fetchSite, fetchMode string
	}
	seen := make(chan observed, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- observed{
			method:        r.Method,
			path:          r.URL.RequestURI(),
			authorization: r.Header.Get("Authorization"),
			accept:        r.Header.Get("Accept"),
			userAgent:     r.Header.Get("User-Agent"),
			cookie:        r.Header.Get("Cookie"),
			fetchSite:     r.Header.Get("Sec-Fetch-Site"),
			fetchMode:     r.Header.Get("Sec-Fetch-Mode"),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"statusOK":true,"events":[]}`))
	}))
	defer srv.Close()
	client := Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}
	if _, err := client.FetchDashboard(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchEvents(context.Background(), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchPeerDetail(context.Background(), "edge_v4"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchPeerRoutes(context.Background(), "edge_v4", "export", 0, 25); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/dashboard", "/api/dashboard", "/api/events?limit=8", "/api/peers/edge_v4", "/api/peers/edge_v4/routes?dir=export&limit=25&offset=0"} {
		got := <-seen
		if got.method != http.MethodGet || got.path != path {
			t.Errorf("request = %s %s, want GET %s", got.method, got.path, path)
		}
		if got.authorization != "Bearer secret" {
			t.Errorf("%s: Authorization = %q", got.path, got.authorization)
		}
		if got.accept != "application/json" {
			t.Errorf("%s: Accept = %q", got.path, got.accept)
		}
		if got.cookie != "" {
			t.Errorf("%s: sent Cookie %q", got.path, got.cookie)
		}
		if got.fetchSite != "" || got.fetchMode != "" {
			t.Errorf("%s: sent Fetch Metadata site=%q mode=%q", got.path, got.fetchSite, got.fetchMode)
		}
		if got.path == "/api/events?limit=8" && got.userAgent != "birdy-federation" {
			t.Errorf("events User-Agent = %q", got.userAgent)
		}
	}
}

// readFederationFixture reads one captured v0.7.1 response by its exact
// package-relative path. The failure names the path so a moved or renamed
// capture is not reported as a decoding bug.
func readFederationFixture(t *testing.T, path string) []byte {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured federation fixture %q: %v", path, err)
	}
	return payload
}

// loopbackClient is the production client with the one difference a test
// needs: httptest servers listen on 127.0.0.1, which the dial check refuses.
// Everything else about it (timeouts, no redirects, the check itself for every
// other blocked range) is what production runs.
var loopbackClient = newHTTPClient(func(addr netip.Addr) bool {
	return !addr.Unmap().IsLoopback() && BlockedAddr(addr)
}, 5*time.Second)

// brokenTrailerServer answers with a JSON body and a trailer line net/http cannot
// parse; the parser quotes that line, so a marker in it stands for target bytes.
func brokenTrailerServer(t *testing.T, trailer string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack the stand-in target: %v", err)
			return
		}
		defer conn.Close()
		fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n")
		fmt.Fprint(buf, "2\r\n{}\r\n0\r\n")
		fmt.Fprintf(buf, "%s: v\r\n\r\n", trailer)
		if err := buf.Flush(); err != nil {
			t.Errorf("write the stand-in answer: %v", err)
		}
	}))
	return srv
}

func TestFetchModelKeepsAnUnbuildableURLOffItsError(t *testing.T) {
	const marker = "birdy-private"
	c := Client{BaseURL: "http://edge." + marker + ".invalid:bad-port/hidden", Token: "secret"}

	_, err := c.FetchModel(context.Background(), "policies")
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "the URL saved for the target cannot be used for a request") {
		t.Errorf("err = %v, want the classified request failure", err)
	}
	for _, detail := range []string{marker, "bad-port", "hidden", "http://"} {
		if strings.Contains(err.Error(), detail) {
			t.Errorf("err quotes the saved URL (%q): %v", detail, err)
		}
	}
}

func TestCheckKeepsABodyReadFailureOutOfItsError(t *testing.T) {
	const marker = "/opt/birdy-private/edge7"
	srv := brokenTrailerServer(t, marker+"@trailer")
	defer srv.Close()

	_, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).Check(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "the target's answer could not be read to the end") {
		t.Errorf("err = %v, want the classified read failure", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Errorf("err quotes the target's answer: %v", err)
	}
}

func TestFetchEventsKeepsTheDecodersTextOutOfItsError(t *testing.T) {
	const marker = "/opt/birdy-private/edge7"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"events":[{"id":7,"ts":%q}]}`, marker)
	}))
	defer srv.Close()

	_, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchEvents(context.Background(), 8)
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "the target's timeline is not readable JSON") {
		t.Errorf("err = %v, want the classified decode failure", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Errorf("err quotes the payload: %v", err)
	}
}
