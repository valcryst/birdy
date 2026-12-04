package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

const (
	apiApplyToken = "apply-api-token"
	// applySafetyTimeout is the safety timeout newTestEnv configures.
	applySafetyTimeout = 60
)

// failingBirdBinary stands in for `bird -p` refusing the candidate and quoting a
// line of it, which is what the target must mask before the output leaves.
func failingBirdBinary(t *testing.T, output string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+output+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// newApplyAPIEnv is a router that may write, with an instance token a central
// Birdy uses for the whole contract.
func newApplyAPIEnv(t *testing.T, readOnly bool) *testEnv {
	t.Helper()
	env := newTestEnv(t, readOnly)
	applyIdentity(t, env)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(apiApplyToken)); err != nil {
		t.Fatal(err)
	}
	return env
}

func tokenCommand(t *testing.T, env *testEnv, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+apiApplyToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

func fetchPreview(t *testing.T, env *testEnv) remotePreview {
	t.Helper()
	rec := tokenGet(t, env, "/api/changes/preview", apiApplyToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/changes/preview: %d %s", rec.Code, rec.Body)
	}
	var preview remotePreview
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode the preview: %v", err)
	}
	return preview
}

func auditMessages(t *testing.T, env *testEnv) []store.Event {
	t.Helper()
	events, err := env.store.ListEvents(50, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// assertMaskedSecret fails when text carries secret, which no answer of this
// instance may contain once it is bound for another panel.
func assertMaskedSecret(t *testing.T, what, text, secret string) {
	t.Helper()
	if strings.Contains(text, secret) {
		t.Errorf("%s carries a session secret", what)
	}
}

func assertCapabilities(t *testing.T, env *testEnv) {
	t.Helper()
	rec := tokenGet(t, env, "/api/capabilities", apiApplyToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/capabilities: %d %s", rec.Code, rec.Body)
	}
	var caps remoteCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if caps.ReadOnly || caps.ConfigMode != store.ConfigModeNative || caps.BirdMode != "bird2" {
		t.Errorf("capabilities = %+v, want a writable native BIRD 2 target", caps)
	}
}

// assertRedactedPreview checks the fields a preview must and must not carry.
func assertRedactedPreview(t *testing.T, env *testEnv, secrets ...string) {
	t.Helper()
	preview := fetchPreview(t, env)
	if preview.CandidateHash == "" || preview.Identical {
		t.Errorf("preview = %+v, want a candidate hash and a diff", preview)
	}
	for _, secret := range secrets {
		assertMaskedSecret(t, "the check output", preview.Check.Output, secret)
	}
	masked := map[string]bool{"password": false, "secret": false}
	for _, hunk := range preview.Hunks {
		for _, line := range hunk.Lines {
			for keyword := range masked {
				if strings.Contains(line.Text, keyword) && strings.Contains(line.Text, "********") {
					masked[keyword] = true
				}
			}
			for _, secret := range secrets {
				assertMaskedSecret(t, "a diff line", line.Text, secret)
			}
		}
	}
	for keyword, found := range masked {
		if !found {
			t.Errorf("the preview's diff does not show the masked %s line: %+v", keyword, preview.Hunks)
		}
	}
	body := tokenGet(t, env, "/api/changes/preview", apiApplyToken, "").Body.String()
	for _, secret := range secrets {
		assertMaskedSecret(t, "the preview answer", body, secret)
	}
	for _, forbidden := range []string{`"candidate"`, `"candidateLines"`, `"livePath"`, `"files"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("the preview carries %s, which stays on the target", forbidden)
		}
	}
}

// The preview is what the central reviews before it releases the hash, so it
// must carry the diff and the findings without the candidate text, the config
// paths or an unmasked secret.
func TestCapabilitiesAndPreviewStayRedacted(t *testing.T) {
	env := newApplyAPIEnv(t, false)
	const (
		secret      = "api-apply-secret"
		tcpAOSecret = "api-apply-tcp-ao"
	)
	if err := env.store.SaveSettings(store.Settings{
		RouterID: "192.0.2.1", LocalASN: nullInt(65551),
		BirdSocketPath: "/run/bird/bird.ctl", ListenAddr: "127.0.0.1:8080",
		RawConfig: "protocol bgp leaked {\n\tpassword \"" + secret + "\";\n}\n" +
			"protocol tcp_ao keyed {\n\tsecret \"" + tcpAOSecret + "\";\n}\n",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(apiApplyToken)); err != nil {
		t.Fatal(err)
	}
	env.srv.birdBinary = failingBirdBinary(t, `syntax error near "`+secret+`" and "`+tcpAOSecret+`"`)

	assertCapabilities(t, env)
	assertRedactedPreview(t, env, secret, tcpAOSecret)
	preview := fetchPreview(t, env)
	if preview.Check.OK || preview.Check.Output == "" {
		t.Fatalf("preview did not report the failed syntax check: %+v", preview.Check)
	}
	assertRemoteCheckRefusal(t, env, preview.CandidateHash, secret, tcpAOSecret)
}

func assertRemoteCheckRefusal(t *testing.T, env *testEnv, hash string, secrets ...string) {
	t.Helper()
	rec := tokenCommand(t, env, "/api/apply", federation.ApplyCommand{ExpectedHash: hash, AckRisks: true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("failed syntax check returned %d, want 409", rec.Code)
	}
	for _, secret := range secrets {
		assertMaskedSecret(t, "the apply refusal", rec.Body.String(), secret)
	}
	legacy := tokenGet(t, env, "/api/changes", apiApplyToken, "")
	if legacy.Code != http.StatusOK {
		t.Fatalf("legacy change state returned %d, want 200", legacy.Code)
	}
	for _, secret := range secrets {
		assertMaskedSecret(t, "the legacy change state", legacy.Body.String(), secret)
	}
}

// applyWithPreviewedHash applies the target's own candidate and returns the
// armed version, with the checks every successful command shares.
func applyWithPreviewedHash(t *testing.T, env *testEnv, hash string) federation.ApplyOutcome {
	t.Helper()
	rec := tokenCommand(t, env, "/api/apply", federation.ApplyCommand{
		Soft: true, AckRisks: true, ExpectedHash: hash,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply with the previewed hash: %d %s", rec.Code, rec.Body)
	}
	var outcome federation.ApplyOutcome
	if err := json.Unmarshal(rec.Body.Bytes(), &outcome); err != nil {
		t.Fatal(err)
	}
	pending, ok, err := env.store.PendingConfigVersion()
	if err != nil || !ok || outcome.PendingID != pending.ID {
		t.Fatalf("apply answered id %d, pending row %+v (ok=%v, err=%v)", outcome.PendingID, pending, ok, err)
	}
	// 60 s are armed; the truncating second may already have ticked over.
	if outcome.PendingSecs < 55 || outcome.PendingSecs > applySafetyTimeout {
		t.Errorf("pendingSecs = %d, want about %d", outcome.PendingSecs, applySafetyTimeout)
	}
	if got := strings.Join(env.fc.calls, ","); !strings.HasPrefix(got, "check,timeout") {
		t.Errorf("configure calls = %q, want them to start with check,timeout", got)
	}
	if !env.fc.lastSoft {
		t.Error("the command's soft flag did not reach the target's reconfigure")
	}
	return outcome
}

// The hash the operator previewed is the apply's precondition: a candidate that
// changed since then is refused with 409 before anything is written or armed.
func TestApplyAPIRejectsAStaleHash(t *testing.T) {
	env := newApplyAPIEnv(t, false)
	hash := fetchPreview(t, env).CandidateHash

	rec := tokenCommand(t, env, "/api/apply", federation.ApplyCommand{
		Soft: true, AckRisks: true, ExpectedHash: strings.Repeat("0", 64),
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale hash: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "changed since your preview") {
		t.Errorf("the refusal does not explain the stale hash: %s", rec.Body)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("BIRD heard of a stale apply: %v", env.fc.calls)
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Fatal("a stale apply left a pending version")
	}

	applyWithPreviewedHash(t, env, hash)

	// With an apply already armed, the next command is refused even though a
	// pending row exists: that row is the refusal, not a second success.
	env.fc.calls = nil
	rec = tokenCommand(t, env, "/api/apply", federation.ApplyCommand{
		Soft: true, AckRisks: true, ExpectedHash: hash,
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already a pending apply") {
		t.Fatalf("a second apply while one is armed: %d %s", rec.Code, rec.Body)
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("a refused second apply reached BIRD: %v", env.fc.calls)
	}

	// The target's own audit trail names the mechanism that wrote, not an empty
	// actor, because no operator is signed in on this request.
	for _, event := range auditMessages(t, env) {
		if event.Kind == store.EventConfigApply && event.Actor == "instance token" && strings.Contains(event.Message, "Config applied") {
			return
		}
	}
	t.Error("the target recorded no audited apply for the instance token")
}

// The target's read-only flag is the write boundary, and a token does not lift
// it: every command answers 403 and BIRD hears nothing.
func TestApplyAPIOnReadOnlyTargetRefusesTheToken(t *testing.T) {
	env := newApplyAPIEnv(t, true)
	rec := tokenGet(t, env, "/api/capabilities", apiApplyToken, "")
	if !strings.Contains(rec.Body.String(), `"readOnly":true`) {
		t.Fatalf("capabilities do not report the read-only target: %s", rec.Body)
	}

	for _, command := range []struct {
		path    string
		payload any
	}{
		{path: "/api/apply", payload: federation.ApplyCommand{ExpectedHash: strings.Repeat("a", 64)}},
		{path: "/api/apply/confirm", payload: federation.ApplyReference{PendingID: 1}},
		{path: "/api/apply/rollback", payload: federation.ApplyReference{PendingID: 1}},
	} {
		rec := tokenCommand(t, env, command.path, command.payload)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s on a read-only target: %d %s, want 403", command.path, rec.Code, rec.Body)
		}
	}
	if len(env.fc.calls) != 0 {
		t.Errorf("a read-only target talked to BIRD anyway: %v", env.fc.calls)
	}
	if _, ok, _ := env.store.PendingConfigVersion(); ok {
		t.Error("a refused command left a pending version")
	}
}

// The bearer exemption is per path and method: the reads are GETs, the commands
// are POSTs, and a browser header or the other method earns nothing.
func TestHostCheckExemptsOnlyTheApplyMethods(t *testing.T) {
	env := newApplyAPIEnv(t, false)
	request := func(method, path, bearer, fetchSite string) int {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Host = "birdy-sr3:8080"
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, tc := range []struct {
		name, method, path, bearer, fetchSite string
		want                                  int
	}{
		{name: "capabilities read by name", method: http.MethodGet, path: "/api/capabilities", bearer: apiApplyToken, want: http.StatusOK},
		{name: "POST to a read path", method: http.MethodPost, path: "/api/capabilities", bearer: apiApplyToken, want: http.StatusForbidden},
		{name: "GET on a command path", method: http.MethodGet, path: "/api/apply", bearer: apiApplyToken, want: http.StatusForbidden},
		{name: "a browser POST", method: http.MethodPost, path: "/api/apply", bearer: apiApplyToken, fetchSite: "same-origin", want: http.StatusForbidden},
		{name: "a machine POST reaches the handler", method: http.MethodPost, path: "/api/apply", bearer: apiApplyToken, want: http.StatusBadRequest},
		{name: "a wrong token", method: http.MethodPost, path: "/api/apply", bearer: "guess", want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := request(tc.method, tc.path, tc.bearer, tc.fetchSite); got != tc.want {
				t.Errorf("%s %s by an unlisted name: %d, want %d", tc.method, tc.path, got, tc.want)
			}
		})
	}
}

// The wrong pending id is refused under the same lock that guards the confirm,
// so a stale panel cannot confirm an apply a later one armed.
func TestApplyAPIConfirmRefusesTheWrongPendingID(t *testing.T) {
	env := newApplyAPIEnv(t, false)
	armed := applyWithPreviewedHash(t, env, fetchPreview(t, env).CandidateHash)
	env.fc.calls = nil

	rec := tokenCommand(t, env, "/api/apply/confirm", federation.ApplyReference{PendingID: armed.PendingID + 1})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "not the one this page showed") {
		t.Fatalf("confirm with a foreign pending id: %d %s", rec.Code, rec.Body)
	}
	if got := strings.Join(env.fc.calls, ","); got != "" {
		t.Errorf("a foreign pending id reached BIRD: %q", got)
	}
	if version, err := env.store.GetConfigVersion(armed.PendingID); err != nil || version.Status != store.ConfigPending {
		t.Fatalf("the armed apply changed state: %+v %v", version, err)
	}

	rec = tokenCommand(t, env, "/api/apply/confirm", federation.ApplyReference{PendingID: armed.PendingID})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	if version, err := env.store.GetConfigVersion(armed.PendingID); err != nil || version.Status != store.ConfigConfirmed {
		t.Errorf("the confirmed apply is %+v (err=%v), want confirmed", version, err)
	}
}

// applyCommandTarget is a stand-in remote router for the central side: it serves
// the three reads the changes page makes and records every command it receives.
// Two of them answer with the same candidate hash and the same pending id on
// purpose, so a test can prove a command never lands on the wrong router.
type applyCommandTarget struct {
	server    *httptest.Server
	readOnly  bool
	pendingID int64

	mu        sync.Mutex
	applies   []federation.ApplyCommand
	confirms  []int64
	rollbacks []int64
}

func newApplyCommandTarget(t *testing.T, readOnly bool, pendingID int64) *applyCommandTarget {
	t.Helper()
	target := &applyCommandTarget{readOnly: readOnly, pendingID: pendingID}
	target.server = httptest.NewServer(http.HandlerFunc(target.serve))
	t.Cleanup(target.server.Close)
	return target
}

func (t *applyCommandTarget) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+remoteTargetToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/changes":
		fmt.Fprint(w, remoteChangesBody())
	case r.Method == http.MethodGet && r.URL.Path == "/api/capabilities":
		pending := "null"
		if t.pendingID != 0 {
			pending = fmt.Sprintf(`{"id":%d,"secs":47,"message":"Applied on the stand-in target"}`, t.pendingID)
		}
		fmt.Fprintf(w, `{"version":"0.8.0-dev","birdMode":"bird3","readOnly":%t,"configMode":"adaptive","pendingApply":%s}`,
			t.readOnly, pending)
	case r.Method == http.MethodGet && r.URL.Path == "/api/changes/preview":
		fmt.Fprint(w, standInPreviewBody())
	case r.Method == http.MethodPost && r.URL.Path == "/api/apply":
		var command federation.ApplyCommand
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil {
			http.Error(w, "bad command", http.StatusBadRequest)
			return
		}
		t.mu.Lock()
		t.applies = append(t.applies, command)
		t.mu.Unlock()
		fmt.Fprintf(w, `{"pendingId":%d,"pendingSecs":47,"message":"Applied on the stand-in target."}`, t.pendingID)
	case r.Method == http.MethodPost && r.URL.Path == "/api/apply/confirm":
		t.recordPendingID(w, r, &t.confirms)
		fmt.Fprint(w, `{"message":"Confirmed on the stand-in target."}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/apply/rollback":
		t.recordPendingID(w, r, &t.rollbacks)
		fmt.Fprint(w, `{"message":"Rolled back on the stand-in target."}`)
	default:
		http.NotFound(w, r)
	}
}

// standInPreviewBody is a complete redacted preview with a danger finding, so the
// page has to render the ackRisks checkbox.
func standInPreviewBody() string {
	return `{"configMode":"adaptive","ownership":"edited","inSync":false,"renderErr":"","draftErrs":[],` +
		`"candidateHash":"` + remoteCandidateHash + `","runningHash":"` + remoteRunningHash + `",` +
		`"added":1,"removed":1,"identical":false,` +
		`"hunks":[{"OldStart":1,"OldCount":1,"NewStart":1,"NewCount":1,"Lines":[` +
		`{"Op":45,"Text":"-neighbor 192.0.2.9;"},{"Op":43,"Text":"+neighbor 10.77.3.4;"}]}],` +
		`"check":{"OK":true,"Output":"","Skipped":""},` +
		`"warnings":[{"Severity":"danger","Peer":"remote_v4","Message":"remote danger finding"}],` +
		`"wouldRemove":[]}`
}

func (t *applyCommandTarget) recordPendingID(w http.ResponseWriter, r *http.Request, into *[]int64) {
	var reference federation.ApplyReference
	if err := json.NewDecoder(r.Body).Decode(&reference); err != nil {
		http.Error(w, "bad command", http.StatusBadRequest)
		return
	}
	t.mu.Lock()
	*into = append(*into, reference.PendingID)
	t.mu.Unlock()
}

func (t *applyCommandTarget) recorded() (applies []federation.ApplyCommand, confirms, rollbacks []int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]federation.ApplyCommand(nil), t.applies...),
		append([]int64(nil), t.confirms...), append([]int64(nil), t.rollbacks...)
}

