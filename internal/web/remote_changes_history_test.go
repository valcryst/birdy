package web

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

const localOnlyVersion = "local-only-version-message"

const (
	localCandidatePeer   = "local_candidate_peer"
	localCandidateSecret = "local-candidate-secret"
)

func seedLocalApplyHistory(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := env.store.CreateConfigVersion(store.ConfigVersion{
		SHA256: strings.Repeat("a", 64), Size: 1024,
		ConfigText: "router id 192.0.2.1;\n", Status: store.ConfigConfirmed,
		Message: localOnlyVersion,
	}); err != nil {
		t.Fatal(err)
	}
}

func applyIdentity(t *testing.T, env *testEnv) {
	t.Helper()
	if err := env.store.SaveSettings(store.Settings{
		RouterID: "192.0.2.1", LocalASN: sql.NullInt64{Int64: 65551, Valid: true},
		BirdSocketPath: "/run/bird/bird.ctl", ListenAddr: "127.0.0.1:8080",
	}); err != nil {
		t.Fatal(err)
	}
}

func newCentralApplyEnv(t *testing.T, targetURL string) *remoteSelectionEnv {
	t.Helper()
	env := newTestEnv(t, false)
	applyIdentity(t, env)
	if _, err := env.store.CreatePeer(store.Peer{
		Name: localCandidatePeer, Role: store.RoleUpstream, NeighborIP: "192.0.2.9",
		RemoteASN: 64500, Enabled: true, Password: localCandidateSecret,
	}); err != nil {
		t.Fatal(err)
	}
	seedLocalApplyHistory(t, env)
	instance, err := env.store.CreateInstance("Remote edge", targetURL, remoteTargetToken)
	if err != nil {
		t.Fatal(err)
	}
	return &remoteSelectionEnv{env: env, instance: instance}
}

func answeringApplyTarget(t *testing.T, path, body string) *httptest.Server {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(target.Close)
	return target
}

func completeChangesBody() string {
	return `{"ownership":"owned","pending":false,"pendingSecs":0,"pendingMessage":"","inSync":true,"applyTimeout":60,` +
		`"liveSessions":[],"regressed":[],"renderErr":"","liveErr":"",` +
		`"added":0,"removed":0,"identical":true,"check":{"OK":true},` +
		`"warnings":[],"wouldRemove":[],"peerCount":0,"setCount":0,"policyCount":0,` +
		`"candidateHash":"` + remoteRunningHash + `","runningHash":"` + remoteRunningHash + `"}`
}

