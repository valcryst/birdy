package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

// adaptiveObjectPostPaths are the object writes the Adaptive pages post to; a form
// they render carries draftView, even when it names no draft.
var adaptiveObjectPostPaths = []string{
	"/peers/new",
	"/peers/AS702_SR3_V4/delete",
	"/policies/new",
	"/policies/edge_in/edit",
	"/policies/edge_in/delete",
	"/library/prefix-sets/new",
	"/library/prefix-sets/ANNOUNCE_V4/edit",
	"/library/prefix-sets/ANNOUNCE_V4/delete",
	"/library/as-sets/new",
	"/library/as-sets/AS65000/edit",
	"/library/as-sets/AS65000/delete",
	"/library/communities/new",
	"/library/communities/COMM/edit",
	"/library/communities/COMM/delete",
	"/library/static-routes/new",
	"/library/static-routes/1/edit",
	"/library/static-routes/1/delete",
	"/rpki/new",
	"/rpki/RTR/edit",
	"/rpki/RTR/delete",
	"/bmp/new",
	"/bmp/STATION/edit",
	"/bmp/STATION/delete",
}

// adaptiveObjectEnv is the baseline these cases share: an adopted config in adaptive
// mode. None of them needs an object of its own in the files.
func adaptiveObjectEnv(t *testing.T) *testEnv {
	t.Helper()
	env, _ := newAdaptiveEnv(t)
	return env
}

