package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// Two blocks in one peer file, so a removal has to address one of them.
const adaptivePeerDeleteConf = `filter transit_in { accept; }

protocol bgp AS64500_KEEP {
  local as 64500;
  neighbor 192.0.2.10 as 64501;
  ipv4 {
    import filter transit_in;
    export none;
  };
}

protocol bgp AS64500_GONE {
  local as 64500;
  neighbor 192.0.2.11 as 64502;
  ipv4 {
    import filter transit_in;
    export none;
  };
}
`

// adaptivePeerDeleteKept is the peer file after removing AS64500_GONE: the blank
// line in front of it stays, because only the block's own lines are deleted.
const adaptivePeerDeleteKept = `filter transit_in { accept; }

protocol bgp AS64500_KEEP {
  local as 64500;
  neighbor 192.0.2.10 as 64501;
  ipv4 {
    import filter transit_in;
    export none;
  };
}

`

func TestAdaptivePeerDeleteStagesTheRemovalOfExactlyOneBlock(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerDeleteConf)
	adoptValidAdaptiveConfig(t, env)
	view := removalConfirmView(t, env, "AS64500_GONE")

	rec := env.do(t, "POST", "/peers/AS64500_GONE/delete", url.Values{"draftView": {view}})
	assertSeeOther(t, rec, "removal")
	if flash := flashOf(rec); !strings.Contains(flash, "Staged the removal of AS64500_GONE") ||
		!strings.Contains(flash, "draft revision 1") {
		t.Errorf("flash = %q, want the staged removal and its revision", flash)
	}

	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if change.Kind != configmap.ChangeDelete || change.Name != "AS64500_GONE" {
		t.Fatalf("staged change = %+v, want the removal of AS64500_GONE", change)
	}
	if event := newestEvent(t, env); event.Kind != store.EventModelChange ||
		event.Message != "saved pending config draft revision 1: peer AS64500_GONE removed" {
		t.Errorf("event = %+v, want the audit row of the staged removal", event)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerDeleteConf)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", adaptivePeerDeleteKept)

	page := env.do(t, "GET", "/peers", nil).Body.String()
	if row := tableRowNaming(t, page, "AS64500_GONE"); !strings.Contains(row, "pending removal") {
		t.Errorf("the row of the removed block reads %s, want the pending removal", row)
	}
	if row := tableRowNaming(t, page, "AS64500_KEEP"); strings.Contains(row, "pending removal") {
		t.Errorf("the row of the kept block claims a removal: %s", row)
	}
}

func TestAdaptivePeerDeleteRefusesAViewOlderThanTheDraft(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerDeleteConf)
	adoptValidAdaptiveConfig(t, env)
	view := removalConfirmView(t, env, "AS64500_GONE")
	assertSeeOther(t, env.do(t, "POST", "/peers/AS64500_GONE/delete", url.Values{"draftView": {view}}), "removal")
	saved := storedDraft(t, env)

	rec := env.do(t, "POST", "/peers/AS64500_GONE/delete", url.Values{"draftView": {view}})
	assertSeeOther(t, rec, "second removal")
	if flash := flashOf(rec); !strings.Contains(flash, "changed since this page was loaded") {
		t.Errorf("flash = %q, want the stale-view refusal", flash)
	}
	after := storedDraft(t, env)
	assertDraftRevision(t, after, saved.Revision)
	if change := onlyPeerChange(t, after); change.Kind != configmap.ChangeDelete || change.Name != "AS64500_GONE" {
		t.Errorf("staged change = %+v, want the first removal untouched", change)
	}
	if rec := env.do(t, "POST", "/peers/AS64500_KEEP/delete", url.Values{}); rec.Code != http.StatusBadRequest {
		t.Errorf("a form without a draft view: code=%d, want 400", rec.Code)
	}
	if rec := env.do(t, "GET", "/confirm?do=peer-delete&target=AS64500_KEEP", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a removal confirmation without a draft view: code=%d, want 400", rec.Code)
	}
}

// removalConfirmHref is the row action that opens the removal's confirmation page.
var removalConfirmHref = regexp.MustCompile(`href="(/confirm\?do=peer-delete&target=[^"]*)"`)

// removalConfirmView walks the path an operator takes: the row's removal link, then the
// confirmation page it opens, and returns the draft view that page posts.
func removalConfirmView(t *testing.T, env *testEnv, name string) string {
	t.Helper()
	row := tableRowNaming(t, env.do(t, "GET", "/peers", nil).Body.String(), name)
	href := removalConfirmHref.FindStringSubmatch(row)
	if href == nil {
		t.Fatalf("the row of %s offers no removal confirmation: %s", name, row)
	}
	page := env.do(t, "GET", href[1], nil)
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, `action="/peers/`+name+`/delete"`) ||
		!strings.Contains(body, "Stage the removal of peer "+name) {
		t.Fatalf("the confirmation of %s: code=%d body=%s", name, page.Code, body)
	}
	view := draftViewField.FindStringSubmatch(body)
	if view == nil {
		t.Fatalf("the confirmation of %s carries no draft view: %s", name, body)
	}
	return view[1]
}