func newRecordingHistoryTarget(t *testing.T) (*httptest.Server, chan url.Values) {
	t.Helper()
	queries := make(chan url.Values, 4)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/changes/history" {
			t.Errorf("the remote read asked for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
			t.Errorf("the history read carried %q", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		queries <- q
		offset, _ := strconv.Atoi(q.Get("offset"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"versions":[`+
			`{"id":%d,"createdAt":"2026-11-20T10:00:00Z","status":"confirmed","size":4096,"sha256":"%s","message":"remote history row %d"},`+
			`{"id":%d,"createdAt":"2026-11-19T10:00:00Z","status":"reverted","size":2048,"sha256":"%s","message":"remote history row %d"}],`+
			`"total":120}`,
			5000-offset, remoteRunningHash, offset+1, 4999-offset, remoteCandidateHash, offset+2)
	}))
	t.Cleanup(target.Close)
	return target, queries
}

func TestRemoteHistoryForwardsThePageAndRebuildsItsPager(t *testing.T) {
	target, queries := newRecordingHistoryTarget(t)
	env := newRemoteSelectionEnv(t, target)

	body := env.do(t, http.MethodGet, "/changes/history?offset=50&limit=50").Body.String()
	var got url.Values
	select {
	case got = <-queries:
	default:
		t.Fatal("the remote page never asked the target")
	}
	if want := "limit=50&offset=50"; got.Encode() != want {
		t.Errorf("the target was asked %q, want %q", got.Encode(), want)
	}
	for _, want := range []string{
		"remote history row 51", "remote history row 52",
		"rows 51\u201352 of 120",
		`href="/changes/history?limit=50&amp;offset=0"`,
		`href="/changes/history?limit=50&amp;offset=100"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the remote history page does not carry %q", want)
		}
	}
	links := anchorLinks(body)
	if len(links) == 0 {
		t.Fatal("the remote history page yielded no links at all")
	}
	for _, link := range links {
		if strings.HasPrefix(link, "/api/") {
			t.Errorf("the remote history page links to the target's API: %s", link)
		}
	}
}

func TestRemoteChangesPagesReportFailuresWithoutFallback(t *testing.T) {
	offline := httptest.NewServer(http.NotFoundHandler())
	offlineURL := offline.URL
	offline.Close()

	for _, page := range []struct{ path, api, failure, local, dataArea string }{
		{path: "/changes", api: "/api/changes", failure: remoteChangesFailure, local: localCandidatePeer,
			dataArea: `aria-label="Configuration readiness"`},
		{path: "/changes/history", api: "/api/changes/history", failure: remoteHistoryFailure, local: localOnlyVersion,
			dataArea: "data-search-target"},
	} {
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
			{name: "JSON that is not the view", handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"protocols":[],"sessionCounters":{}}`))
			}, want: "returned invalid"},
		} {
			t.Run(page.path+" "+tc.name, func(t *testing.T) {
				targetURL := tc.url
				if targetURL == "" {
					target := httptest.NewServer(tc.handler)
					defer target.Close()
					targetURL = target.URL
				}
				env := newCentralApplyEnv(t, targetURL)

				body := env.do(t, http.MethodGet, page.path).Body.String()
				if !strings.Contains(body, page.failure) || !strings.Contains(body, tc.want) {
					t.Errorf("the page does not say %q: %s", tc.want, body)
				}
				if !strings.Contains(body, `class="card-body error-text"`) {
					t.Error("the failure is not drawn in the error module")
				}
				if strings.Contains(body, page.dataArea) {
					t.Error("the failure page still draws the data area")
				}
				if strings.Contains(body, page.local) || strings.Contains(body, targetURL) {
					t.Error("the failure page shows this instance's data or the target URL")
				}

				rec := env.do(t, http.MethodGet, page.api)
				if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), page.failure) {
					t.Errorf("the JSON read answers %d with %s", rec.Code, rec.Body)
				}
				if strings.Contains(rec.Body.String(), page.local) {
					t.Error("the JSON answer fell back to this instance")
				}
			})
		}
	}
}

func TestRemoteChangesRefuseAnIncompleteAnswer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		page  string
		api   string
		body  string
		local string
	}{
		{name: "changes null", page: "/changes", api: "/api/changes", body: `null`, local: localCandidatePeer},
		{name: "changes empty object", page: "/changes", api: "/api/changes", body: `{}`, local: localCandidatePeer},
		{name: "changes unrelated object", page: "/changes", api: "/api/changes", body: `{"protocols":[],"sessionCounters":{}}`, local: localCandidatePeer},
		{name: "changes without the hashes", page: "/changes", api: "/api/changes", local: localCandidatePeer, body: `{"ownership":"owned","pending":false,"pendingSecs":0,` +
			`"liveSessions":[],"regressed":[],"renderErr":"","inSync":true,"check":{"OK":true},` +
			`"warnings":[],"wouldRemove":[],"peerCount":0,"setCount":0,"policyCount":0,"candidateHash":"` + remoteCandidateHash + `"}`},
		{name: "changes with a null fact", page: "/changes", api: "/api/changes", local: localCandidatePeer, body: strings.Replace(
			completeChangesBody(), `"inSync":true`, `"inSync":null`, 1)},
		{name: "changes with a null check", page: "/changes", api: "/api/changes", local: localCandidatePeer, body: strings.Replace(
			completeChangesBody(), `"check":{"OK":true}`, `"check":null`, 1)},
		{name: "changes with a null session", page: "/changes", api: "/api/changes", local: localCandidatePeer, body: strings.Replace(
			completeChangesBody(), `"wouldRemove":[]`, `"wouldRemove":[null]`, 1)},
		{name: "history null", page: "/changes/history", api: "/api/changes/history", body: `null`, local: localOnlyVersion},
		{name: "history empty object", page: "/changes/history", api: "/api/changes/history", body: `{}`, local: localOnlyVersion},
		{name: "history without the total", page: "/changes/history", api: "/api/changes/history", body: `{"versions":[]}`, local: localOnlyVersion},
		{name: "history with a null total", page: "/changes/history", api: "/api/changes/history", body: `{"versions":[],"total":null}`, local: localOnlyVersion},
		{name: "history with a null row", page: "/changes/history", api: "/api/changes/history", body: `{"versions":[null],"total":1}`, local: localOnlyVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCentralApplyEnv(t, answeringApplyTarget(t, tc.api, tc.body).URL)

			body := env.do(t, http.MethodGet, tc.page).Body.String()
			if !strings.Contains(body, "returned invalid") {
				t.Errorf("the page accepted an incomplete answer: %s", body)
			}
			if strings.Contains(body, tc.local) {
				t.Errorf("the page fell back to this instance: it shows %q", tc.local)
			}

			rec := env.do(t, http.MethodGet, tc.api)
			answer := rec.Body.String()
			if rec.Code != http.StatusBadGateway || !strings.Contains(answer, "returned invalid") {
				t.Errorf("the JSON read answers %d with %s", rec.Code, answer)
			}
			if strings.Contains(answer, "cannot unmarshal") || strings.Contains(answer, tc.local) {
				t.Errorf("the JSON answer quotes the decoder or this instance's row: %s", answer)
			}
		})
	}
}

func TestRemoteChangesPayloadTellsNullFactsFromFalse(t *testing.T) {
	const invalidAnswer = "Could not read the remote change state: the remote Birdy returned invalid change state"
	nullFacts := strings.NewReplacer(
		`"pending":false`, `"pending":null`,
		`"pendingSecs":0`, `"pendingSecs":null`,
		`"inSync":true`, `"inSync":null`,
		`"peerCount":0`, `"peerCount":null`,
	).Replace(completeChangesBody())

	t.Run("null facts are refused", func(t *testing.T) {
		env := newCentralApplyEnv(t, answeringApplyTarget(t, "/api/changes", nullFacts).URL)
		page := remoteSelectedAPI(t, env.env, "/changes", env.instance)
		api := remoteSelectedAPI(t, env.env, "/api/changes", env.instance)
		if !strings.Contains(page.Body.String(), invalidAnswer) {
			t.Errorf("the page accepted a null fact: %s", page.Body)
		}
		if api.Code != http.StatusBadGateway || !strings.Contains(api.Body.String(), invalidAnswer) {
			t.Errorf("the JSON read answers %d with %s", api.Code, api.Body)
		}
	})

	t.Run("false facts render", func(t *testing.T) {
		env := newCentralApplyEnv(t, answeringApplyTarget(t, "/api/changes", completeChangesBody()).URL)
		page := remoteSelectedAPI(t, env.env, "/changes", env.instance)
		api := remoteSelectedAPI(t, env.env, "/api/changes", env.instance)
		if page.Code != http.StatusOK || api.Code != http.StatusOK {
			t.Fatalf("the page answers %d and the JSON read %d", page.Code, api.Code)
		}
		for _, answer := range []*httptest.ResponseRecorder{page, api} {
			if strings.Contains(answer.Body.String(), invalidAnswer) {
				t.Error("a false fact was reported as a failure")
			}
		}
		if !strings.Contains(page.Body.String(), "In sync") || !strings.Contains(api.Body.String(), `"inSync":true`) {
			t.Error("the valid answer does not carry the target's state")
		}
	})
}

func TestRemoteChangesPageKeepsStatusWithoutWrites(t *testing.T) {
	env := newCentralApplyEnv(t, newRemoteFederationTarget(t).URL)
	fresh := env.env.do(t, http.MethodGet, "/changes", nil).Body.String()
	for _, want := range []string{`action="/apply"`, localCandidatePeer, `id="candidate-config"`} {
		if !strings.Contains(fresh, want) {
			t.Errorf("the local changes page lost %q before an apply", want)
		}
	}

	if rec := env.env.do(t, http.MethodPost, "/apply", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("apply: %d %s", rec.Code, rec.Body)
	}

	remote := env.do(t, http.MethodGet, "/changes").Body.String()
	for _, want := range []string{
		"remote danger finding", "remote_orphan_a", "remote_orphan_b", "1 established",
		"Applied, waiting for you to confirm", `data-secs="47"`, "regressed since you applied",
		"diverges", remoteCandidateHash[:12], remoteRunningHash[:12],
		"1 peers, 2 prefix sets, 3 policies", "passed",
	} {
		if !strings.Contains(remote, want) {
			t.Errorf("the remote page does not show %q from the target", want)
		}
	}
	for _, forbidden := range []string{
		`action="/apply"`, `action="/apply/confirm"`, `action="/apply/rollback"`,
		`data-post="/apply/adopt"`, `href="/export/config"`, `href="/peers/new"`,
		`data-tab="config"`, `data-tab="diff"`, `id="candidate-config"`, `id="copy-config"`,
	} {
		if strings.Contains(remote, forbidden) {
			t.Errorf("the remote page carries the write or candidate affordance %q", forbidden)
		}
	}
	if got := strings.Count(remote, `href="/changes/history"`); got != 1 {
		t.Errorf("the remote changes page links to the history %d times, want exactly 1", got)
	}

	local := env.env.do(t, http.MethodGet, "/changes", nil).Body.String()
	for _, want := range []string{
		`action="/apply/confirm"`, `action="/apply/rollback"`,
		`data-tab="config"`, `data-tab="diff"`, `id="candidate-config"`, `id="copy-config"`,
		`href="/export/config"`, `href="/peers/new"`, localCandidatePeer,
	} {
		if !strings.Contains(local, want) {
			t.Errorf("the local changes page lost %q", want)
		}
	}
	if strings.Contains(local, `data-remote="true"`) {
		t.Error("the local changes page claims to be a remote view")
	}

	foreignBody := strings.NewReplacer(
		`"ownership":"edited"`, `"ownership":"foreign"`,
		`"pending":true`, `"pending":false`,
	).Replace(remoteChangesBody())
	remoteForeign := newCentralApplyEnv(t, answeringApplyTarget(t, "/api/changes", foreignBody).URL)
	if body := remoteForeign.do(t, http.MethodGet, "/changes").Body.String(); !strings.Contains(body, "birdy has not adopted this router") || !strings.Contains(body, "Adopting is a local action") || strings.Contains(body, `data-post="/apply/adopt"`) {
		t.Error("the remote page does not explain the target's unadopted config, or offers to adopt it")
	}

	foreign := newCentralApplyEnv(t, newRemoteFederationTarget(t).URL)
	if err := os.WriteFile(foreign.env.confPath, []byte("# hand-written\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if body := foreign.env.do(t, http.MethodGet, "/changes", nil).Body.String(); !strings.Contains(body, `data-post="/apply/adopt"`) {
		t.Error("the local page lost the adopt control for a foreign config")
	}
}

func TestRemoteChangesNeverCarryTheCandidate(t *testing.T) {
	env := newCentralApplyEnv(t, newRemoteFederationTarget(t).URL)

	local := env.send(t, http.MethodGet, "/changes", 0).Body.String()
	if !strings.Contains(local, localCandidatePeer) || !strings.Contains(local, `id="candidate-config"`) {
		t.Fatal("the local page does not render this instance's candidate config, so the check below would prove nothing")
	}
	if strings.Contains(local, localCandidateSecret) {
		t.Error("the local candidate config prints the session password")
	}

	for _, answer := range []struct{ name, path string }{
		{"page", "/changes"},
		{"API", "/api/changes"},
	} {
		body := env.do(t, http.MethodGet, answer.path).Body.String()
		for _, secret := range []string{localCandidatePeer, localCandidateSecret} {
			if strings.Contains(body, secret) {
				t.Errorf("the remote %s carries %q, which belongs to this instance's candidate", answer.name, secret)
			}
		}
		if strings.Contains(body, `"Candidate"`) {
			t.Errorf("the remote %s carries the candidate field", answer.name)
		}
	}
}

func TestRemoteHistoryRowsAreNotLinks(t *testing.T) {
	env := newCentralApplyEnv(t, newRemoteFederationTarget(t).URL)

	remote := env.do(t, http.MethodGet, "/changes/history").Body.String()
	for _, want := range []string{"remote apply one", "remote apply two", "confirmed", "reverted"} {
		if !strings.Contains(remote, want) {
			t.Errorf("the remote history page does not show %q from the target", want)
		}
	}
	for _, forbidden := range []string{`data-href="/changes/history/`, `href="/changes/history/`, "Open one to see it"} {
		if strings.Contains(remote, forbidden) {
			t.Errorf("the remote history page carries %q, which opens a version it cannot read", forbidden)
		}
	}
	if strings.Contains(remote, localOnlyVersion) {
		t.Error("the remote history page fell back to this instance's versions")
	}

	local := env.send(t, http.MethodGet, "/changes/history", 0).Body.String()
	if !strings.Contains(local, `data-href="/changes/history/`) || !strings.Contains(local, localOnlyVersion) {
		t.Error("the local history page lost its row link or its own version")
	}

	w := env.do(t, http.MethodGet, "/changes/history/3")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), remoteUnavailable) {
		t.Errorf("a remote request for the version viewer answers %d, want 403 %q", w.Code, remoteUnavailable)
	}
}

