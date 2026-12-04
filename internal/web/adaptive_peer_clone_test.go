package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerCloneCopy is the block a clone writes: the source's own statements with
// the new name and neighbor address, and the source's password left out.
const adaptivePeerCloneCopy = `protocol bgp AS702_SR3_V5 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.4 as 702;
}
`

// adaptivePeerClonedFile is the peer file once the clone is applied: the copy follows
// the source block, which stays as it stands.
const adaptivePeerClonedFile = adaptivePeerConfWithPassword + "\n" + adaptivePeerCloneCopy

func TestAdaptivePeerCloneStagesACopyOfTheBlockFromTheRowAction(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptValidAdaptiveConfig(t, env)
	if page := env.do(t, "GET", "/peers", nil).Body.String(); !strings.Contains(tableRowNaming(t, page, "AS702_SR3_V4"),
		`href="/peers/AS702_SR3_V4/clone"`) {
		t.Fatal("the row does not offer the clone")
	}

	form := env.do(t, "GET", "/peers/AS702_SR3_V4/clone", nil).Body.String()
	for _, want := range []string{
		`<form method="post" action="/peers/AS702_SR3_V4/clone">`,
		`id="name" name="name"`,
		`id="neighbor" name="neighbor"`,
		`Inherits from template <span class="mono">verizon</span>.`,
		`Declared at <span class="mono">`,
		`verizon.conf:12:1</span>`,
	} {
		if !strings.Contains(form, want) {
			t.Errorf("the clone page should contain %q", want)
		}
	}
	if strings.Contains(form, "old-secret") {
		t.Error("the clone page shows the source's password")
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/clone", url.Values{
		"name": {"AS702_SR3_V5"}, "neighbor": {"10.77.3.4"},
	})
	assertSeeOther(t, rec, "clone")
	if flash := flashOf(rec); !strings.Contains(flash, "Staged a clone of AS702_SR3_V4 as AS702_SR3_V5") ||
		!strings.Contains(flash, "draft revision 1") {
		t.Errorf("flash = %q, want the staged clone and its revision", flash)
	}

	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if change.Kind != configmap.ChangeCreate || change.Name != "AS702_SR3_V5" ||
		change.Neighbor == nil || *change.Neighbor != "10.77.3.4" {
		t.Fatalf("staged change = %+v, want the copy of AS702_SR3_V4 under 10.77.3.4", change)
	}
	if change.CloneSource == nil || *change.CloneSource != "AS702_SR3_V4" {
		t.Errorf("clone source = %v, want AS702_SR3_V4", change.CloneSource)
	}
	if change.Password != nil || change.Template != "" || len(change.Channels) != 0 {
		t.Errorf("staged change = %+v, want no statement of the source in the draft", change)
	}
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 1: peer AS702_SR3_V5 neighbor 10.77.3.4 cloned from AS702_SR3_V4" {
		t.Errorf("event = %+v, want the audit row naming the source", event)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConfWithPassword)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", adaptivePeerClonedFile)
}

func TestAdaptivePeerCloneRefusesABlockTheCopyCannotCarry(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithoutTemplate)
	adoptValidAdaptiveConfig(t, env)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/clone", url.Values{
		"name": {"AS702_SR3_V5"}, "neighbor": {"10.77.3.4"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want the form back with the refusal", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "The config updater refuses this clone") ||
		!strings.Contains(body, "the block declares from no template bgp block") {
		t.Errorf("the refused clone page lacks the updater's reason: %s", body)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (%v, %v), want no stored draft", ok, err)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConfWithoutTemplate)
}

func TestAdaptivePeerCloneRefusesAFormWithoutItsDraftView(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfWithPassword)
	adoptValidAdaptiveConfig(t, env)

	rec := env.do(t, "POST", "/peers/AS702_SR3_V4/clone", url.Values{
		"name": {"AS702_SR3_V5"}, "neighbor": {"10.77.3.4"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 for a form that names no draft view", rec.Code)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("CurrentDraft = (%v, %v), want no stored draft", ok, err)
	}
}