func TestAdaptiveObjectPostRefusesAFormLoadedBeforeNativeMode(t *testing.T) {
	env := adaptiveObjectEnv(t)
	if err := env.store.SwitchToNativeConfigMode(); err != nil {
		t.Fatalf("switch to native config mode: %v", err)
	}
	for _, path := range adaptiveObjectPostPaths {
		for _, token := range []string{"", "1.0123456789abcdef"} {
			rec := env.do(t, "POST", path, url.Values{"draftView": {token}})
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer edits the local config files") {
				t.Errorf("%s with draftView %q: code=%d body=%s", path, token, rec.Code, rec.Body.String())
			}
		}
	}
	if _, err := env.store.GetPrefixSetByName("NATIVE_V4"); err == nil {
		t.Fatal("a refused adaptive form wrote the model")
	}
	rec := env.do(t, "POST", "/library/prefix-sets/new", url.Values{
		"name": {"NATIVE_V4"}, "family": {"ipv4"}, "entries": {"192.0.2.0/24"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("a native prefix set form: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetPrefixSetByName("NATIVE_V4"); err != nil {
		t.Fatalf("the native form did not save: %v", err)
	}
}

// postUnderModeSwitch runs a guarded POST whose mode flips to native between the
// guard and the handler: the window a form rendered in adaptive mode can fall into.
func postUnderModeSwitch(t *testing.T, env *testEnv, req *http.Request, native http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	env.srv.guardAdaptiveObjectPost(func(w http.ResponseWriter, r *http.Request) {
		if err := env.store.SwitchToNativeConfigMode(); err != nil {
			t.Fatalf("switch to native config mode: %v", err)
		}
		native(w, r)
	})(rec, req)
	return rec
}

func TestAdaptiveObjectPostRefusesAFormWhoseModeChangedAfterTheGuard(t *testing.T) {
	t.Run("object write", func(t *testing.T) {
		env := adaptiveObjectEnv(t)
		req := httptest.NewRequest("POST", "/library/prefix-sets/new", strings.NewReader(url.Values{
			"draftView": {""}, "name": {"NATIVE_V4"}, "family": {"ipv4"}, "entries": {"192.0.2.0/24"},
		}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		rec := postUnderModeSwitch(t, env, req, env.srv.handlePrefixSetSave)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer edits the local config files") {
			t.Errorf("code=%d body=%s, want the stale-form refusal", rec.Code, rec.Body.String())
		}
		if _, err := env.store.GetPrefixSetByName("NATIVE_V4"); err == nil {
			t.Fatal("the form written for the config files became a model row")
		}
	})

	t.Run("peer write", func(t *testing.T) {
		env := adaptiveObjectEnv(t)
		req := httptest.NewRequest("POST", "/peers/new", strings.NewReader(url.Values{
			"draftView": {""}, "name": {"AS702_NEW"}, "neighbor": {"10.77.3.9"}, "remoteAS": {"702"},
		}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		rec := postUnderModeSwitch(t, env, req, env.srv.handlePeerSave)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer edits the local config files") {
			t.Errorf("code=%d body=%s, want the stale-form refusal", rec.Code, rec.Body.String())
		}
		if _, err := env.store.GetPeerByName("AS702_NEW"); err != store.ErrNotFound {
			t.Fatalf("the marked peer form wrote the model: %v", err)
		}
	})

	t.Run("peer removal", func(t *testing.T) {
		env := adaptiveObjectEnv(t)
		if _, err := env.store.SavePeer(store.Peer{
			Name: "AS702_SR3_V4", Role: "upstream", NeighborIP: "10.77.3.3", RemoteASN: 702,
		}, nil, nil); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/peers/AS702_SR3_V4/delete",
			strings.NewReader(url.Values{"draftView": {""}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("name", "AS702_SR3_V4")

		rec := postUnderModeSwitch(t, env, req, env.srv.handlePeerDelete)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer edits the local config files") {
			t.Errorf("code=%d body=%s, want the stale-form refusal", rec.Code, rec.Body.String())
		}
		if _, err := env.store.GetPeerByName("AS702_SR3_V4"); err != nil {
			t.Fatalf("the marked removal deleted the model row: %v", err)
		}
	})
}

func TestAdaptivePeerEditPostRefusesAFormLoadedBeforeNativeMode(t *testing.T) {
	env := adaptiveObjectEnv(t)
	view := shownDraftView(t, env, "/peers/AS702_SR3_V4/edit")
	if err := env.store.SwitchToNativeConfigMode(); err != nil {
		t.Fatalf("switch to native config mode: %v", err)
	}
	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/edit", url.Values{
		"draftView": {view}, "neighbor": {"10.77.3.4"},
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer edits the local config files") {
		t.Errorf("code=%d body=%s, want the stale-form refusal", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetPeerByName("AS702_SR3_V4"); err != store.ErrNotFound {
		t.Errorf("the refused form wrote the model: %v", err)
	}
}

func TestAdaptiveObjectPostKeepsTheRemotePeerEditReachable(t *testing.T) {
	env := adaptiveObjectEnv(t)
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(target.Close)
	instance, err := env.store.CreateInstance("Edge 1", target.URL, "target-token")
	if err != nil {
		t.Fatal(err)
	}
	path := "/peers/AS702_SR3_V4/edit"

	marked := remoteFormPost(t, env, path, instance, url.Values{
		"draftView": {"1.0123456789abcdef"}, "neighbor": {"10.77.3.4"},
	})
	if marked.Code != http.StatusConflict || !strings.Contains(marked.Body.String(), "no longer edits the local config files") {
		t.Errorf("a marked form with a remote router selected: code=%d body=%s", marked.Code, marked.Body.String())
	}
	if got := targetCalls.Load(); got != 0 {
		t.Errorf("the marked form reached the selected router %d times", got)
	}

	// The neighbor page of a selected router posts no view of the local draft: it
	// names its target instead, and that target decides the write.
	unmarked := remoteFormPost(t, env, path, instance, url.Values{
		"instance": {strconv.FormatInt(instance, 10)}, "neighbor": {"10.77.3.4"},
	})
	if unmarked.Code != http.StatusSeeOther || targetCalls.Load() != 1 {
		t.Fatalf("an unmarked remote form: code=%d target calls=%d", unmarked.Code, targetCalls.Load())
	}
	if flash := flashOf(unmarked); !strings.Contains(flash, "Could not change the peer on Edge 1") {
		t.Errorf("flash = %q, want the answer the target gave", flash)
	}
	if peers, err := env.store.ListPeers(); err != nil || len(peers) != 0 {
		t.Errorf("the remote form wrote %d local model rows (err=%v)", len(peers), err)
	}
}
