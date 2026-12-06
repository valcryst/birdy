package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestAdaptivePeerStagesTemplateAssignmentAndChannelRemoval(t *testing.T) {
	env := localPeerEnv(t)
	conf := strings.Replace(adaptivePeerConf, "protocol bgp AS702_SR3_V4 from verizon {", `template bgp replacement {
  local as 65547;
  ipv4 { import none; export none; };
}

protocol bgp AS702_SR3_V4 from verizon {
  local as 65547;
  ipv4 { import none; export none; };
  ipv6 { import none; export none; };`, 1)
	writeAdaptiveFile(t, peerFile(env), conf)
	const path = "/peers/AS702_SR3_V4/edit"
	page := env.do(t, "GET", path, nil).Body.String()
	for _, want := range []string{`<option value="verizon" selected>`, `<select id="channel_ipv4" disabled>`, `value="all">all</option>`, `value="none" selected>none</option>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the edit page should contain %q", want)
		}
	}
	if strings.Contains(page, "What the config states") || strings.Contains(page, `name="channel_ipv4"`) {
		t.Error("the form duplicates session info or offers to remove an inherited channel")
	}
	form := url.Values{"neighbor": {"10.77.3.3"}, "template": {"replacement"}, "channel_ipv6": {"off"}}
	assertSeeOther(t, postAdaptiveForm(t, env, path, form), "save")
	want := strings.Replace(conf, "protocol bgp AS702_SR3_V4 from verizon", "protocol bgp AS702_SR3_V4 from replacement", 1)
	want = strings.Replace(want, "  ipv6 { import none; export none; };\n", "", 1)
	assertAdaptiveCandidateExact(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", want)

	page = env.do(t, "GET", path, nil).Body.String()
	if !strings.Contains(page, `<option value="replacement" selected>`) || !strings.Contains(page, `<select id="channel_ipv4" disabled>`) {
		t.Error("the form should show the staged template and lock the inherited channel")
	}
	form.Set("channel_ipv6", "on")
	assertSeeOther(t, postAdaptiveForm(t, env, path, form), "restore a channel before apply")
	assertAdaptiveCandidateExact(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf",
		strings.Replace(conf, "protocol bgp AS702_SR3_V4 from verizon", "protocol bgp AS702_SR3_V4 from replacement", 1))
	form.Set("template", "")
	assertSeeOther(t, postAdaptiveForm(t, env, path, form), "detach template")
	assertAdaptiveCandidateExact(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf",
		strings.Replace(conf, "protocol bgp AS702_SR3_V4 from verizon", "protocol bgp AS702_SR3_V4", 1))
}
