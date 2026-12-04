package web

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

func TestModelAPIsCarryNoSecrets(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("model-read")); err != nil {
		t.Fatal(err)
	}
	seedModelFixture(t, env, centralModel)
	const peerSecret = "hunter2-peer-secret"
	if _, err := env.store.CreatePeer(store.Peer{
		Name: localOnlyPeer, Role: store.RoleUpstream, NeighborIP: "192.0.2.9", RemoteASN: 64500,
		Enabled: true, Password: peerSecret,
	}); err != nil {
		t.Fatal(err)
	}

	// Spelled out per collection rather than read off the table, so a collection cannot be added without deciding what its answer carries.
	envelope := map[string]string{
		"policies":       `"imports"`,
		"prefix-sets":    `"sets"`,
		"as-sets":        `"bgpq4"`,
		"communities":    `"defs"`,
		"static-routes":  `"routes"`,
		"peer-templates": `"templates"`,
	}
	for _, c := range modelCollections {
		path, ok := c.apiPath()
		if !ok {
			t.Errorf("the collection table row %q has no wire path", c.name)
			continue
		}
		shape, ok := envelope[c.name]
		if !ok {
			t.Errorf("the table serves %q, for which this test has no envelope", c.name)
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			rec := tokenGet(t, env, path, "model-read", "")
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("token read: %d %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			body := rec.Body.String()
			if !strings.Contains(body, shape) {
				t.Errorf("the answer is not the model view: %s", body)
			}
			if strings.Contains(strings.ToLower(body), "password") || strings.Contains(body, peerSecret) {
				t.Errorf("the model answer carries a session password: %s", body)
			}
		})
	}
}

func TestModelCollectionsMatchTheFederation(t *testing.T) {
	seen := map[string]bool{}
	webNames := make([]string, 0, len(modelCollections))
	for _, c := range modelCollections {
		webNames = append(webNames, c.name)
		if seen[c.name] {
			t.Errorf("the collection table names %q twice", c.name)
		}
		seen[c.name] = true
		if _, ok := c.apiPath(); !ok {
			t.Errorf("the table carries %q, which the federation does not serve", c.name)
		}
	}
	federationNames := make([]string, 0, len(federation.ModelCollections))
	for _, c := range federation.ModelCollections {
		federationNames = append(federationNames, c.Name)
		if _, ok := modelCollectionFor(c.Name); !ok {
			t.Errorf("the federation serves %q, for which no model page exists", c.Name)
		}
	}
	slices.Sort(webNames)
	slices.Sort(federationNames)
	if !slices.Equal(webNames, federationNames) {
		t.Errorf("the collection lists disagree: this instance renders %v, the federation serves %v", webNames, federationNames)
	}
}

// modelCollectionRoutes lists the /api/model/ patterns server.go registers, the peer contract among them.
func modelCollectionRoutes(t *testing.T) []string {
	t.Helper()
	var patterns []string
	for _, route := range registeredMuxRoutes(t) {
		if strings.HasPrefix(route.pattern, "GET /api/model/") {
			patterns = append(patterns, route.pattern)
		}
	}
	return patterns
}

func TestModelRoutesAgreeAtEveryLayer(t *testing.T) {
	env := newTestEnv(t, false)

	// The peer contract serves one neighbor, which the federation's collection list
	// does not carry. Exact pattern, so any other /api/model/ route needs a collection.
	const peerContract = "GET /api/model/peers/{name}"
	registered := modelCollectionRoutes(t)
	if !slices.Contains(registered, peerContract) {
		t.Errorf("server.go registers no route for %q", peerContract)
	}
	registered = slices.DeleteFunc(registered, func(pattern string) bool { return pattern == peerContract })
	if len(registered) != len(federation.ModelCollections) {
		t.Errorf("server.go registers %d model routes %v, the federation serves %d collections", len(registered), registered, len(federation.ModelCollections))
	}

	for _, c := range federation.ModelCollections {
		t.Run(c.Name, func(t *testing.T) {
			pattern := "GET " + c.Path
			shape, ok := modelCollectionFor(c.Name)
			if !ok {
				t.Fatalf("the collection table has no row for %q", c.Name)
			}
			if got, ok := shape.apiPattern(); !ok || got != pattern {
				t.Errorf("the collection table serves %q at %q (found=%v), want %q", c.Name, got, ok, pattern)
			}
			if !modelTokenPathSet[c.Path] {
				t.Errorf("the host exemption does not carry %q", c.Path)
			}
			if !remotePageServed(pattern) {
				t.Errorf("the remote guard does not admit %q", pattern)
			}
			if got, ok := modelCollectionAt(pattern); !ok || got.name != c.Name {
				t.Errorf("the pattern %q dispatches to collection %q (found=%v), want %q", pattern, got.name, ok, c.Name)
			}
			if _, got := env.srv.mux.Handler(httptest.NewRequest(http.MethodGet, c.Path, nil)); got != pattern {
				t.Errorf("a GET of %q ranks as %q on the mux, want %q", c.Path, got, pattern)
			}
			if !slices.Contains(registered, pattern) {
				t.Errorf("server.go registers no route for %q", pattern)
			}
		})
	}
}
