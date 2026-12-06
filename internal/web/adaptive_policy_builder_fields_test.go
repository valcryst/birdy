package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
	"github.com/valcryst/birdy-ng/internal/configmap"
	"github.com/valcryst/birdy-ng/internal/store"
)

// The filter imp_EXISTING_v4 collides with what a policy named EXISTING becomes.
const adaptivePolicyBuilderConf = `router id 10.99.0.1;
define ALLOW_V4 = [ 192.0.2.0/24 ];
define ALLOW_V6 = [ 2001:db8::/32 ];
define DISTRUST_V4 = [ 10.0.0.0/8 ];
define SHARED_V6 = [ 2001:db8:1::/48 ];
define CUSTOMER_AS = [ 64500 ];
define BLOCKED = (64500, 666);
roa4 table rpki4;
roa6 table rpki6;
filter imp_EXISTING_v4 { reject; }
protocol bgp UPSTREAM {
  local as 65547;
  neighbor 192.0.2.1 as 65001;
}
`

func newAdaptivePolicyBuilderTest(t *testing.T, pending configmap.Draft) (adaptivePolicyBuilderView, adaptiveConfig) {
	t.Helper()
	env := policyEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptivePolicyBuilderConf)
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("read the adaptive config: %v", err)
	}
	v := adaptivePolicyBuilderView{}
	populateAdaptivePolicyBuilder(&v, source, pending)
	return v, source
}

func adaptiveOptionNames(options []adaptivePolicyOption) []string {
	names := make([]string, len(options))
	for at, option := range options {
		names[at] = option.Name
	}
	return names
}

func adaptiveCommunityNames(definitions []store.CommunityDef) []string {
	names := make([]string, len(definitions))
	for at, definition := range definitions {
		names[at] = definition.Name
	}
	return names
}

func TestAdaptivePolicyBuilderProjectsTheConfigSymbols(t *testing.T) {
	pending := configmap.Draft{Communities: []configmap.CommunityDraft{
		{Name: "STAGED", Kind: configmap.ChangeCreate, Value: "65547:7:1"},
		{Name: "BLOCKED", Kind: configmap.ChangeDelete},
	}}
	v, _ := newAdaptivePolicyBuilderTest(t, pending)

	if got, want := adaptiveOptionNames(v.PrefixV4), []string{"ALLOW_V4", "DISTRUST_V4"}; !slices.Equal(got, want) {
		t.Errorf("PrefixV4 = %v, want %v", got, want)
	}
	if got, want := adaptiveOptionNames(v.PrefixV6), []string{"ALLOW_V6", "SHARED_V6"}; !slices.Equal(got, want) {
		t.Errorf("PrefixV6 = %v, want %v", got, want)
	}
	if got, want := adaptiveOptionNames(v.ASSets), []string{"CUSTOMER_AS"}; !slices.Equal(got, want) {
		t.Errorf("ASSets = %v, want %v", got, want)
	}
	if got, want := adaptiveOptionNames(v.ROATablesV4), []string{"rpki4"}; !slices.Equal(got, want) {
		t.Errorf("ROATablesV4 = %v, want %v", got, want)
	}
	if got, want := adaptiveOptionNames(v.ROATablesV6), []string{"rpki6"}; !slices.Equal(got, want) {
		t.Errorf("ROATablesV6 = %v, want %v", got, want)
	}
	// The delete leaves the library, the create joins it: the form must offer the
	// names the draft will hold, not the ones on disk.
	if got, want := adaptiveCommunityNames(v.Communities), []string{"STAGED"}; !slices.Equal(got, want) {
		t.Errorf("Communities = %v, want %v", got, want)
	}
	if label := v.PrefixV4[0].Label; label != "ALLOW_V4 (1 prefix)" {
		t.Errorf("PrefixV4 label = %q, want the entry count", label)
	}
	if v.LocalASN != 65547 {
		t.Errorf("LocalASN = %d, want the AS the session states", v.LocalASN)
	}
	if v.Direction != store.DirImport {
		t.Errorf("Direction = %q, want the import default", v.Direction)
	}
	if len(v.Files) != 1 || v.File != v.Files[0].Path {
		t.Errorf("files = %+v, file = %q; want the only file preselected", v.Files, v.File)
	}
	if !v.CanSave || v.Err != "" || v.Why != "" {
		t.Errorf("CanSave = %v with Err %q and Why %q; want a saveable empty form", v.CanSave, v.Err, v.Why)
	}
}

