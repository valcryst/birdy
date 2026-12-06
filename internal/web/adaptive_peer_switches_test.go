package web

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func switchPeerConf(templateBody, peerBody string) string {
	return "protocol device {}\ntemplate bgp verizon {\n  local as 65547;\n" + templateBody +
		"}\nprotocol bgp AS702_SR3_V4 from verizon {\n  neighbor 10.77.3.3 as 702;\n" + peerBody + "}\n"
}

func TestAdaptivePeerSwitchesEditStagesOnlyWhatMovedAndKeepsInheritance(t *testing.T) {
	cases := []struct {
		name     string
		conf     string
		checkbox string
		post     string
		want     *bool
		kept     string
	}{
		{name: "tick an absent switch", conf: switchPeerConf("", ""),
			checkbox: `name="bfd" value="1">`, post: "bfd", want: ptrBool(true), kept: "  bfd;\n"},
		{name: "untick a local switch", conf: switchPeerConf("", "  passive;\n"),
			checkbox: `name="passive" value="1" checked>`, post: "", want: ptrBool(false)},
		{name: "keep a ticked local switch",
			conf:     strings.Replace(switchPeerConf("", "  rr client;\n"), " as 702;", " as 65547;", 1),
			checkbox: `name="rrClient" value="1" checked>`, post: "rrClient"},
		{name: "template switch is not a local statement", conf: switchPeerConf("  passive;\n", ""),
			checkbox: `name="passive" value="1" checked disabled>`, post: ""},
		{name: "valued statement stays read-only", conf: switchPeerConf("", "  passive off;\n"),
			checkbox: `name="passive" value="1" disabled>`, post: ""},
		{name: "bfd block stays read-only", conf: switchPeerConf("", "  bfd { interval 300 ms; };\n"),
			checkbox: `name="bfd" value="1" disabled>`, post: ""},
		{name: "valued template statement stays read-only", conf: switchPeerConf("  ttl security off;\n", ""),
			checkbox: `name="gtsm" value="1" disabled>`, post: ""},
		{name: "include may set the switch", conf: switchPeerConf("  include \"extra.inc\";\n", ""),
			checkbox: `name="passive" value="1" disabled>`, post: ""},
		{name: "template value behind a comment stays read-only", conf: switchPeerConf("  rr /* inherited */ client off;\n", ""),
			checkbox: `name="rrClient" value="1" disabled>`, post: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.conf)
			writeAdaptiveFile(t, filepath.Join(filepath.Dir(peerFile(env)), "extra.inc"), "")
			adoptValidAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
			if !strings.Contains(page, tc.checkbox) {
				t.Fatalf("the form should contain %q", tc.checkbox)
			}
			form := url.Values{"neighbor": {"10.77.3.3"}}
			if tc.post != "" {
				form.Set(tc.post, "1")
			}
			rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", form)
			if tc.want == nil {
				assertNothingSaved(t, env, rec, tc.name)
				return
			}
			assertSeeOther(t, rec, "save")
			change := onlyPeerChange(t, storedDraft(t, env))
			got := change.Passive
			if tc.post == "bfd" {
				got = change.BFD
			}
			if got == nil || *got != *tc.want {
				t.Errorf("staged switch = %v, want %v", got, *tc.want)
			}
			if tc.kept != "" {
				assertAdaptiveCandidateFile(t, env, storedDraft(t, env).Changes, "bgp.d/verizon.conf", tc.kept)
			}
		})
	}
}

