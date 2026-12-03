package federation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchPeerReadsUseTheTokenReadShape(t *testing.T) {
	type seen struct{ path, auth, accept, cookie, fetchSite string }
	got := make(chan seen, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("Accept"),
			r.Header.Get("Cookie"), r.Header.Get("Sec-Fetch-Site")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"edge v4"}`))
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL + "/", Token: "secret", HTTP: loopbackClient}

	if body, err := c.FetchPeerDetail(context.Background(), "edge v4"); err != nil || !strings.Contains(string(body), "edge v4") {
		t.Fatalf("FetchPeerDetail = %q, %v", body, err)
	}
	if _, err := c.FetchPeerRoutes(context.Background(), "edge v4", "export", 50, 25); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/api/peers/edge%20v4", "/api/peers/edge%20v4/routes?dir=export&limit=25&offset=50"} {
		s := <-got
		if s.path != want {
			t.Errorf("request %q, want %q", s.path, want)
		}
		if s.auth != "Bearer secret" || s.accept != "application/json" || s.cookie != "" || s.fetchSite != "" {
			t.Errorf("%s: auth=%q accept=%q cookie=%q fetch-site=%q", s.path, s.auth, s.accept, s.cookie, s.fetchSite)
		}
	}
}

// A target that keeps the paths behind its login (Birdy v0.7.1 redirects to
// /login), does not know them, or answers with a page instead of JSON does not
// offer the view; a rejected token is reported as such. No error quotes the URL.
func TestFetchPeerReadsReportWhyAViewIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		notOff  bool
		want    string
	}{
		{"v0.7.1 login redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}, true, "does not offer"},
		{"unknown path", http.NotFound, true, "does not offer"},
		{"html page", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		}, true, "does not offer"},
		{"rejected token", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}, false, "rejected the instance token"},
		{"server error", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}, false, "HTTP 500"},
		{"oversized", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`"` + strings.Repeat("x", maxPeerDetailBytes) + `"`))
		}, false, "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := (Client{BaseURL: srv.URL + "/hidden", Token: "secret", HTTP: loopbackClient}).FetchPeerDetail(context.Background(), "edge_v4")
			if err == nil {
				t.Fatal("want an error")
			}
			if errors.Is(err, ErrNotOffered) != tc.notOff || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q (not offered: %v)", err, tc.want, tc.notOff)
			}
			if strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "http://") {
				t.Errorf("error quotes the target URL: %v", err)
			}
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close()
	_, err := (Client{BaseURL: addr + "/hidden", Token: "secret", HTTP: loopbackClient}).FetchPeerRoutes(context.Background(), "edge_v4", "protocol", 0, 50)
	if err == nil || strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "http://") {
		t.Errorf("offline target: err = %v, want an error without the URL", err)
	}
	if _, err := (Client{BaseURL: addr, Token: "secret"}).FetchPeerDetail(context.Background(), ""); err == nil {
		t.Error("an empty peer name was sent")
	}
}
