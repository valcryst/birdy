package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

const modelPeerToken = "model-peer-secret"

func modelPeerEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(modelPeerToken)); err != nil {
		t.Fatal(err)
	}
	return env
}

func modelPeerCall(t *testing.T, env *testEnv, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "birdy-sr3:8080"
	req.Header.Set("Authorization", "Bearer "+modelPeerToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

func decodePeerContractAnswer[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var answer T
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode the peer contract answer %q: %v", rec.Body.String(), err)
	}
	return answer
}

func TestModelPeerReadsTheNeighborWithoutSecrets(t *testing.T) {
	env := modelPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptAdaptiveConfig(t, env)

	rec := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("read: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "old-secret") {
		t.Error("the peer contract echoed the session password")
	}
	answer := decodePeerContractAnswer[federation.ModelPeer](t, rec)
	want := federation.ModelPeer{Name: "AS702_SR3_V4", Neighbor: "10.77.3.3", Editable: true}
	if answer != want {
		t.Errorf("peer = %+v, want %+v", answer, want)
	}

	// The wire carries these three fields and nothing else, so a password, a draft
	// payload or a diagnostic cannot ride along unnoticed.
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode the answer envelope: %v", err)
	}
	if keys := slices.Sorted(maps.Keys(envelope)); !slices.Equal(keys, []string{"editable", "name", "neighbor"}) {
		t.Errorf("the answer carries %v, want exactly the three contract fields", keys)
	}
}

func TestModelPeerSaveStagesTheNeighborDraft(t *testing.T) {
	env := modelPeerEnv(t)
	path := peerFile(env)
	before := readAdaptiveFile(t, path)
	baseline, err := AdaptiveConfigBaseline("/", filepath.Dir(env.confPath), env.confPath)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}

	rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("change: code=%d body=%s", rec.Code, rec.Body.String())
	}
	want := federation.ModelPeerSaved{Name: "AS702_SR3_V4", Neighbor: "10.77.3.4", Revision: 1}
	if answer := decodePeerContractAnswer[federation.ModelPeerSaved](t, rec); answer != want {
		t.Errorf("answer = %+v, want %+v", answer, want)
	}

	draft, ok, err := localDrafts(t, env).CurrentDraft()
	if err != nil || !ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want a stored draft", ok, err)
	}
	if draft.Revision != 1 || !draft.Pending() || draft.BaseHash != baseline.LogicalHash {
		t.Errorf("draft = revision %d, pending %v, base %q; want revision 1 pending on %q",
			draft.Revision, draft.Pending(), draft.BaseHash, baseline.LogicalHash)
	}
	if len(draft.Changes.Peers) != 1 {
		t.Fatalf("draft changes = %+v, want one peer change", draft.Changes)
	}
	change := draft.Changes.Peers[0]
	if change.Name != "AS702_SR3_V4" || change.Kind != configmap.ChangeUpdate ||
		change.Neighbor == nil || *change.Neighbor != "10.77.3.4" {
		t.Errorf("peer change = %+v, want an update of AS702_SR3_V4 to 10.77.3.4", change)
	}
	if change.Password != nil || change.Template != "" {
		t.Errorf("peer change = %+v, want no password and no template", change)
	}

	if got := readAdaptiveFile(t, path); got != before {
		t.Error("staging a change wrote a config file")
	}
	peers, err := env.store.ListPeers()
	if err != nil {
		t.Fatalf("list peers: %v", err)
	}
	if len(peers) != 0 {
		t.Errorf("staging a change wrote %d model rows, want none", len(peers))
	}
	event := newestEvent(t, env)
	if event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4 neighbor 10.77.3.4" {
		t.Errorf("audit message = %q, want the peer, the address and the revision", event.Message)
	}
	if event.Actor != "instance token" {
		t.Errorf("audit actor = %q, want the mechanism that sent the change", event.Actor)
	}
}