func TestAdaptivePeerCreateStagesASwitchOnlyWhereTheTemplateLeavesItOpen(t *testing.T) {
	cases := []struct {
		name     string
		template string
		want     bool
		refused  string
	}{
		{name: "template silent", template: "", want: true},
		{name: "template already sets it", template: "  rr client;\n"},
		{name: "template states a value", template: "  rr client off;\n", refused: "stated in a form birdy does not rewrite"},
		{name: "template states a value behind a comment", template: "  rr /* inherited */ client off;\n", refused: "stated in a form birdy does not rewrite"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), newPeerTemplateConf(tc.template))
			adoptValidAdaptiveConfig(t, env)

			rec := postAdaptiveForm(t, env, "/peers/new", url.Values{
				"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
				"remoteAS": {"65547"}, "rrClient": {"1"},
			})
			if tc.refused != "" {
				if rec.Code != 200 || !strings.Contains(rec.Body.String(), tc.refused) {
					t.Fatalf("create: code=%d, want the form with %q", rec.Code, tc.refused)
				}
				assertNoPeerDraft(t, env, "a switch the template states with a value")
				return
			}
			assertSeeOther(t, rec, "create")
			draft := storedDraft(t, env)
			change := onlyPeerChange(t, draft)
			if got := change.RRClient != nil && *change.RRClient; got != tc.want {
				t.Errorf("rr client staged = %v, want %v", got, tc.want)
			}
			if tc.want {
				assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", "neighbor 10.77.9.2 as 65547;\n  rr client;")
			}
		})
	}
}

func ptrBool(value bool) *bool { return &value }

func TestAdaptivePeerSwitchEditLocksALocalSwitchTheTemplateAlsoStates(t *testing.T) {
	env := localPeerEnv(t)
	writeAdaptiveFile(t, peerFile(env), switchPeerConf("  passive;\n", "  passive;\n"))
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	if !strings.Contains(page, `name="passive" value="1" checked disabled>`) {
		t.Fatal("a local switch the template also states must stay read-only")
	}
	if !strings.Contains(page, "Removing the local statement would leave it enabled.") {
		t.Fatal("the form should say why the switch cannot be turned off")
	}
	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{"neighbor": {"10.77.3.3"}})
	assertNothingSaved(t, env, rec, "a local switch the template also states")
	assertNoAuditRow(t, env)
}

func TestAdaptivePeerSwitchInputsAreReadFromThePostedBodyOnly(t *testing.T) {
	t.Run("edit ignores a switch in the query", func(t *testing.T) {
		env := localPeerEnv(t)
		rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit?bfd=1", url.Values{"neighbor": {"10.77.3.3"}})
		assertNothingSaved(t, env, rec, "a switch in the query")
		assertNoAuditRow(t, env)
	})
	t.Run("edit refuses a body value birdy does not write", func(t *testing.T) {
		env := localPeerEnv(t)
		rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
			"neighbor": {"10.77.3.4"}, "bfd": {"0"},
		})
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "carries a value birdy does not write") {
			t.Fatalf("code=%d, want the form with the switch error", rec.Code)
		}
		assertNoPeerDraft(t, env, "an invalid switch value")
		assertNoAuditRow(t, env)
	})
	t.Run("create refuses a body value birdy does not write", func(t *testing.T) {
		env := localPeerEnv(t)
		rec := postAdaptiveForm(t, env, "/peers/new", url.Values{
			"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
			"remoteAS": {"64500"}, "bfd": {"0"},
		})
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "carries a value birdy does not write") {
			t.Fatalf("code=%d, want the form with the switch error", rec.Code)
		}
		assertNoPeerDraft(t, env, "an invalid switch value on create")
		assertNoAuditRow(t, env)
	})
	t.Run("preview refuses a body value birdy does not write", func(t *testing.T) {
		env := localPeerEnv(t)
		pr := postNewPeerPreview(t, env, url.Values{
			"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
			"remoteAS": {"64500"}, "bfd": {"0"},
		})
		if !strings.Contains(pr.Err, "carries a value birdy does not write") {
			t.Fatalf("preview err = %q, want the switch error", pr.Err)
		}
		assertNoPeerDraft(t, env, "an invalid switch value in the preview")
		assertNoAuditRow(t, env)
	})
}

func assertNoAuditRow(t *testing.T, env *testEnv) {
	t.Helper()
	if event := newestEvent(t, env); event.Message != "" {
		t.Errorf("audit message = %q, want no audit row", event.Message)
	}
}