func TestAdaptivePolicyBuilderRendersOneFilterPerFamily(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":        {"import"},
		"name":             {"LAB_IN"},
		"file":             {v.File},
		"bogonV4":          {"DISTRUST_V4"},
		"matchCommunity":   {"BLOCKED"},
		"addCommunity":     {"65000:666\n(65547, 900, 1)"},
		"rov":              {"log"},
		"roa4":             {"rpki4"},
		"roa6":             {"rpki6"},
		"rovLogTag":        {"(65547, 2, 1)"},
		"localASN":         {"65547"},
		"rejectOwnAsn":     {"on"},
		"acceptOnlyV4":     {"ALLOW_V4"},
		"acceptOnlyV6":     {"ALLOW_V6"},
		"clearCommunities": {"on"},
		"definitionName":   {"LAB_BLOCK"},
		"definitionValue":  {"65547:666:1"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}

	if len(draft.Policies) != 2 {
		t.Fatalf("staged filters = %+v, want one per family", draft.Policies)
	}
	if got, want := []string{draft.Policies[0].Name, draft.Policies[1].Name},
		[]string{"imp_LAB_IN_v4", "imp_LAB_IN_v6"}; !slices.Equal(got, want) {
		t.Fatalf("staged filter names = %v, want %v", got, want)
	}
	v4, v6 := *draft.Policies[0].Body, *draft.Policies[1].Body
	for _, want := range []string{
		`if net ~ DISTRUST_V4 then reject "bogon prefix";`,
		`if BLOCKED ~ bgp_community then reject "matched community BLOCKED";`,
		"if ! (net ~ ALLOW_V4) then reject;",
		"bgp_community.add((65000, 666));",
		"bgp_large_community.add((65547, 900, 1));",
		"bgp_large_community.add((65547, 2, 1));",
		"if bgp_path ~ [65547] then reject",
	} {
		if !strings.Contains(v4, want) {
			t.Errorf("the IPv4 filter does not contain %q:\n%s", want, v4)
		}
	}
	// Rendering the policy once with the IPv4 list would turn the IPv6 filter into
	// a reject-all or leave it unrestricted; the two lists have to stay separate.
	for _, unwanted := range []string{"ALLOW_V6", "rpki6"} {
		if strings.Contains(v4, unwanted) {
			t.Errorf("the IPv4 filter carries the IPv6 binding %q:\n%s", unwanted, v4)
		}
	}
	if !strings.Contains(v6, "if ! (net ~ ALLOW_V6) then reject;") || !strings.Contains(v6, "roa_check(rpki6") {
		t.Errorf("the IPv6 filter does not carry its own bindings:\n%s", v6)
	}
	for _, unwanted := range []string{"ALLOW_V4", "DISTRUST_V4", "rpki4"} {
		if strings.Contains(v6, unwanted) {
			t.Errorf("the IPv6 filter carries the IPv4 binding %q:\n%s", unwanted, v6)
		}
	}
	if empty, add := strings.Index(v4, "bgp_community.empty;"), strings.Index(v4, "bgp_community.add((65000, 666))"); empty < 0 || add < empty {
		t.Errorf("the IPv4 filter clears standard communities only before it adds one:\n%s", v4)
	}
	for at, body := range []string{v4, v6} {
		if strings.Contains(body, "filter ") || !strings.HasSuffix(body, "\taccept;") {
			t.Errorf("filter %d stores more than the statements between the braces:\n%s", at, body)
		}
		if draft.Policies[at].Kind != configmap.ChangeCreate || !draft.Policies[at].Structured ||
			draft.Policies[at].File != v.File {
			t.Errorf("filter %d = %+v, want a structured create in %q", at, draft.Policies[at], v.File)
		}
	}

	if len(draft.Communities) != 1 || draft.Communities[0].Name != "LAB_BLOCK" ||
		draft.Communities[0].Kind != configmap.ChangeCreate || draft.Communities[0].Value != "(65547, 666, 1)" {
		t.Fatalf("staged communities = %+v, want the named define as a tuple", draft.Communities)
	}
	if !strings.HasPrefix(v.Preview, "define LAB_BLOCK = (65547, 666, 1);\n\nfilter imp_LAB_IN_v4\n{") ||
		!strings.Contains(v.Preview, "filter imp_LAB_IN_v6\n{") {
		t.Errorf("Preview does not open with the define and both filters:\n%s", v.Preview)
	}
	parsed, diagnostics := birdcfg.ParseFile("policy builder preview", v.Preview)
	if len(diagnostics) != 0 {
		t.Fatalf("the preview does not parse: %s\n%s", diagnostics[0].String(), v.Preview)
	}
	if len(parsed.Nodes) != 3 {
		t.Errorf("the preview holds %d statements, want the define and both filters", len(parsed.Nodes))
	}
}

