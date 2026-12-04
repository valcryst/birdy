package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

func remotePeerCentral(t *testing.T, readOnly bool, targets ...http.Handler) (*testEnv, []int64) {
	t.Helper()
	central := newTestEnv(t, readOnly)
	ids := make([]int64, 0, len(targets))
	for i, target := range targets {
		srv := httptest.NewServer(target)
		t.Cleanup(srv.Close)
		id, err := central.store.CreateInstance(fmt.Sprintf("Edge %d", i+1), srv.URL, modelPeerToken)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return central, ids
}

func remoteModelPeerPage(t *testing.T, central *testEnv, instance int64, peer string) string {
	t.Helper()
	rec := remoteSelectedAPI(t, central, remoteModelPeerPath(peer), instance)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", remoteModelPeerPath(peer), rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// assertNeighborForm checks the page's own change form; the topbar's logout form
// is not what this looks for.
func assertNeighborForm(t *testing.T, page, action string, want bool) {
	t.Helper()
	if got := strings.Contains(page, `action="`+action+`"`); got != want {
		t.Errorf("the page offers the change form %q: %v, want %v", action, got, want)
	}
}

// adaptivePeerTarget declares the peer with a password, which the neighbor
// contract must not carry off the target.
func adaptivePeerTarget(t *testing.T) http.Handler {
	t.Helper()
	env := modelPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptAdaptiveConfig(t, env)
	return env.srv
}

func readOnlyPeerTarget(t *testing.T) http.Handler {
	t.Helper()
	env := modelPeerEnv(t)
	env.srv.readOnly = true
	return env.srv
}

func nativePeerTarget(t *testing.T) http.Handler {
	t.Helper()
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(modelPeerToken)); err != nil {
		t.Fatal(err)
	}
	return env.srv
}

func inheritedPeerTarget(t *testing.T) http.Handler {
	t.Helper()
	env := modelPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfInherited)
	adoptAdaptiveConfig(t, env)
	return env.srv
}

