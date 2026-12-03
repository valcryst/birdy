package federation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFetchLookingGlassForwardsTheLookingGlassQuery(t *testing.T) {
	type seen struct{ path, rawQuery, auth, accept, cookie, fetchSite string }
	requests := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- seen{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Accept"),
			r.Header.Get("Cookie"), r.Header.Get("Sec-Fetch-Site")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"protocol","target":"remote_v4","ran":true,"tables":[]}`))
	}))
	defer srv.Close()

	query := url.Values{
		"type": {"protocol"}, "target": {"remote_v4"}, "all": {"1"},
		"offset": {"50"}, "limit": {"50"},
		// Neither of these is the looking glass's: they stay here.
		"tab": {"diag"}, "junk": {"1"},
	}
	body, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchLookingGlass(context.Background(), query)
	if err != nil || !strings.Contains(string(body), `"target":"remote_v4"`) {
		t.Fatalf("FetchLookingGlass = %q, %v", body, err)
	}
	got := <-requests
	if got.path != "/api/lg" {
		t.Errorf("requested %q, want /api/lg", got.path)
	}
	if want := "all=1&limit=50&offset=50&target=remote_v4&type=protocol"; got.rawQuery != want {
		t.Errorf("forwarded %q, want %q", got.rawQuery, want)
	}
	if got.auth != "Bearer secret" || got.accept != "application/json" || got.cookie != "" || got.fetchSite != "" {
		t.Errorf("auth=%q accept=%q cookie=%q fetch-site=%q", got.auth, got.accept, got.cookie, got.fetchSite)
	}
}

func TestFetchLookingGlassDropsEveryUnknownParameter(t *testing.T) {
	rawQuery := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery <- r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"for","ran":false}`))
	}))
	defer srv.Close()

	if _, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchLookingGlass(context.Background(), url.Values{
		"tab": {"diag"}, "tool": {"ping"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := <-rawQuery; got != "" {
		t.Errorf("forwarded %q, want no query", got)
	}
}

func TestFetchLookingGlassReportsWhyTheViewIsUnavailable(t *testing.T) {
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
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := (Client{BaseURL: srv.URL + "/hidden", Token: "secret", HTTP: loopbackClient}).FetchLookingGlass(context.Background(), url.Values{
				"type": {"protocol"}, "target": {"remote_v4"},
			})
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

func TestFetchLookingGlassRefusesAnAnswerOverItsLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`"` + strings.Repeat("x", maxLookingGlassBytes) + `"`))
	}))
	defer srv.Close()

	_, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchLookingGlass(context.Background(), url.Values{
		"type": {"protocol"}, "target": {"remote_v4"},
	})
	if err == nil || !strings.Contains(err.Error(), "remote looking glass exceeds 4096 KiB") {
		t.Errorf("err = %v, want the 4 MiB limit", err)
	}
}