// A policy validates the families it has rules for. ROV with one table and no other
// rule is an IPv4-only policy, not a reason to demand the IPv6 table.
func TestAdaptivePolicyBuilderStagesAnIPv4OnlyROVPolicy(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction": {"import"},
		"name":      {"STRICT_V4"},
		"file":      {v.File},
		"rov":       {"reject"},
		"roa4":      {"rpki4"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}
	if len(draft.Policies) != 1 || draft.Policies[0].Name != "imp_STRICT_V4_v4" {
		t.Fatalf("staged filters = %+v, want only imp_STRICT_V4_v4", draft.Policies)
	}
	if !strings.Contains(*draft.Policies[0].Body, "if roa_check(rpki4, net, bgp_path.last) = ROA_INVALID then reject") {
		t.Errorf("the staged v4 filter does not validate:\n%s", *draft.Policies[0].Body)
	}
}

// The table cannot be left out for a family the policy has rules for: that filter
// would look protected and validate nothing.
func TestAdaptivePolicyBuilderNeedsTheROATableOfACoveredFamily(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":    {"import"},
		"name":         {"STRICT_ALL"},
		"file":         {v.File},
		"rov":          {"reject"},
		"roa4":         {"rpki4"},
		"maxAsPathLen": {"64"},
	}
	if _, err := v.structuredPolicyDraft(form); err == nil {
		t.Fatalf("a policy with IPv6 rules and no IPv6 ROA table was accepted (errs %v)", v.Errs)
	}
	if got := v.Errs["roa6"]; !strings.Contains(got, "IPv6") {
		t.Errorf("roa6 problem = %q, want the missing IPv6 table", got)
	}
}

func TestAdaptivePolicyBuilderKeepsEveryRoleMarker(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction": {"export"},
		"name":      {"LAB_OUT"},
		"file":      {v.File},
		"roleTag":   {"BLOCKED\n65000:7"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}
	if len(draft.Policies) != 2 {
		t.Fatalf("staged filters = %+v, want one per family", draft.Policies)
	}
	for at, body := range []string{*draft.Policies[0].Body, *draft.Policies[1].Body} {
		for _, want := range []string{"BLOCKED ~ bgp_community", "(65000, 7) ~ bgp_community"} {
			if !strings.Contains(body, want) {
				t.Errorf("filter %d does not permit a route carrying %s:\n%s", at, want, body)
			}
		}
	}
	if _, diagnostics := birdcfg.ParseFile("policy builder preview", v.Preview); len(diagnostics) != 0 {
		t.Fatalf("the preview does not parse: %s\n%s", diagnostics[0].String(), v.Preview)
	}
}

func TestAdaptivePolicyBuilderExportSelectsInsteadOfStamping(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":       {"export"},
		"name":            {"LAB_OUT"},
		"file":            {v.File},
		"announceV4":      {"ALLOW_V4"},
		"announceDefault": {"on"},
		"roleTag":         {"BLOCKED"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}

	if len(draft.Policies) != 2 || draft.Policies[0].Name != "exp_LAB_OUT_v4" ||
		draft.Policies[1].Name != "exp_LAB_OUT_v6" {
		t.Fatalf("staged filters = %+v, want the default route of both families", draft.Policies)
	}
	v4, v6 := *draft.Policies[0].Body, *draft.Policies[1].Body
	if want := "if (net = 0.0.0.0/0) || (net ~ ALLOW_V4) || (BLOCKED ~ bgp_community) then {"; !strings.Contains(v4, want) {
		t.Errorf("the IPv4 filter does not permit %q:\n%s", want, v4)
	}
	if want := "if (net = ::/0) || (BLOCKED ~ bgp_community) then {"; !strings.Contains(v6, want) {
		t.Errorf("the IPv6 filter does not permit %q:\n%s", want, v6)
	}
	for at, body := range []string{v4, v6} {
		if strings.Contains(body, ".add(") {
			t.Errorf("filter %d stamps a community although an export policy only selects:\n%s", at, body)
		}
	}
	if len(draft.Communities) != 0 || strings.Contains(v.Preview, "define ") {
		t.Error("an export policy that names no definition must declare one")
	}
}

