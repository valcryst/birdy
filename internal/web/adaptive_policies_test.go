package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/configmap"
	"github.com/valcryst/birdy-ng/internal/store"
)

const adaptivePolicyConf = `router id 10.99.0.1;
filter orphan_export { reject; }
function lab_helper() -> bool { return true; }
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

// policyEnv re-adopts the entry file with a filter the config never uses beside the
// filter bgp.d/verizon.conf already declares and its template references.
func policyEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePolicyConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// deleteStagedFilter posts a removal with the draft view the policies page renders.
func deleteStagedFilter(t *testing.T, env *testEnv, name string) *httptest.ResponseRecorder {
	t.Helper()
	return env.do(t, "POST", "/policies/"+name+"/delete",
		url.Values{"draftView": {shownDraftView(t, env, "/policies")}})
}

func TestAdaptivePoliciesListShowsCustomFiltersAndTheirActions(t *testing.T) {
	env := policyEnv(t)
	if _, err := env.store.CreatePolicy(store.Policy{Name: "MODEL_IMPORT", Direction: store.DirImport}); err != nil {
		t.Fatalf("create a model policy: %v", err)
	}

	page := env.do(t, "GET", "/policies", nil).Body.String()
	for _, want := range []string{
		"Filters in your config files",
		`href="/policies/new"`,
		`href="/peers/AS702_SR3_V4/edit#policies"`,
		`Assign policies`,
		`href="/policies/orphan_export/edit"`,
		`action="/policies/orphan_export/delete"`,
		`<span class="badge">CUSTOM</span>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the policies page should contain %q", want)
		}
	}
	for _, unwanted := range []string{
		"Declared at",
		"birdy stages no new filter",
		"A filter body is code",
		"Filter code",
		"MODEL_IMPORT",
		"<textarea",
	} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the policies page must not contain %q", unwanted)
		}
	}
}

func TestAdaptivePoliciesListShowsEffectiveImportAndExportUsers(t *testing.T) {
	env := policyEnv(t)
	writeAdaptiveFile(t, peerFile(env), strings.Replace(adaptivePeerConfTwoFilters, "export none;", "export filter verizon_out;", 1))
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/policies", nil).Body.String()
	for _, tc := range []struct{ filter, want string }{
		{"verizon_in", "AS702_SR3_V4"},
		{"verizon_out", "AS702_SR3_V4"},
		{"orphan_export", "No BGP peers"},
	} {
		if row := tableRowNaming(t, page, "/policies/"+tc.filter+"/edit"); !strings.Contains(row, tc.want) {
			t.Errorf("filter %s should show %q under Used by: %s", tc.filter, tc.want, row)
		}
	}
}

func TestAdaptiveNewPolicyOmitsConfigFunctions(t *testing.T) {
	env := policyEnv(t)

	page := env.do(t, "GET", "/policies/new", nil).Body.String()
	if !strings.Contains(page, "Stage policy") || strings.Contains(page, "lab_helper") {
		t.Fatal("new policy must show the create form without listing unrelated functions")
	}
}

func TestAdaptivePolicyEditShowsSourceOfDirectlyCalledFunctions(t *testing.T) {
	env := policyEnv(t)
	writeAdaptiveFile(t, env.confPath, `router id 10.99.0.1;
function match_route() -> bool { return true; }
function lab_helper() -> bool { return false; }
filter orphan_export {
  # lab_helper()
  if match_route() then accept;
  reject;
}
include "bgp.d/*.conf";
`)
	adoptValidAdaptiveConfig(t, env)

	page := env.do(t, "GET", "/policies/orphan_export/edit", nil).Body.String()
	if !strings.Contains(page, "<summary") || !strings.Contains(page, "function match_route() -&gt; bool { return true; }") {
		t.Error("the called function must have an expandable definition")
	}
	if strings.Contains(page, "function lab_helper()") || strings.Contains(page, "data-insert") {
		t.Error("a commented call must not show a definition or an insert button")
	}
}

// policyNames lists the model rows, so a test can prove an Adaptive route wrote none
// beside the built-ins the store seeds.
func policyNames(t *testing.T, env *testEnv) []string {
	t.Helper()
	policies, err := env.store.ListPolicies()
	if err != nil {
		t.Fatalf("list policies: %v", err)
	}
	names := make([]string, 0, len(policies))
	for _, policy := range policies {
		names = append(names, policy.Name)
	}
	return names
}