func newCentralWithTargets(t *testing.T, readOnly bool, targets ...*applyCommandTarget) (*testEnv, []int64) {
	t.Helper()
	env := newTestEnv(t, readOnly)
	applyIdentity(t, env)
	ids := make([]int64, 0, len(targets))
	for i, target := range targets {
		id, err := env.store.CreateInstance(fmt.Sprintf("Router %d", i+1), target.server.URL, remoteTargetToken)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return env, ids
}

func remoteFormPost(t *testing.T, env *testEnv, path string, selected int64, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(env.cookie)
	if selected != 0 {
		req.AddCookie(&http.Cookie{Name: instanceCookieName, Value: strconv.FormatInt(selected, 10)})
	}
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

// assertRemoteWriteForm checks the controls the page rendered for one router.
func assertRemoteWriteForm(t *testing.T, page string, selected int64) {
	t.Helper()
	for _, want := range []string{
		`action="/changes/remote/apply"`,
		fmt.Sprintf(`name="instance" value="%d"`, selected),
		fmt.Sprintf(`name="expectedHash" value="%s"`, remoteCandidateHash),
		`name="ackRisks" required`,
		`action="/changes/remote/confirm"`,
		`name="pendingId" value="17"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page rendered for the selected router does not carry %q", want)
		}
	}
}

func assertNoCommands(t *testing.T, targets ...*applyCommandTarget) {
	t.Helper()
	for _, target := range targets {
		applies, confirms, rollbacks := target.recorded()
		if len(applies)+len(confirms)+len(rollbacks) != 0 {
			t.Errorf("a router received commands it was not selected for: %d applies, %v confirms, %v rollbacks",
				len(applies), confirms, rollbacks)
		}
	}
}

func assertCentralAudit(t *testing.T, env *testEnv, want string) {
	t.Helper()
	for _, event := range auditMessages(t, env) {
		if strings.Contains(event.Message, want) {
			return
		}
	}
	t.Errorf("the central timeline does not record %q", want)
}

// A remote apply is pinned to the router the page was rendered for: a form that
// names another router is refused before anything is sent, and the form that
// matches the selection never reaches the frozen one, even though both targets
// answer with the same hash and the same pending id.
func TestRemoteApplyPinsTheRenderedInstance(t *testing.T) {
	first := newApplyCommandTarget(t, false, 17)
	second := newApplyCommandTarget(t, false, 17)
	env, ids := newCentralWithTargets(t, false, first, second)
	selected, frozen := ids[0], ids[1]
	assertRemoteWriteForm(t, remoteSelectedAPI(t, env, "/changes", selected).Body.String(), selected)

	rec := remoteFormPost(t, env, "/changes/remote/apply", selected, url.Values{
		"instance": {strconv.FormatInt(frozen, 10)}, "expectedHash": {remoteCandidateHash},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "selected router changed") {
		t.Fatalf("apply pinned to the frozen router: %d flash=%q", rec.Code, flashOf(rec))
	}
	assertNoCommands(t, first, second)

	rec = remoteFormPost(t, env, "/changes/remote/apply", selected, url.Values{
		"instance": {strconv.FormatInt(selected, 10)}, "expectedHash": {remoteCandidateHash},
		"soft": {"on"}, "ackRisks": {"on"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "Applied on the stand-in target.") {
		t.Fatalf("apply on the selected router: %d flash=%q", rec.Code, flashOf(rec))
	}
	applies, _, _ := first.recorded()
	if len(applies) != 1 {
		t.Fatalf("the selected router received %d applies, want 1", len(applies))
	}
	if applies[0].ExpectedHash != remoteCandidateHash || !applies[0].Soft || !applies[0].AckRisks {
		t.Errorf("the target received %+v, want the previewed hash and both flags", applies[0])
	}
	if applies, _, _ := second.recorded(); len(applies) != 0 {
		t.Error("the frozen router received an apply with the same hash and pending id")
	}
	assertCentralAudit(t, env, "Applied the config on Router 1 from this panel (version 17)")
}

// Confirming is pinned the same way and carries the pending id the page showed.
func TestRemoteConfirmPinsTheRenderedInstance(t *testing.T) {
	first := newApplyCommandTarget(t, false, 17)
	second := newApplyCommandTarget(t, false, 17)
	env, ids := newCentralWithTargets(t, false, first, second)
	selected, frozen := ids[0], ids[1]

	rec := remoteFormPost(t, env, "/changes/remote/confirm", selected, url.Values{
		"instance": {strconv.FormatInt(frozen, 10)}, "pendingId": {"17"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm pinned to the frozen router: %d", rec.Code)
	}
	assertNoCommands(t, first, second)

	rec = remoteFormPost(t, env, "/changes/remote/confirm", selected, url.Values{
		"instance": {strconv.FormatInt(selected, 10)}, "pendingId": {"17"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "Confirmed on the stand-in target.") {
		t.Fatalf("confirm on the selected router: %d flash=%q", rec.Code, flashOf(rec))
	}
	if _, confirms, _ := first.recorded(); len(confirms) != 1 || confirms[0] != 17 {
		t.Errorf("the selected router received confirms %v, want [17]", confirms)
	}
	assertCentralAudit(t, env, "Confirmed the apply on Router 1 from this panel (version 17)")
}

// This instance's --read-only bounds its own BIRD, not the routers it manages;
// the target decides with its own flag.
func TestRemoteApplyIgnoresTheCentralReadOnlyMode(t *testing.T) {
	target := newApplyCommandTarget(t, false, 17)
	env, ids := newCentralWithTargets(t, true, target)

	rec := remoteFormPost(t, env, "/changes/remote/apply", ids[0], url.Values{
		"instance": {strconv.FormatInt(ids[0], 10)}, "expectedHash": {remoteCandidateHash},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "Applied on the stand-in target.") {
		t.Fatalf("apply from a read-only central: %d flash=%q", rec.Code, flashOf(rec))
	}
	if applies, _, _ := target.recorded(); len(applies) != 1 {
		t.Errorf("the target received %d applies, want 1", len(applies))
	}

	// Its own write route stays closed.
	if rec := env.do(t, http.MethodPost, "/apply", nil); rec.Code != http.StatusForbidden {
		t.Errorf("the local apply route in read-only mode: %d, want 403", rec.Code)
	}
}