func TestAdaptivePolicyBuilderRefusesInvalidBindings(t *testing.T) {
	cases := []struct {
		name    string
		pending configmap.Draft
		form    url.Values
		field   string
		want    string
	}{
		{
			name:  "a definition named like the policy's own filter",
			form:  url.Values{"definitionName": {"imp_LAB_IN_v4"}, "definitionValue": {"65000:7"}},
			field: "definitionName",
			want:  "imp_LAB_IN_v4",
		},
		{
			name:  "a prefix set of the other family",
			form:  url.Values{"bogonV4": {"ALLOW_V6"}},
			field: "bogonV4",
			want:  "IPv6",
		},
		{
			name:  "a filter name the config declares",
			form:  url.Values{"name": {"EXISTING"}},
			field: "name",
			want:  "imp_EXISTING_v4",
		},
		{
			name: "a filter name a pending draft changes",
			pending: configmap.Draft{Policies: []configmap.PolicyDraft{
				{Name: "imp_LAB_IN_v4", Kind: configmap.ChangeUpdate},
			}},
			field: "name",
			want:  "pending draft",
		},
		{
			name:  "a role marker on an import policy",
			form:  url.Values{"roleTag": {"BLOCKED"}},
			field: "roleTag",
			want:  "Communities",
		},
		{
			name:  "a policy without a rule",
			form:  url.Values{"bogonV4": {""}},
			field: "name",
			want:  "permit nothing",
		},
	}
	base := url.Values{"direction": {"import"}, "name": {"LAB_IN"}, "bogonV4": {"DISTRUST_V4"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, _ := newAdaptivePolicyBuilderTest(t, tc.pending)
			form := url.Values{}
			for key, values := range base {
				form[key] = slices.Clone(values)
			}
			for key, values := range tc.form {
				form[key] = values
			}
			form.Set("file", v.File)

			draft, err := v.structuredPolicyDraft(form)
			if err == nil {
				t.Fatalf("structuredPolicyDraft staged %+v, want a refusal", draft)
			}
			if len(draft.Policies) != 0 || len(draft.Communities) != 0 {
				t.Errorf("a refused form staged %+v", draft)
			}
			if got := v.Errs[tc.field]; !strings.Contains(got, tc.want) {
				t.Errorf("Errs[%q] = %q, want it to name %q", tc.field, got, tc.want)
			}
			if v.Preview != "" {
				t.Errorf("a refused form previewed:\n%s", v.Preview)
			}
		})
	}
}

func TestAdaptivePolicyBuilderAllowListOfOneFamilyRejectsTheOther(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":    {"import"},
		"name":         {"LAB_IN"},
		"file":         {v.File},
		"acceptOnlyV4": {"ALLOW_V4"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}
	if len(draft.Policies) != 2 {
		t.Fatalf("staged filters = %+v, want one per family", draft.Policies)
	}
	v4, v6 := *draft.Policies[0].Body, *draft.Policies[1].Body
	if !strings.Contains(v4, "if ! (net ~ ALLOW_V4) then reject;") {
		t.Errorf("the IPv4 filter does not carry the allow-list:\n%s", v4)
	}
	// The family the operator did not name has to fail closed instead of falling
	// through to the rest of the chain.
	if !strings.Contains(v6, "ALLOW_V4 is ipv4") || !strings.Contains(v6, "reject;") {
		t.Errorf("the IPv6 filter does not reject everything:\n%s", v6)
	}
	if _, diagnostics := birdcfg.ParseFile("policy builder preview", v.Preview); len(diagnostics) != 0 {
		t.Fatalf("the preview does not parse: %s\n%s", diagnostics[0].String(), v.Preview)
	}
}

func TestAdaptivePolicyBuilderResolvesTheDefinitionItStages(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":       {"import"},
		"name":            {"LAB_IN"},
		"file":            {v.File},
		"bogonV4":         {"DISTRUST_V4"},
		"addCommunity":    {"LAB_BLOCK"},
		"definitionName":  {"LAB_BLOCK"},
		"definitionValue": {"65000:7"},
	}
	draft, err := v.structuredPolicyDraft(form)
	if err != nil {
		t.Fatalf("structuredPolicyDraft: %v (errs %v)", err, v.Errs)
	}
	if len(draft.Communities) != 1 || draft.Communities[0].Name != "LAB_BLOCK" {
		t.Fatalf("staged communities = %+v, want the define the form names", draft.Communities)
	}
	if body := *draft.Policies[0].Body; !strings.Contains(body, "bgp_community.add(LAB_BLOCK);") {
		t.Errorf("the filter does not name the define the same form stages:\n%s", body)
	}
}

