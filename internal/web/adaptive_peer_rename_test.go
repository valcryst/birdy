package web

import (
	"net/url"
	"strings"
	"testing"
)

// A second block the config already declares, so a rename onto it is refused
// instead of writing a duplicate name.
const adaptivePeerConfTwoPeers = `template bgp transit {
  local as 65547;
}

protocol bgp EDGE_A from transit {
  neighbor 10.77.3.3 as 702;
}

protocol bgp EDGE_B from transit {
  neighbor 10.77.3.4 as 703;
}
`

func TestAdaptivePeerFormOffersTheNameAsAField(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `<input type="text" id="name" name="name" class="mono" value="AS702_SR3_V4"`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}
}

func TestAdaptivePeerRenameRewritesTheHeadAndShowsTheStagedName(t *testing.T) {
	env := localPeerEnv(t)

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"name":     {"VERIZON_V4"},
		"neighbor": {"10.77.3.3"},
	})
	assertSeeOther(t, rec, "rename")
	draft := storedDraft(t, env)
	change := onlyPeerChange(t, draft)
	if change.SetName == nil || *change.SetName != "VERIZON_V4" {
		t.Fatalf("SetName = %v, want VERIZON_V4", change.SetName)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf", `filter verizon_in { accept; }

template bgp verizon {
  local as 65547;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp VERIZON_V4 from verizon {
  source address 10.77.3.1;
  neighbor 10.77.3.3 as 702;
}
`)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `value="VERIZON_V4"`; !strings.Contains(page, want) {
		t.Errorf("the form should show the staged name, want %q", want)
	}
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 1: peer AS702_SR3_V4 renamed to VERIZON_V4" {
		t.Errorf("audit = %q", event.Message)
	}
}

func TestAdaptivePeerRenameRefusesANameTheConfigDeclares(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfTwoPeers)
	adoptValidAdaptiveConfig(t, env)

	rec := postAdaptiveForm(t, env, "/peers/EDGE_A/edit", url.Values{
		"name":     {"EDGE_B"},
		"neighbor": {"10.77.3.3"},
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "the config already declares this name") {
		t.Fatalf("rename onto a declared name: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Fatalf("CurrentDraft = (_, %v, %v), want nothing staged", ok, err)
	}
}