// A token read answers with this instance's own apply state, never with the
// selected target's, and it carries only the metadata a federation compares: the
// raw diagnostics and the version's message stay where they were written.
func TestInstanceTokenReadsTheLocalApplyState(t *testing.T) {
	env := newTestEnv(t, false)
	applyIdentity(t, env)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("apply-read")); err != nil {
		t.Fatal(err)
	}
	seedLocalApplyHistory(t, env)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a token read was relayed to %s", r.URL)
	}))
	defer relay.Close()
	id, err := env.store.CreateInstance("Other", relay.URL, strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	selection := &http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(id)}

	for _, tc := range []struct {
		path     string
		metadata []string
		withheld []string
	}{
		{
			path:     "/api/changes",
			metadata: []string{`"configMode":"native"`, `"name":"edge_v4"`},
			withheld: []string{"No config at this path yet"},
		},
		{
			path: "/api/changes/history",
			metadata: []string{
				`"sha256":"` + strings.Repeat("a", 64) + `"`, `"size":1024`, `"status":"confirmed"`, `"total":1`,
			},
			withheld: []string{localOnlyVersion},
		},
	} {
		rec := tokenGet(t, env, tc.path, "apply-read", "", selection)
		if rec.Code != http.StatusOK {
			t.Fatalf("token read of %s: %d %s", tc.path, rec.Code, rec.Body)
		}
		answer := rec.Body.String()
		for _, want := range tc.metadata {
			if !strings.Contains(answer, want) {
				t.Errorf("the token read of %s does not carry this router's metadata %s: %s", tc.path, want, answer)
			}
		}
		for _, hidden := range tc.withheld {
			if strings.Contains(answer, hidden) {
				t.Errorf("the token read of %s carries %q: %s", tc.path, hidden, answer)
			}
		}
	}
}

func TestRemoteApplyPagesSkipTheChangeStatusPoll(t *testing.T) {
	env := newRemoteSelectionEnv(t, newRemoteFederationTarget(t))

	for _, path := range []string{"/changes", "/changes/history"} {
		remote := env.do(t, http.MethodGet, path).Body.String()
		if !strings.Contains(remote, `data-remote="true"`) {
			t.Errorf("%s does not mark itself as a remote view", path)
		}
		local := env.send(t, http.MethodGet, path, 0).Body.String()
		if strings.Contains(local, `data-remote="true"`) {
			t.Errorf("the local %s claims to be a remote view", path)
		}
	}

	src, err := staticFS.ReadFile("static/ui.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(src)
	marker := strings.Index(script, `getAttribute("data-remote")`)
	fetch := strings.Index(script, `fetch("/api/changes/status"`)
	if marker < 0 || fetch < 0 || marker > fetch {
		t.Fatal("ui.js polls the change status without asking whether the page is a remote view")
	}
	if guard := script[marker:fetch]; !strings.Contains(guard, "changesIndicator") || !strings.Contains(guard, "!remoteView") {
		t.Errorf("the change-status poll is not behind the remote check:\n%s", guard)
	}
}