func TestAdaptivePolicyBuilderRefusesExportActionsWithoutAPermit(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":    {"export"},
		"name":         {"LAB_OUT"},
		"file":         {v.File},
		"bogonV4":      {"DISTRUST_V4"},
		"addCommunity": {"65000:666"},
	}
	if draft, err := v.structuredPolicyDraft(form); err == nil {
		t.Fatalf("structuredPolicyDraft staged %+v, want a refusal", draft)
	}
	if got := v.Errs["announceV4"]; !strings.Contains(got, "never run") {
		t.Errorf("Errs[announceV4] = %q, want the actions refused", got)
	}
	if got := v.Errs["announceV6"]; got != "" {
		t.Errorf("Errs[announceV6] = %q, want no refusal for a family without a rule", got)
	}
}

func TestAdaptivePolicyBuilderKeepsTypedNumbersOnRefusal(t *testing.T) {
	v, _ := newAdaptivePolicyBuilderTest(t, configmap.Draft{})
	form := url.Values{
		"direction":    {"import"},
		"name":         {"LAB_IN"},
		"file":         {v.File},
		"bogonV4":      {"DISTRUST_V4"},
		"maxAsPathLen": {"300"},
		"setLocalPref": {"100"},
	}
	if _, err := v.structuredPolicyDraft(form); err == nil {
		t.Fatal("an AS path limit above 255 must be refused")
	}
	if v.MaxASPathLen != 300 || v.SetLocalPref != 100 {
		t.Errorf("view = (%d, %d), want the typed 300 and 100 kept", v.MaxASPathLen, v.SetLocalPref)
	}
	if got := v.Errs["maxAsPathLen"]; !strings.Contains(got, "0..255") {
		t.Errorf("Errs[maxAsPathLen] = %q, want the range", got)
	}
}

func TestAdaptivePolicyBuilderPageRenders(t *testing.T) {
	env := policyEnv(t)
	for _, direction := range []string{store.DirImport, store.DirExport} {
		path := "/policies/new?direction=" + direction
		rec := env.do(t, "GET", path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		for _, want := range []string{
			`name="clearCommunities"`, `name="clearLargeCommunities"`, `name="definitionName"`,
		} {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s does not render %s", path, want)
			}
		}
	}
}

// The live preview names the control a refusal belongs to, so the pane can stay a
// pane instead of becoming the place field messages end up in.
func TestAdaptivePolicyBuilderPreviewNamesTheRefusedField(t *testing.T) {
	env := policyEnv(t)
	rec := env.do(t, "POST", "/policies/preview", url.Values{
		"policyBuilder":  {"1"},
		"direction":      {"import"},
		"name":           {"IMPORT_TAG"},
		"matchCommunity": {"NO_SUCH_COMMUNITY"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview answered %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Err    string            `json:"err"`
		Fields map[string]string `json:"fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("preview is not JSON: %v", err)
	}
	if got := payload.Fields["matchCommunity"]; !strings.Contains(got, "NO_SUCH_COMMUNITY") {
		t.Errorf("fields[matchCommunity] = %q, want the refusal for that control", got)
	}
	if payload.Err == "" {
		t.Error("the joined error must stay for a browser still running the previous live-preview.js")
	}
}

// One refusal, one place: the field it belongs to. The red banner is for problems
// that have no control, such as a held draft.
func TestAdaptivePolicyBuilderShowsARefusalOnce(t *testing.T) {
	env := policyEnv(t)
	rec := postAdaptiveForm(t, env, "/policies/new?direction=import", url.Values{
		"policyBuilder":  {"1"},
		"direction":      {"import"},
		"name":           {"IMPORT_TAG"},
		"matchCommunity": {"NO_SUCH_COMMUNITY"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save answered %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	const message = "The config has no community named NO_SUCH_COMMUNITY."
	if got := strings.Count(body, message); got != 1 {
		t.Errorf("the refusal appears %d times, want once under its field", got)
	}
	if strings.Contains(body, "card card-danger") {
		t.Error("a refusal with a control under it belongs there, not in the page banner")
	}
}
