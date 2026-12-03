package federation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchApplyReadsTheirPaths(t *testing.T) {
	type seen struct{ path, rawQuery, auth, accept, cookie, fetchSite string }
	requests := make(chan seen, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- seen{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Accept"),
			r.Header.Get("Cookie"), r.Header.Get("Sec-Fetch-Site")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"served":"` + r.URL.Path + `"}`))
	}))
	defer srv.Close()

	c := Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}
	body, err := c.FetchChanges(context.Background())
	if err != nil || !strings.Contains(string(body), "/api/changes") {
		t.Fatalf("FetchChanges = %q, %v", body, err)
	}
	got := <-requests
	if got.path != "/api/changes" || got.rawQuery != "" {
		t.Errorf("FetchChanges requested %q?%q, want /api/changes with no query", got.path, got.rawQuery)
	}
	if got.auth != "Bearer secret" || got.accept != "application/json" || got.cookie != "" || got.fetchSite != "" {
		t.Errorf("auth=%q accept=%q cookie=%q fetch-site=%q", got.auth, got.accept, got.cookie, got.fetchSite)
	}

	body, err = c.FetchConfigHistory(context.Background(), 50, 50)
	if err != nil || !strings.Contains(string(body), "/api/changes/history") {
		t.Fatalf("FetchConfigHistory = %q, %v", body, err)
	}
	got = <-requests
	if got.path != "/api/changes/history" || got.rawQuery != "limit=50&offset=50" {
		t.Errorf("FetchConfigHistory requested %q?%q, want /api/changes/history?limit=50&offset=50", got.path, got.rawQuery)
	}
	if got.auth != "Bearer secret" || got.accept != "application/json" || got.cookie != "" || got.fetchSite != "" {
		t.Errorf("auth=%q accept=%q cookie=%q fetch-site=%q", got.auth, got.accept, got.cookie, got.fetchSite)
	}
}

func TestFetchApplyReadsReportWhyTheViewIsUnavailable(t *testing.T) {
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
	} {
		for _, path := range []string{"/api/changes", "/api/changes/history"} {
			t.Run(tc.name+" "+path, func(t *testing.T) {
				srv := httptest.NewServer(tc.handler)
				defer srv.Close()
				c := Client{BaseURL: srv.URL + "/hidden", Token: "secret", HTTP: loopbackClient}
				var err error
				if path == "/api/changes" {
					_, err = c.FetchChanges(context.Background())
				} else {
					_, err = c.FetchConfigHistory(context.Background(), 0, 50)
				}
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
	}
}

func TestFetchApplyReadsRefuseAnAnswerOverTheirLimit(t *testing.T) {
	for _, tc := range []struct {
		path string
		max  int
		want string
		read func(Client) ([]byte, error)
	}{
		{path: "/api/changes", max: maxChangeStateBytes, want: "remote change state exceeds 1024 KiB", read: func(c Client) ([]byte, error) {
			return c.FetchChanges(context.Background())
		}},
		{path: "/api/changes/history", max: maxHistoryBytes, want: "remote apply history exceeds 1024 KiB", read: func(c Client) ([]byte, error) {
			return c.FetchConfigHistory(context.Background(), 0, 50)
		}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`"` + strings.Repeat("x", tc.max) + `"`))
			}))
			defer srv.Close()

			_, err := tc.read(Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
