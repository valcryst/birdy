package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

func TestRemoteSelectionViewsAndGuards(t *testing.T) {
	token := strings.Repeat("b", 40)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected federation request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/dashboard":
			fmt.Fprint(w, `{"protocols":[{"name":"remote_v4","proto":"BGP","state":"up","info":"Established","up":true,"imported":42},{"name":"zero_routes","proto":"BGP","hasCounts":true}],"sessionUnmanaged":1}`)
		case "/api/events":
			fmt.Fprint(w, `{"events":[{"id":7,"ts":"2026-01-01T10:00:00Z","kind":"session_up","message":"remote event"}]}`)
		default:
			t.Errorf("unexpected remote path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()
	env := newTestEnv(t, false)
	id, err := env.store.CreateInstance("Remote edge", remote.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.InsertEvent(store.EventSessionUp, "edge_v4", "local-only-event"); err != nil {
		t.Fatal(err)
	}
	do := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(env.cookie)
		r.AddCookie(&http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(id)})
		w := httptest.NewRecorder()
		env.srv.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		method, path, want string
		status             int
	}{
		{"GET", "/", "remote_v4", 200},
		{"GET", "/peers", "remote_v4", 200},
		{"GET", "/timeline", "remote event", 200},
		{"GET", "/api/events", "remote event", 200},
		{"POST", "/changes/history/1/reapply", "Not available for a remote instance", 403},
		{"GET", "/peers/remote_v4/edit", "Not available for a remote instance", 403},
		{"GET", "/lg", "Not available for a remote instance", 403},
		{"GET", "/settings", "Not available for a remote instance", 403},
		{"GET", "/api/lg?q=192.0.2.0", "Not available for a remote instance", 403},
		{"POST", "/apply", "Not available for a remote instance", 403},
		{"POST", "/rpki/test/restart", "Not available for a remote instance", 403},
	} {
		w := do(tc.method, tc.path)
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.want) {
			t.Errorf("%s %s => %d, want %d with %q", tc.method, tc.path, w.Code, tc.status, tc.want)
		}
		for _, unexpected := range []string{"local-only-event", `href="/peers/new"`, `href="/peers/seed"`, `href="/lg"`, `href="/policies"`, `href="/library/prefix-sets"`, `href="/changes"`, `href="/settings"`, `href="/instances"`, `href="/profile"`} {
			if strings.Contains(body, unexpected) {
				t.Errorf("%s includes %q from the local instance", tc.path, unexpected)
			}
		}
	}
	for _, path := range []string{"/", "/peers", "/timeline"} {
		body := do("GET", path).Body.String()
		for _, want := range []string{`href="/"`, `href="/peers"`, `href="/timeline"`, `href="/instances/select?id=0"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lost a navigation entry the remote view keeps: missing %q", path, want)
			}
		}
		if n := strings.Count(body, `href="/instances/select?id=0"`); n != 1 {
			t.Errorf("%s has %d ways back to the local instance, want exactly 1", path, n)
		}
	}
	local := httptest.NewRequest("GET", "/", nil)
	local.AddCookie(env.cookie)
	localRec := httptest.NewRecorder()
	env.srv.ServeHTTP(localRec, local)
	if body := localRec.Body.String(); !strings.Contains(body, `href="/settings"`) || !strings.Contains(body, `href="/lg"`) {
		t.Error("the local view lost navigation entries that only a remote view hides")
	}
	peers := do("GET", "/peers").Body.String()
	for _, want := range []string{"<td>&mdash;</td><td>&mdash;</td>", "<td>0</td><td>0</td>"} {
		if !strings.Contains(peers, want) {
			t.Errorf("remote peers did not distinguish unknown from measured counts: missing %q", want)
		}
	}
	remote.Close()
	for _, path := range []string{"/peers", "/timeline"} {
		body := do("GET", path).Body.String()
		if !strings.Contains(body, "Could not read the remote") || strings.Contains(body, "local-only-event") || strings.Contains(body, "edge_v4") {
			t.Errorf("%s did not show an explicit error without local fallback", path)
		}
	}
}
