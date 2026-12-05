package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptivePolicyConf = `router id 10.99.0.1;
filter orphan_export { reject; }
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

func TestAdaptivePoliciesListShowsNamedFiltersReadOnly(t *testing.T) {
	env := policyEnv(t)
	if _, err := env.store.CreatePolicy(store.Policy{Name: "MODEL_IMPORT", Direction: store.DirImport}); err != nil {
		t.Fatalf("create a model policy: %v", err)
	}

	page := env.do(t, "GET", "/policies", nil).Body.String()
	for _, want := range []string{
		"Filters in your config files",
		"bird.conf:2:1",
		"verizon.conf:1:1",
		`<pre class="code-block structure-code">filter orphan_export { reject; }</pre>`,
		`<pre class="code-block structure-code">filter verizon_in { accept; }</pre>`,
		`action="/policies/orphan_export/delete"`,
		"birdy stages no new filter",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the policies page should contain %q", want)
		}
	}
	for _, unwanted := range []string{
		"MODEL_IMPORT",
		`href="/policies/orphan_export/edit"`,
		"<textarea",
	} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the policies page must not contain %q", unwanted)
		}
	}
}

// policyNames lists the model rows, so a test can prove a native route wrote none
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

func TestAdaptivePolicyDeleteStagesTheRemovalAndKeepsTheDraft(t *testing.T) {
	env := policyEnv(t)
	before := policyNames(t, env)
	saveTestDraft(t, env, localDrafts(t, env), neighborDraft("10.77.3.4"))

	assertSeeOther(t, deleteStagedFilter(t, env, "orphan_export"), "delete unused filter")
	draft := storedDraft(t, env)
	if len(draft.Changes.Peers) != 1 || draft.Changes.Peers[0].Neighbor == nil ||
		*draft.Changes.Peers[0].Neighbor != "10.77.3.4" {
		t.Fatalf("the pending peer edit was lost: %+v", draft.Changes.Peers)
	}
	want := configmap.PolicyDraft{Name: "orphan_export", Kind: configmap.ChangeDelete}
	if len(draft.Changes.Policies) != 1 || draft.Changes.Policies[0] != want {
		t.Fatalf("staged policies = %+v, want %+v", draft.Changes.Policies, want)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptivePolicyConf {
		t.Errorf("the delete wrote the entry file:\n%s", got)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", `router id 10.99.0.1;
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`)
	if row := tableRowNaming(t, env.do(t, "GET", "/policies", nil).Body.String(), "orphan_export"); !strings.Contains(row, "pending removal") {
		t.Errorf("the row does not show the staged removal: %s", row)
	}

	rec := deleteStagedFilter(t, env, "verizon_in")
	if !strings.Contains(flashOf(rec), "a channel of the config still names this filter") {
		t.Errorf("flash = %q, want the in-use blocker", flashOf(rec))
	}
	if after := storedDraft(t, env); len(after.Changes.Policies) != 1 {
		t.Errorf("the refused removal staged a second change: %+v", after.Changes.Policies)
	}
	if after := policyNames(t, env); !slices.Equal(after, before) {
		t.Errorf("the delete wrote the model: %v, want %v", after, before)
	}
}

func TestAdaptivePolicyNativeRoutesDoNotWriteTheModel(t *testing.T) {
	env := policyEnv(t)
	before := policyNames(t, env)
	post := url.Values{"name": {"FREE_FILTER"}, "direction": {store.DirImport},
		"defaultRoute": {store.DefaultReject}, "bogonAsns": {store.BogonASNsAll}, "rov": {store.ROVOff}}

	for _, request := range []struct {
		method, path string
		form         url.Values
	}{
		{method: http.MethodGet, path: "/policies/new?direction=import"},
		{method: http.MethodPost, path: "/policies/new", form: post},
		{method: http.MethodPost, path: "/policies/orphan_export/edit", form: post},
	} {
		rec := env.do(t, request.method, request.path, request.form)
		if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "birdy stages no new filter") {
			t.Errorf("%s %s: code=%d flash=%q", request.method, request.path, rec.Code, flashOf(rec))
		}
	}

	rec := env.do(t, "GET", "/policies/orphan_export/edit", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(flashOf(rec), "A filter body is code") {
		t.Errorf("the native edit form: code=%d flash=%q", rec.Code, flashOf(rec))
	}
	if rec := env.do(t, "GET", "/policies/MISSING/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a name the files do not declare: code=%d, want 404", rec.Code)
	}
	if after := policyNames(t, env); !slices.Equal(after, before) {
		t.Errorf("a native route wrote the model: %v, want %v", after, before)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused route left a draft: ok=%v err=%v", ok, err)
	}
}
