package federation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// FetchModel names a collection, never a path: each name has to reach its own
// route with the same machine-readable request shape the other federation reads
// use, and the target's answer has to come back byte for byte.
func TestFetchModelReadsTheWhitelistedCollections(t *testing.T) {
	type seen struct{ path, auth, accept, cookie, fetchSite string }
	requests := make(chan seen, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- seen{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Accept"),
			r.Header.Get("Cookie"), r.Header.Get("Sec-Fetch-Site")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"served":"` + strings.TrimPrefix(r.URL.Path, "/api/model/") + `"}`))
	}))
	defer srv.Close()

	c := Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}
	for _, tc := range []struct{ collection, path string }{
		{"policies", "/api/model/policies"},
		{"prefix-sets", "/api/model/prefix-sets"},
		{"as-sets", "/api/model/as-sets"},
		{"communities", "/api/model/communities"},
		{"static-routes", "/api/model/static-routes"},
	} {
		body, err := c.FetchModel(context.Background(), tc.collection)
		if err != nil || !strings.Contains(string(body), tc.collection) {
			t.Fatalf("FetchModel(%q) = %q, %v", tc.collection, body, err)
		}
		got := <-requests
		if got.path != tc.path {
			t.Errorf("FetchModel(%q) requested %q, want %q", tc.collection, got.path, tc.path)
		}
		if got.auth != "Bearer secret" || got.accept != "application/json" || got.cookie != "" || got.fetchSite != "" {
			t.Errorf("%s: auth=%q accept=%q cookie=%q fetch-site=%q", got.path, got.auth, got.accept, got.cookie, got.fetchSite)
		}
	}
}

func TestFetchModelRefusesAnUnknownCollection(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer srv.Close()

	_, err := (Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}).FetchModel(context.Background(), "../api/dashboard")
	if err == nil || !strings.Contains(err.Error(), "does not serve the model collection") {
		t.Errorf("err = %v, want a refusal naming the collection", err)
	}
	if reached {
		t.Error("an unknown collection name still reached the target")
	}
}

func TestFetchModelReportsWhyACollectionIsUnavailable(t *testing.T) {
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
		{"over the limit", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`"` + strings.Repeat("x", 4<<20) + `"`))
		}, false, "exceeds 4096 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := (Client{BaseURL: srv.URL + "/hidden", Token: "secret", HTTP: loopbackClient}).FetchModel(context.Background(), "prefix-sets")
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

// net/http's own error carries the URL, the dialled address or a redirect's
// Location, so the sentence has to be built from the reason alone.
func TestFetchModelReportsTransportFailuresWithoutTheirDetail(t *testing.T) {
	const internalHost = "internal-birdy-edge.invalid"
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// url.Parse rejects this Location before CheckRedirect can veto it, and
		// net/http quotes it in the returned error.
		w.Header().Set("Location", "http://"+internalHost+":8080/%zz")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()

	refused := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	refusedURL := refused.URL
	refused.Close()

	for _, tc := range []struct{ name, base, want string }{
		{"malformed redirect", redirect.URL, "the connection to the target failed"},
		{"refused connection", refusedURL, "the target refused the connection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (Client{BaseURL: tc.base, Token: "secret", HTTP: loopbackClient}).FetchModel(context.Background(), "policies")
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			for _, detail := range []string{internalHost, "127.0.0.1", "http://", "%zz", "Location"} {
				if strings.Contains(err.Error(), detail) {
					t.Errorf("err quotes transport detail %q: %v", detail, err)
				}
			}
		})
	}
}