func TestRemoteModelPeerPageOffersOneAddress(t *testing.T) {
	// The central itself is read-only here: that flag covers its own BIRD, so the
	// page still offers the change aimed at the target.
	central, ids := remotePeerCentral(t, true, adaptivePeerTarget(t))

	page := remoteModelPeerPage(t, central, ids[0], "AS702_SR3_V4")
	for _, want := range []string{
		`action="/peers/AS702_SR3_V4/edit"`,
		fmt.Sprintf(`name="instance" value="%d"`, ids[0]),
		`name="neighbor"`,
		`value="10.77.3.3"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not carry %q", want)
		}
	}
	for _, secret := range []string{"old-secret", `type="password"`} {
		if strings.Contains(page, secret) {
			t.Errorf("the central page carries %q, which never leaves the target", secret)
		}
	}
}

func TestRemoteModelPeerPageExplainsWhyNoChangeIsOffered(t *testing.T) {
	cases := []struct {
		name   string
		peer   string
		want   string
		target func(*testing.T) http.Handler
	}{
		{"read-only target", "AS702_SR3_V4", "refuses changes to its config files", readOnlyPeerTarget},
		{"native target", "AS702_SR3_V4", "runs native mode", nativePeerTarget},
		{"inherited address", "AS702_SR3_V4", "will not change this peer", inheritedPeerTarget},
		{"undeclared peer", "NO_SUCH_PEER", "declare no peer with that name", adaptivePeerTarget},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			central, ids := remotePeerCentral(t, false, tc.target(t))
			page := remoteModelPeerPage(t, central, ids[0], tc.peer)
			if !strings.Contains(page, tc.want) {
				t.Errorf("the page does not name the reason the target gave: %q", tc.want)
			}
			assertNeighborForm(t, page, remoteModelPeerPath(tc.peer), false)
		})
	}
}

// TestRemoteModelPeerAsksANativeTargetForNoNeighbor: a native target holds no
// neighbor in its files that a draft could rewrite, so the page must not spend a
// request on the adaptive peer contract.
func TestRemoteModelPeerAsksANativeTargetForNoNeighbor(t *testing.T) {
	target := newTestEnv(t, true)
	if err := target.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(modelPeerToken)); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Bool
	guard := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/model/peers/") {
			asked.Store(true)
		}
		target.srv.ServeHTTP(w, r)
	})
	central, ids := remotePeerCentral(t, false, guard)

	page := remoteModelPeerPage(t, central, ids[0], "AS702_SR3_V4")
	if !strings.Contains(page, "runs native mode") {
		t.Errorf("the page does not name the native mode as the reason: %s", page)
	}
	if asked.Load() {
		t.Error("the page asked a native target for its adaptive peer")
	}
}

func TestRemotePeersPageLinksTheNeighborOnlyWhereTheTargetWouldTakeIt(t *testing.T) {
	cases := []struct {
		name       string
		centralRO  bool
		target     func(*testing.T) http.Handler
		wantLink   bool
		detailWant string
	}{
		// A read-only central still links: its own flag covers its own BIRD.
		{name: "writable adaptive target", centralRO: true, target: adaptivePeerTarget, wantLink: true,
			detailWant: "Saving stages this address"},
		{name: "read-only adaptive target", target: readOnlyPeerTarget,
			detailWant: "refuses changes to its config files"},
		{name: "native target", target: nativePeerTarget,
			detailWant: "runs native mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			central, ids := remotePeerCentral(t, tc.centralRO, tc.target(t))
			detailAction := remoteModelPeerPath("AS702_SR3_V4")

			page := remoteModelGet(t, central, "/peers", ids[0])
			link := `href="/peers/edge_v4/edit"`
			if got := strings.Contains(page, link); got != tc.wantLink {
				t.Errorf("the session list links %s: %v, want %v", link, got, tc.wantLink)
			}
			// A cell without its header would shift every row after it.
			column := `<th class="num">Neighbor</th>`
			if got := strings.Contains(page, column); got != tc.wantLink {
				t.Errorf("the session list has the neighbor column: %v, want %v", got, tc.wantLink)
			}

			detail := remoteModelPeerPage(t, central, ids[0], "AS702_SR3_V4")
			if !strings.Contains(detail, tc.detailWant) {
				t.Errorf("the neighbor page does not carry %q", tc.detailWant)
			}
			assertNeighborForm(t, detail, detailAction, tc.wantLink)
		})
	}
}

func TestRemoteModelPeerSaveIsPinnedToTheRenderedInstance(t *testing.T) {
	selected, frozen := modelPeerEnv(t), modelPeerEnv(t)
	central, ids := remotePeerCentral(t, false, selected.srv, frozen.srv)
	path := remoteModelPeerPath("AS702_SR3_V4")
	before := readAdaptiveFile(t, peerFile(selected))

	rec := remoteFormPost(t, central, path, ids[0], url.Values{
		"instance": {strconv.FormatInt(ids[1], 10)}, "neighbor": {"10.77.3.4"},
	})
	if landed := followRemoteRedirect(t, central, rec, ids[0]); !strings.Contains(landed,
		"The selected router changed while this page was open, so nothing was sent. Review it again.") {
		t.Errorf("the peers list does not show the refusal: %s", landed)
	}
	assertNoPeerDraft(t, selected, "the selected router")
	assertNoPeerDraft(t, frozen, "the router the form named")

	rec = remoteFormPost(t, central, path, ids[0], url.Values{
		"instance": {strconv.FormatInt(ids[0], 10)}, "neighbor": {"10.77.3.4"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "staged neighbor 10.77.3.4") {
		t.Fatalf("change on the selected router: %d flash=%q", rec.Code, flashOf(rec))
	}
	assertStagedNeighborDraft(t, selected, "10.77.3.4")
	assertNoPeerDraft(t, frozen, "the router the form was not rendered for")
	if got := readAdaptiveFile(t, peerFile(selected)); got != before {
		t.Error("staging a change wrote the target's config file")
	}
	assertNoLocalPeerRows(t, central)
	if event := newestEvent(t, central); event.Message !=
		"staged neighbor 10.77.3.4 for peer AS702_SR3_V4 on Edge 1 from this panel (draft revision 1)" {
		t.Errorf("central audit = %q, want the neighbor, the peer and the target", event.Message)
	}
}

func TestRemoteModelPeerFormOnLocalSelectionWritesNothing(t *testing.T) {
	target := modelPeerEnv(t)
	targetSrv := httptest.NewServer(target.srv)
	t.Cleanup(targetSrv.Close)
	central := modelPeerEnv(t)
	instanceID, err := central.store.CreateInstance("Edge 1", targetSrv.URL, modelPeerToken)
	if err != nil {
		t.Fatal(err)
	}
	before := readAdaptiveFile(t, peerFile(central))

	rec := localSelectionPost(t, central, remoteModelPeerPath("AS702_SR3_V4"), url.Values{
		"instance": {strconv.FormatInt(instanceID, 10)}, "neighbor": {"10.77.3.4"},
	})
	if landed := followRemoteRedirect(t, central, rec, 0); !strings.Contains(landed,
		"The selected router changed while this page was open, so nothing was sent. Review it again.") {
		t.Errorf("the local peers list does not show the refusal: %s", landed)
	}
	assertNoPeerDraft(t, central, "this instance")
	if got := readAdaptiveFile(t, peerFile(central)); got != before {
		t.Error("the local peer's config file changed")
	}
	assertNoPeerDraft(t, target, "the target")
}

func followRemoteRedirect(t *testing.T, env *testEnv, rec *httptest.ResponseRecorder, selected int64) string {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the refusal answered %d, want a redirect to the page to review", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, rec.Header().Get("Location"), nil)
	req.AddCookie(env.cookie)
	if selected != 0 {
		req.AddCookie(&http.Cookie{Name: instanceCookieName, Value: strconv.FormatInt(selected, 10)})
	}
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	landed := httptest.NewRecorder()
	env.srv.ServeHTTP(landed, req)
	if landed.Code != http.StatusOK {
		t.Fatalf("GET %s after the refusal: %d %s", rec.Header().Get("Location"), landed.Code, landed.Body)
	}
	return landed.Body.String()
}

// localSelectionPost posts after GET /instances/select?id=0: the selection cookie
// names instance 0, the local Birdy.
func localSelectionPost(t *testing.T, env *testEnv, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(env.cookie)
	req.AddCookie(&http.Cookie{Name: instanceCookieName, Value: "0"})
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

func TestRemoteModelPeerTargetDecidesTheWrite(t *testing.T) {
	path := remoteModelPeerPath("AS702_SR3_V4")

	t.Run("read-only central still stages on the target", func(t *testing.T) {
		target := modelPeerEnv(t)
		central, ids := remotePeerCentral(t, true, target.srv)

		rec := remoteFormPost(t, central, path, ids[0], url.Values{
			"instance": {strconv.FormatInt(ids[0], 10)}, "neighbor": {"10.77.3.4"},
		})
		if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "staged neighbor 10.77.3.4") {
			t.Fatalf("change from a read-only central: %d flash=%q", rec.Code, flashOf(rec))
		}
		assertStagedNeighborDraft(t, target, "10.77.3.4")
	})

	t.Run("read-only target refuses and is quoted", func(t *testing.T) {
		target := modelPeerEnv(t)
		target.srv.readOnly = true
		central, ids := remotePeerCentral(t, false, target.srv)

		rec := remoteFormPost(t, central, path, ids[0], url.Values{
			"instance": {strconv.FormatInt(ids[0], 10)}, "neighbor": {"10.77.3.4"},
		})
		if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "read-only mode; writes are disabled") {
			t.Fatalf("change on a read-only target: %d flash=%q, want the target's refusal", rec.Code, flashOf(rec))
		}
		assertNoPeerDraft(t, target, "the read-only target")
	})
}

func assertStagedNeighborDraft(t *testing.T, target *testEnv, neighbor string) {
	t.Helper()
	draft, ok, err := localDrafts(t, target).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a staged change", ok, err)
	}
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	change := draft.Changes.Peers[0]
	if change.Name != "AS702_SR3_V4" || change.Neighbor == nil || *change.Neighbor != neighbor {
		t.Errorf("peer change = %+v, want AS702_SR3_V4 to %s", change, neighbor)
	}
	if change.Password != nil {
		t.Error("the staged change carries a password")
	}
}

func assertNoPeerDraft(t *testing.T, target *testEnv, what string) {
	t.Helper()
	if _, ok, err := localDrafts(t, target).CurrentDraft(); err != nil || ok {
		t.Errorf("%s stored a draft, want none", what)
	}
}

func assertNoLocalPeerRows(t *testing.T, central *testEnv) {
	t.Helper()
	peers, err := central.store.ListPeers()
	if err != nil {
		t.Fatalf("list peers: %v", err)
	}
	if len(peers) != 0 {
		t.Errorf("the central stored %d model rows for a remote peer", len(peers))
	}
	if _, ok, err := localDrafts(t, central).CurrentDraft(); err != nil || ok {
		t.Error("the central stored a config draft for a remote peer")
	}
}