func TestAdaptivePolicyCreateAndEditStageTheBodyWithoutWritingFiles(t *testing.T) {
	env := policyEnv(t)
	model := policyNames(t, env)
	before := readAdaptiveFile(t, env.confPath)
	body := "if net = 192.0.2.0/24 then accept;\n  reject;"

	create := url.Values{"name": {"orphan_import"}, "file": {peerFile(env)}, "body": {body}}
	rec := postAdaptiveForm(t, env, "/policies/new", create)
	assertSeeOther(t, rec, "create a filter")
	if flash := flashOf(rec); !strings.Contains(flash, "Staged a new policy orphan_import (draft revision 1).") {
		t.Errorf("flash = %q, want the staged create", flash)
	}
	draft := storedDraft(t, env)
	if len(draft.Changes.Policies) != 1 {
		t.Fatalf("staged policies = %+v, want one", draft.Changes.Policies)
	}
	change := draft.Changes.Policies[0]
	if change.Name != "orphan_import" || change.Kind != configmap.ChangeCreate || change.File != peerFile(env) ||
		change.Body == nil || *change.Body != body {
		t.Fatalf("staged filter = %+v, want the body and the chosen file", change)
	}
	if got := readAdaptiveFile(t, env.confPath); got != before {
		t.Errorf("the create wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bgp.d/verizon.conf",
		"filter orphan_import {\n"+body+"\n}\n\n"+adaptivePeerConf)

	edit := env.do(t, "GET", "/policies/orphan_export/edit", nil).Body.String()
	for _, want := range []string{`<textarea id="body"`, "> reject;</textarea>", "filter orphan_export {"} {
		if !strings.Contains(edit, want) {
			t.Errorf("the edit form should contain %q", want)
		}
	}
	unchanged := env.do(t, "POST", "/policies/orphan_export/edit", url.Values{
		"draftView": {shownDraftView(t, env, "/policies/orphan_export/edit")}, "body": {" reject;"},
	})
	if flash := flashOf(unchanged); !strings.Contains(flash, "The form changed nothing on orphan_export; nothing was saved.") {
		t.Errorf("flash = %q, want the unchanged refusal", flash)
	}

	newBody := "reject;\n  accept;"
	rec = postAdaptiveForm(t, env, "/policies/orphan_export/edit", url.Values{"body": {newBody}})
	assertSeeOther(t, rec, "edit a filter")
	if flash := flashOf(rec); !strings.Contains(flash, "Staged a change to orphan_export (draft revision 2).") {
		t.Errorf("flash = %q, want the staged edit", flash)
	}
	draft = storedDraft(t, env)
	if len(draft.Changes.Policies) != 2 {
		t.Fatalf("staged policies = %+v, want the create and the update", draft.Changes.Policies)
	}
	if updated := draft.Changes.Policies[1]; updated.Name != "orphan_export" ||
		updated.Kind != configmap.ChangeUpdate || updated.Body == nil || *updated.Body != newBody {
		t.Fatalf("staged edit = %+v, want the new body", updated)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf",
		"router id 10.99.0.1;\nfilter orphan_export {\n"+newBody+"\n}\nfunction lab_helper() -> bool { return true; }\ninclude \"bgp.d/*.conf\";\ncli \"/run/birdy/bird.ctl\";\n")
	if got := readAdaptiveFile(t, env.confPath); got != before {
		t.Errorf("the edit wrote the entry file:\n%s", got)
	}

	escape := env.do(t, "POST", "/policies/orphan_export/edit", url.Values{
		"draftView": {shownDraftView(t, env, "/policies/orphan_export/edit")},
		"body":      {"accept;\n}\nprotocol bgp evil { neighbor 192.0.2.1 as 65000; }\nfilter tail {"},
	})
	if escape.Code != http.StatusOK {
		t.Fatalf("a body that closes the block: code=%d body=%s", escape.Code, escape.Body.String())
	}
	if page := escape.Body.String(); !strings.Contains(page, "the body closes the filter block and writes outside it") {
		t.Errorf("the form does not report the refused body:\n%s", page)
	}
	if after := storedDraft(t, env); len(after.Changes.Policies) != 2 {
		t.Errorf("the refused body staged another change: %+v", after.Changes.Policies)
	}

	// birdy's parser accepts this body; only BIRD's own checker sees the symbol.
	env.srv.birdBinary = failingBirdBinary(t, "bird: bird.conf:7:6 syntax error, unexpected CF_SYM_UNDEFINED")
	gate := postAdaptiveForm(t, env, "/policies/orphan_export/edit", url.Values{"body": {"if missing_helper() then accept;\n  reject;"}})
	if gate.Code != http.StatusOK || !strings.Contains(gate.Body.String(), "CF_SYM_UNDEFINED") {
		t.Errorf("a body bird -p rejects: code=%d body=%s", gate.Code, gate.Body.String())
	}
	if after := storedDraft(t, env); len(after.Changes.Policies) != 2 {
		t.Errorf("the bird -p rejection staged a change: %+v", after.Changes.Policies)
	}
	if after := policyNames(t, env); !slices.Equal(after, model) {
		t.Errorf("an Adaptive route wrote the model: %v, want %v", after, model)
	}
}

func TestAdaptivePolicyFormShowsTheBlockAroundTheBody(t *testing.T) {
	env := policyEnv(t)

	page := env.do(t, "GET", "/policies/orphan_export/edit", nil).Body.String()
	for _, want := range []string{
		`<div class="source-head mono">filter orphan_export {</div>`,
		`<div class="source-tail mono">}</div>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the form should contain %q", want)
		}
	}

	create := env.do(t, "GET", "/policies/new", nil).Body.String()
	if strings.Contains(create, "source-head") || strings.Contains(create, "source-tail") {
		t.Error("the create form has no name to wrap the body with on load")
	}
}
