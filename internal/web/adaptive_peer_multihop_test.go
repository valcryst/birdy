package web

import (
	"html"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const adaptivePeerConfBareMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop;
}
`

const adaptivePeerConfDirect = `filter verizon_in { accept; }

template bgp verizon {
  local as 197269;
  multihop 2;
  ipv4 {
    import filter verizon_in;
    export none;
  };
}

protocol bgp AS702_SR3_V4 from verizon {
  neighbor 10.77.3.3 as 702;
  direct;
}
`

const adaptivePeerConfHexMultihop = `protocol bgp AS702_SR3_V4 {
  local as 197269;
  neighbor 10.77.3.3 as 702;
  multihop 0x2;
}
`

func TestAdaptivePeerMultihopSaveOfTheInheritedValueStagesNoOverride(t *testing.T) {
	env := localPeerEnv(t)

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="2" autocomplete="off">`,
		"Comes from template verizon",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"2"},
	})
	assertNothingSaved(t, env, rec, "an unchanged inherited multihop")
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
}

func TestAdaptivePeerMultihopOverrideKeepsTheStagedPassword(t *testing.T) {
	env := localPeerEnv(t)
	staged := "staged-secret"
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Password: &staged,
	}}})

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"3"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	assertDraftRevision(t, draft, 2)
	change := onlyPeerChange(t, draft)
	if change.Multihop == nil || *change.Multihop != 3 {
		t.Errorf("multihop = %v, want the saved 3", change.Multihop)
	}
	assertStagedPassword(t, change, staged)
	if change.Neighbor != nil {
		t.Errorf("neighbor = %q, want the unchanged address left out", *change.Neighbor)
	}
	assertPeerFileUnchanged(t, env, adaptivePeerConf)
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", "multihop 2;", "multihop 3;")
	if event := newestEvent(t, env); event.Message != "saved pending config draft revision 2: peer AS702_SR3_V4 multihop 3" {
		t.Errorf("audit message = %q, want the peer, revision and the staged number", event.Message)
	}
}

func TestAdaptivePeerMultihopShowsThePendingDraftValue(t *testing.T) {
	env := localPeerEnv(t)
	staged := int64(5)
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{Peers: []configmap.PeerDraft{{
		Name: "AS702_SR3_V4", Kind: configmap.ChangeUpdate, Multihop: &staged,
	}}})

	page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
	for _, want := range []string{
		`id="multihop" name="multihop" class="mono" value="5" autocomplete="off">`,
		"Staged in the pending draft",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
		"neighbor": {"10.77.3.3"},
		"multihop": {"5"},
	})
	assertSeeOther(t, rec, "save")
	draft := storedDraft(t, env)
	assertDraftRevision(t, draft, 1)
	if got := onlyPeerChange(t, draft).Multihop; got == nil || *got != 5 {
		t.Errorf("multihop = %v, want the staged 5", got)
	}
}

func TestAdaptivePeerMultihopSaveOfTheHexValueStagesNoOverride(t *testing.T) {
	for _, typed := range []string{"2", "0x2"} {
		t.Run(typed, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), adaptivePeerConfHexMultihop)
			adoptValidAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
			if want := `id="multihop" name="multihop" class="mono" value="0x2" autocomplete="off">`; !strings.Contains(page, want) {
				t.Errorf("the form should contain %q", want)
			}

			rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
				"neighbor": {"10.77.3.3"},
				"multihop": {typed},
			})
			assertNothingSaved(t, env, rec, "an unchanged hex multihop")
			assertPeerFileUnchanged(t, env, adaptivePeerConfHexMultihop)
		})
	}
}

func TestAdaptivePeerMultihopStaysReadOnlyWhenUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		config string
		hint   string
	}{
		{name: "bare multihop", config: adaptivePeerConfBareMultihop, hint: "The multihop statement is one birdy cannot rewrite"},
		{name: "direct", config: adaptivePeerConfDirect, hint: "The session is direct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			adoptValidAdaptiveConfig(t, env)

			page := env.do(t, "GET", "/peers/AS702_SR3_V4/edit", nil).Body.String()
			for _, want := range []string{
				tc.hint,
				`id="multihop" name="multihop" class="mono" value="" autocomplete="off" disabled>`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("the form should contain %q", want)
				}
			}

			rec := postAdaptiveForm(t, env, "/peers/AS702_SR3_V4/edit", url.Values{
				"neighbor": {"10.77.3.3"},
				"multihop": {"4"},
			})
			assertSeeOther(t, rec, "save")
			assertNoPeerDraft(t, env, "an unsupported multihop")
			assertPeerFileUnchanged(t, env, tc.config)
		})
	}
}

func assertNothingSaved(t *testing.T, env *testEnv, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	assertSeeOther(t, rec, "save")
	if flash := flashOf(rec); !strings.Contains(flash, "changed nothing") {
		t.Errorf("flash = %q, want the nothing-saved message", flash)
	}
	assertNoPeerDraft(t, env, what)
}

func newPeerTemplateConf(statement string) string {
	return "protocol device {}\ntemplate bgp verizon {\n  local as 197269;\n" + statement + "}\n"
}