func TestModelPeerSaveRefusesABodyThatIsNotOneAddress(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown field", `{"neighbor":"10.77.3.4","password":"md5-secret"}`, modelPeerBodyMessage},
		{"two objects", `{"neighbor":"10.77.3.4"}{"neighbor":"10.77.3.5"}`, modelPeerBodyMessage},
		{"over the cap", `{"neighbor":"` + strings.Repeat("a", maxModelPeerBodyBytes) + `"}`, modelPeerBodyMessage},
		{"not an address", `{"neighbor":"10.77.3.400"}`, modelPeerNeighborMessage},
		{"no field", `{}`, modelPeerNeighborMessage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := modelPeerEnv(t)
			rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", c.body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
				t.Fatalf("change: code=%d body=%s, want 400 %q", rec.Code, rec.Body.String(), c.want)
			}
			if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
				t.Errorf("CurrentDraft = (_, %v, %v), want no draft for a refused body", ok, err)
			}
		})
	}
}

func TestModelPeerRefusesWhatItCannotChange(t *testing.T) {
	t.Run("read-only target", func(t *testing.T) {
		env := modelPeerEnv(t)
		// Set after the fixture: adoption is a local admin step, not a write this
		// contract serves.
		env.srv.readOnly = true

		read := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if read.Code != http.StatusOK {
			t.Fatalf("read: code=%d body=%s", read.Code, read.Body.String())
		}
		want := federation.ModelPeer{Name: "AS702_SR3_V4", Neighbor: "10.77.3.3", Editable: false}
		if answer := decodePeerContractAnswer[federation.ModelPeer](t, read); answer != want {
			t.Errorf("peer = %+v, want a readable but uneditable %+v", answer, want)
		}

		rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), readOnlyRefusal) {
			t.Fatalf("change: code=%d body=%s, want 403 %q", rec.Code, rec.Body.String(), readOnlyRefusal)
		}
		if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
			t.Errorf("CurrentDraft = (_, %v, %v), want no draft on a read-only target", ok, err)
		}
	})

	t.Run("absent", func(t *testing.T) {
		env := modelPeerEnv(t)
		rec := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/NO_SUCH_PEER", "")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), modelPeerMissingMessage) {
			t.Errorf("read: code=%d body=%s, want 404", rec.Code, rec.Body.String())
		}
		rec = modelPeerCall(t, env, http.MethodPut, "/api/model/peers/NO_SUCH_PEER", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), modelPeerMissingMessage) {
			t.Errorf("change: code=%d body=%s, want 404", rec.Code, rec.Body.String())
		}
	})

	t.Run("ambiguous", func(t *testing.T) {
		env := modelPeerEnv(t)
		writeAdaptiveFile(t, peerFile(env), `protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.3 as 702;
}

protocol bgp AS702_SR3_V4 {
  neighbor 10.77.3.5 as 702;
}
`)
		adoptAdaptiveConfig(t, env)
		rec := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), modelPeerAmbiguousMessage) {
			t.Errorf("read: code=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
		rec = modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), modelPeerAmbiguousMessage) {
			t.Errorf("change: code=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
	})

	t.Run("inherited", func(t *testing.T) {
		env := modelPeerEnv(t)
		writeAdaptiveFile(t, peerFile(env), adaptivePeerConfInherited)
		adoptAdaptiveConfig(t, env)
		read := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if read.Code != http.StatusOK {
			t.Fatalf("read: code=%d body=%s", read.Code, read.Body.String())
		}
		want := federation.ModelPeer{Name: "AS702_SR3_V4", Neighbor: "", Editable: false}
		if answer := decodePeerContractAnswer[federation.ModelPeer](t, read); answer != want {
			t.Errorf("peer = %+v, want no own address in %+v", answer, want)
		}
		rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), modelPeerInheritedMessage) {
			t.Errorf("change: code=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
		if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
			t.Errorf("CurrentDraft = (_, %v, %v), want no draft for an inherited address", ok, err)
		}
	})

	t.Run("files edited outside birdy", func(t *testing.T) {
		env := modelPeerEnv(t)
		// The fixture starts without a baseline; adopting first makes the hand edit
		// below an edit of the files birdy read, not a first read of unknown files.
		adoptAdaptiveConfig(t, env)
		path := peerFile(env)
		edited := readAdaptiveFile(t, path) + "\n# edited outside birdy\n"
		writeAdaptiveFile(t, path, edited)
		rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("change: code=%d body=%s", rec.Code, rec.Body.String())
		}
		want := federation.ModelPeerSaved{Name: "AS702_SR3_V4", Neighbor: "10.77.3.4", Revision: 1}
		if answer := decodePeerContractAnswer[federation.ModelPeerSaved](t, rec); answer != want {
			t.Errorf("answer = %+v, want %+v", answer, want)
		}
		draft, ok, err := localDrafts(t, env).CurrentDraft()
		if err != nil || !ok || !draft.Pending() {
			t.Fatalf("CurrentDraft = (_, %v, %v), want the staged draft", ok, err)
		}
		if base := adoptedLogicalHash(t, env); draft.BaseHash != base {
			t.Errorf("base hash = %q, want the digest of the edited files %q", draft.BaseHash, base)
		}
		if got := readAdaptiveFile(t, path); got != edited {
			t.Error("the model peer change wrote the edited file")
		}
	})

	// A config birdy never recorded a baseline for is still the state the contract
	// edits: the peer opens, and the save binds its draft to the files just read.
	t.Run("files without a recorded baseline", func(t *testing.T) {
		env := modelPeerEnv(t)
		read := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if read.Code != http.StatusOK {
			t.Fatalf("read: code=%d body=%s", read.Code, read.Body.String())
		}
		want := federation.ModelPeer{Name: "AS702_SR3_V4", Neighbor: "10.77.3.3", Editable: true}
		if answer := decodePeerContractAnswer[federation.ModelPeer](t, read); answer != want {
			t.Errorf("peer = %+v, want the editable peer %+v", answer, want)
		}
		source, err := env.srv.readAdaptiveConfig()
		if err != nil {
			t.Fatalf("read the config files: %v", err)
		}

		rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("change: code=%d body=%s", rec.Code, rec.Body.String())
		}
		draft, ok, err := localDrafts(t, env).CurrentDraft()
		if err != nil || !ok || !draft.Pending() {
			t.Fatalf("CurrentDraft = (_, %v, %v), want the staged draft", ok, err)
		}
		if draft.BaseHash != source.current.LogicalHash {
			t.Errorf("base hash = %q, want the digest of the files as they stand %q",
				draft.BaseHash, source.current.LogicalHash)
		}
	})

	t.Run("draft written against other files", func(t *testing.T) {
		env := modelPeerEnv(t)
		drafts := localDrafts(t, env)
		routerID := "10.99.0.2"
		if _, err := drafts.SaveDraft(configmap.Draft{RouterID: &routerID}, strings.Repeat("a", 64)); err != nil {
			t.Fatalf("SaveDraft: %v", err)
		}
		read := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if read.Code != http.StatusOK {
			t.Fatalf("read: code=%d body=%s", read.Code, read.Body.String())
		}
		want := federation.ModelPeer{Name: "AS702_SR3_V4", Neighbor: "10.77.3.3", Editable: false}
		if answer := decodePeerContractAnswer[federation.ModelPeer](t, read); answer != want {
			t.Errorf("peer = %+v, want the stale draft to leave it uneditable in %+v", answer, want)
		}
		rec := modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "other config files") {
			t.Errorf("change: code=%d body=%s, want 409 with the base hash refusal", rec.Code, rec.Body.String())
		}
		draft, ok, err := drafts.CurrentDraft()
		if err != nil || !ok {
			t.Fatalf("CurrentDraft = (_, %v, %v), want the pending draft untouched", ok, err)
		}
		if draft.Revision != 1 || len(draft.Changes.Peers) != 0 {
			t.Errorf("stored draft = revision %d with %d peer changes, want it untouched",
				draft.Revision, len(draft.Changes.Peers))
		}
	})

	t.Run("native mode", func(t *testing.T) {
		env := newTestEnv(t, false)
		if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(modelPeerToken)); err != nil {
			t.Fatal(err)
		}
		rec := modelPeerCall(t, env, http.MethodGet, "/api/model/peers/AS702_SR3_V4", "")
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), modelPeerNativeMessage) {
			t.Errorf("read: code=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
		rec = modelPeerCall(t, env, http.MethodPut, "/api/model/peers/AS702_SR3_V4", `{"neighbor":"10.77.3.4"}`)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), modelPeerNativeMessage) {
			t.Errorf("change: code=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
	})
}
