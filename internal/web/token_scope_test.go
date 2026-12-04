package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/store"
)

// eventsVia reads /api/events with a session cookie or with a bearer token.
func eventsVia(t *testing.T, env *testEnv, query, bearer string) []store.Event {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/events"+query, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else {
		req.AddCookie(env.cookie)
	}
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/events%s: status %d", query, rec.Code)
	}
	var payload struct {
		Events []store.Event `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Events
}

// An instance token is for the fleet view, which shows the last few events of
// each remote. It must not page through the whole audit trail or learn which
// operator did what.
func TestTokenReadOfEventsIsLimited(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("remote-secret")); err != nil {
		t.Fatal(err)
	}
	const total = 130
	for i := 1; i <= total; i++ {
		if err := env.store.InsertAudit("alice", store.EventModelChange, fmt.Sprintf("change %d", i)); err != nil {
			t.Fatal(err)
		}
	}

	for _, query := range []string{"", "?limit=500", "?limit=500&offset=100", "?offset=120", "?limit=51"} {
		events := eventsVia(t, env, query, "remote-secret")
		if len(events) != 50 {
			t.Errorf("token read %q: %d events, want 50", query, len(events))
			continue
		}
		if events[0].Message != fmt.Sprintf("change %d", total) {
			t.Errorf("token read %q starts at %q, want the newest event (offset ignored)", query, events[0].Message)
		}
		for _, e := range events {
			if e.Actor != "" {
				t.Errorf("token read %q exposes the actor %q", query, e.Actor)
				break
			}
		}
	}
	// What the federation client really asks for is untouched.
	if events := eventsVia(t, env, "?limit=8", "remote-secret"); len(events) != 8 {
		t.Errorf("token read ?limit=8: %d events, want 8", len(events))
	}

	// A signed-in operator sees everything, as before.
	events := eventsVia(t, env, "?limit=500&offset=100", "")
	if len(events) != total-100 {
		t.Errorf("session read: %d events, want %d", len(events), total-100)
	}
	if len(events) > 0 && events[0].Actor != "alice" {
		t.Errorf("session read lost the actor: %+v", events[0])
	}
}

// The event lands on the timeline, which token holders read, so its message must not quote the target's URL.
func TestInstanceDownEventOmitsTheURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String() + "/hidden-path"
	ln.Close() // nothing listens there now

	env := newTestEnv(t, false)
	id, err := env.store.CreateInstance("remote-edge", base, strings.Repeat("b", 40))
	if err != nil {
		t.Fatal(err)
	}
	// It was healthy a moment ago, so this refresh is a transition to offline.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := env.store.UpdateInstanceHealth(id, now, now, 5, ""); err != nil {
		t.Fatal(err)
	}
	env.srv.refreshInstanceHealth(t.Context())

	events, err := env.store.ListEvents(10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var down *store.Event
	for i := range events {
		if events[i].Kind == store.EventInstanceDown {
			down = &events[i]
		}
	}
	if down == nil {
		t.Fatalf("no instance_down event recorded: %+v", events)
	}
	if strings.Contains(down.Message, "hidden-path") || strings.Contains(down.Message, "http://") || strings.Contains(down.Message, "/api/dashboard") {
		t.Errorf("instance_down message quotes the URL: %q", down.Message)
	}
	if !strings.Contains(down.Message, "remote-edge") || !strings.Contains(down.Message, "refused") {
		t.Errorf("instance_down message should still name the instance and the cause: %q", down.Message)
	}
}

// Read-only mode is how birdy runs when it must not touch BIRD — which is also
// when a leaked token most needs to be revocable. Revoking narrows access to
// birdy itself, like the allow-list edits read-only mode already permits.
func TestInstanceTokensCanBeRevokedInReadOnlyMode(t *testing.T) {
	env := newTestEnv(t, true)
	id, err := env.store.CreateInstanceToken("Dashboard observer", store.HashInstanceAPIToken("scoped-secret"), "dashboard timeline", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("legacy-secret")); err != nil {
		t.Fatal(err)
	}
	valid := func(token string) bool {
		ok, err := env.store.VerifyInstanceAPIToken(token)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !valid("scoped-secret") || !valid("legacy-secret") {
		t.Fatal("setup: both tokens should be valid")
	}

	// The settings page offers the buttons...
	page := env.do(t, http.MethodGet, "/settings", nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf("/settings/instance-token/%d/revoke", id)) || !strings.Contains(page, `data-post="/settings/instance-token/revoke"`) {
		t.Error("read-only settings page should offer to revoke the tokens")
	}

	// ...and they work.
	if rec := env.do(t, http.MethodPost, fmt.Sprintf("/settings/instance-token/%d/revoke", id), url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke one in read-only mode: code=%d", rec.Code)
	}
	if valid("scoped-secret") {
		t.Error("the scoped token is still valid after revoking it")
	}
	if rec := env.do(t, http.MethodPost, "/settings/instance-token/revoke", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke all in read-only mode: code=%d", rec.Code)
	}
	if valid("legacy-secret") {
		t.Error("the legacy token is still valid after revoking it")
	}
}

// Minting a token writes birdy's own SQLite store and nothing else, so a node
// kept read-only still hands one out: that is the mode a router runs in when it
// must not be written to, and the central panel still has to read it. Read-only
// is a property of the node, not of the token, so the scope stays the
// observation scope the federation client expects.
func TestInstanceTokenCanBeGeneratedInReadOnlyMode(t *testing.T) {
	env := newTestEnv(t, true)

	page := env.do(t, http.MethodGet, "/settings", nil).Body.String()
	if !strings.Contains(page, `action="/settings/instance-token"`) || !strings.Contains(page, `name="expiry"`) {
		t.Fatal("read-only settings page must offer the token form at POST /settings/instance-token")
	}
	if strings.Contains(page, "New tokens cannot be generated") {
		t.Error("the page still claims a read-only node cannot mint a token")
	}

	rec := env.do(t, http.MethodPost, "/settings/instance-token", url.Values{"expiry": {"30"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("generating a token in read-only mode: code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// The page it answers with is still a read-only node's page.
	if strings.Contains(body, `id="restore-form"`) {
		t.Error("the token page offered a write panel on a read-only node")
	}
	match := regexp.MustCompile(`id="new-instance-token"[^>]*value="([^"]+)"`).FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("the generated token is not on the page: %s", body)
	}

	tokens, err := env.store.ListInstanceTokens()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 {
		t.Fatalf("stored tokens = %d, want 1", len(tokens))
	}
	if tokens[0].Scope != "dashboard timeline peers" {
		t.Errorf("token scope = %q, want the observation scope", tokens[0].Scope)
	}
	if tokens[0].ExpiresAt == "" {
		t.Error("the 30-day lifetime was not stored")
	}

	// A bearer read with the fresh token is accepted: the stored hash and the
	// scope authorize exactly what the central panel asks this node for.
	eventsVia(t, env, "?limit=8", match[1])
}