func postNewPeerMultihop(t *testing.T, env *testEnv, multihop string) *httptest.ResponseRecorder {
	t.Helper()
	return postAdaptiveForm(t, env, "/peers/new", url.Values{
		"name": {"AS64500_LAB"}, "template": {"verizon"}, "neighbor": {"10.77.9.2"},
		"remoteAS": {"64500"}, "multihop": {multihop},
	})
}

func TestAdaptivePeerCreateStagesAMultihopOverride(t *testing.T) {
	env := localPeerEnv(t)

	rec := postNewPeerMultihop(t, env, "3")
	assertSeeOther(t, rec, "create")

	draft := storedDraft(t, env)
	if got := onlyPeerChange(t, draft).Multihop; got == nil || *got != 3 {
		t.Errorf("multihop = %v, want the typed 3", got)
	}
	assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", `protocol bgp AS64500_LAB from verizon {
  neighbor 10.77.9.2 as 64500;
  multihop 3;
}`)
}

func TestAdaptivePeerCreateStagesNoMultihopOverrideForTheTemplateValue(t *testing.T) {
	cases := []struct {
		name     string
		template string
		included string
		typed    string
	}{
		{name: "empty field", template: "  multihop 2;\n", typed: ""},
		{name: "same decimal value", template: "  multihop 2;\n", typed: "2"},
		{name: "decimal against hex template", template: "  multihop 0x2;\n", typed: "2"},
		{name: "empty field without template statement", template: "", typed: ""},
		{name: "empty field on a direct template", template: "  direct;\n", typed: ""},
		{name: "empty field on a template with include", template: "  include \"extra.inc\";\n", included: "direct;\n", typed: ""},
		{name: "empty field on a compact include", template: "  include\"extra.inc\";\n", included: "direct;\n", typed: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), newPeerTemplateConf(tc.template))
			writeAdaptiveFile(t, filepath.Join(filepath.Dir(peerFile(env)), "extra.inc"), tc.included)
			adoptValidAdaptiveConfig(t, env)

			assertSeeOther(t, postNewPeerMultihop(t, env, tc.typed), "create")

			draft := storedDraft(t, env)
			if got := onlyPeerChange(t, draft).Multihop; got != nil {
				t.Errorf("multihop = %d, want no override", *got)
			}
			want := []string{"protocol bgp AS64500_LAB from verizon {"}
			if tc.included != "" {
				want = append(want, strings.TrimSpace(tc.template))
			}
			assertAdaptiveCandidateFile(t, env, draft.Changes, "bgp.d/verizon.conf", want...)
		})
	}
}

func TestAdaptivePeerCreateRefusesAMultihopTheTemplateLocks(t *testing.T) {
	cases := []struct {
		name     string
		config   string
		typed    string
		included string
		want     string
	}{
		{name: "direct template", config: newPeerTemplateConf("  direct;\n"), typed: "3", want: "The session is direct"},
		{name: "bare multihop template", config: newPeerTemplateConf("  multihop;\n"), typed: "3", want: "The multihop statement is one birdy cannot rewrite"},
		{name: "unresolved template chain", config: "protocol device {}\ntemplate bgp parent_t { local as 197269; }\ntemplate bgp verizon from parent_t { multihop 2; }\n", typed: "3", want: "The template&#39;s inheritance is not resolved"},
		{name: "hex spelling of the template value", config: newPeerTemplateConf("  multihop 0x2;\n"), typed: "0x2", want: "between 1 and 255"},
		{name: "include in the template", config: newPeerTemplateConf("  include \"extra.inc\";\n"), typed: "3", included: "direct;\n", want: "The template includes another file"},
		{name: "compact include in the template", config: newPeerTemplateConf("  include\"extra.inc\";\n"), typed: "3", want: "The template includes another file"},
		{name: "commented multihop expression", config: newPeerTemplateConf("  multihop/*ttl*/(2+1);\n"), typed: "3", want: "The multihop statement is one birdy cannot rewrite"},
		{name: "same number on a locked template", config: newPeerTemplateConf("  direct;\n"), typed: "1", want: "The session is direct"},
		{name: "plus sign on the template value", config: newPeerTemplateConf("  multihop 2;\n"), typed: "+2", want: "between 1 and 255"},
		{name: "plus sign on another value", config: newPeerTemplateConf("  multihop 2;\n"), typed: "+3", want: "between 1 and 255"},
		{name: "value out of range", config: newPeerTemplateConf("  multihop 2;\n"), typed: "256", want: "between 1 and 255"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := localPeerEnv(t)
			writeAdaptiveFile(t, peerFile(env), tc.config)
			writeAdaptiveFile(t, filepath.Join(filepath.Dir(peerFile(env)), "extra.inc"), tc.included)
			adoptValidAdaptiveConfig(t, env)

			rec := postNewPeerMultihop(t, env, tc.typed)

			if rec.Code != 200 {
				t.Fatalf("create: code=%d, want the form again", rec.Code)
			}
			page := rec.Body.String()
			for _, want := range []string{tc.want, `name="multihop" class="mono" value="` + strings.ReplaceAll(html.EscapeString(tc.typed), "+", "&#43;") + `"`} {
				if !strings.Contains(page, want) {
					t.Errorf("the refused create should contain %q", want)
				}
			}
			assertNoPeerDraft(t, env, "a locked multihop")
		})
	}
}
