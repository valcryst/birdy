package web

import (
	"net/url"
	"strings"
	"testing"
)

const adaptivePeerConfLocalAddress = `protocol bgp AS702_SR3_V4 {
  local 10.77.3.1 as 197269;
  neighbor 10.77.3.3 as 702;
  ipv4 {
    import none;
    export none;
  };
}
`

func TestAdaptivePeerSourceAddressChangesTheLocalTokenInPlace(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), adaptivePeerConfLocalAddress)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if want := `id="sourceAddress" name="sourceAddress" class="mono" value="10.77.3.1" autocomplete="off">`; !strings.Contains(page, want) {
		t.Errorf("the form should contain %q", want)
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "sourceAddress": {"10.77.3.1"}})
	assertNothingSaved(t, env, rec, "the unchanged source address")

	rec = postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "sourceAddress": {"10.77.3.9"}})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	if change := onlyPeerChange(t, draft); change.SourceAddress == nil || *change.SourceAddress != "10.77.3.9" {
		t.Errorf("change = %+v, want source address 10.77.3.9", change)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf",
		strings.Replace(adaptivePeerConfLocalAddress, "local 10.77.3.1 as", "local 10.77.3.9 as", 1))
	if event := newestEvent(t, env); !strings.HasSuffix(event.Message, "peer AS702_SR3_V4 source address 10.77.3.9") {
		t.Errorf("audit message = %q, want the staged source address", event.Message)
	}
}

func TestAdaptivePeerSourceAddressRefusesAnythingButOneAddress(t *testing.T) {
	env := localPeerEnv(t)
	body := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}, "sourceAddress": {"10.77.3.9 as 5"}}).Body.String()
	if !strings.Contains(body, "A source address must be a single IPv4 or IPv6 address.") {
		t.Error("the form should refuse text that is not one address")
	}
	assertNoPeerDraft(t, env, "a malformed source address")
}
