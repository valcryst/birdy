package web

import (
	"bytes"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// structureConfig holds one construct per model gap the card reports, enough
// protocols to prove the inventory groups them, and a password no report may
// quote.
const structureConfig = `template static t_static {
	ipv4;
}

template bgp peering {
	neighbor 192.0.2.1 as 64500;
}

protocol kernel learned4 {
	scan time 31;
}

protocol kernel learned6 {
	scan time 32;
}

protocol kernel learned_mpls {
	scan time 33;
}

protocol device {
	scan time 60;
}

protocol direct lan {
	ipv4;
	interface "eth0";
}

protocol ospf area0 {
	password "CANARY-SECRET-NOT-ON-THE-PAGE";
	ipv4 {
		import all;
		export all;
	};
	area 0 {
		interface "eth0";
	};
}

protocol pipe to_kernel {
	table master4;
	peer table master4;
}

function is_v4_rpki_invalid() -> bool {
	return net ~ [ 192.0.2.0/24 ];
}

ipv4 table t_extra4;

scan time 30;

log "CANARY-NOT-ON-THE-CARD" syslog;

filter lab_only {
	if net ~ [ 192.0.2.0/24 ] then accept;
	reject;
}

protocol static lab_routes {
	ipv4 {
		table t_extra4;
	};
	route 192.0.2.0/24 blackhole;
	route 198.51.100.0/24 unreachable;
}

roa4 table r4;
roa6 table r6;
`

func structureEnv(t *testing.T) *testEnv {
	t.Helper()
	env, _ := newAdaptiveEnv(t)
	dir := filepath.Dir(env.confPath)
	writeAdaptiveFile(t, filepath.Join(dir, "bgp.d", "zzz-structure.conf"), structureConfig)
	baseline, err := AdaptiveConfigBaseline("/", dir, env.confPath)
	if err != nil {
		t.Fatalf("baseline with the structure file: %v", err)
	}
	if err := env.store.AdoptConfigBaseline(baseline); err != nil {
		t.Fatalf("adopt the structure baseline: %v", err)
	}
	if err := env.store.SetAppliedConfigHash(baseline.LogicalHash); err != nil {
		t.Fatal(err)
	}
	return env
}

// structurePlaces drops the quoted code so a location expectation stays literal.
func structurePlaces(findings []unmodeledStructure) []unmodeledStructure {
	out := make([]unmodeledStructure, len(findings))
	for i, finding := range findings {
		finding.Code = ""
		out[i] = finding
	}
	return out
}

// Two rows can carry the same kind, so only the rubric cell tells the static
// channel table apart from the top-level table.
func structureRow(t *testing.T, inventory, rubric, label string) string {
	t.Helper()
	for _, row := range strings.Split(inventory, "<tr>") {
		if strings.Contains(row, "<td>"+rubric+"</td>") && strings.Contains(row, `<span class="mono">`+label+`</span>`) {
			return row
		}
	}
	t.Fatalf("the structure inventory puts no %s row under %s", label, rubric)
	return ""
}

func TestAdaptiveStructuresReportUnmodeledConstructs(t *testing.T) {
	env := structureEnv(t)
	// A define at the top of the entry file moves the cli line; the card must stay on disk.
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{PrefixSets: []configmap.SetDraft{{
		Name: "zz_test_prefixes", Kind: configmap.ChangeCreate, Entries: []string{"192.0.2.0/24"},
	}}})
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("readAdaptiveConfig: %v", err)
	}

	projection := configmap.ProjectConfig(source.parsed)
	var filter *configmap.Policy
	for at := range projection.Policies {
		if projection.Policies[at].Name == "lab_only" {
			filter = &projection.Policies[at]
		}
	}
	if filter == nil {
		t.Fatal("the parsed config projects no filter lab_only")
	}
	if filter.Body.Kind != configmap.UnsupportedBlock || filter.Body.Span.Start.Line != 56 {
		t.Errorf("filter body = kind %v at line %d, want the unsupported body at line 56", filter.Body.Kind, filter.Body.Span.Start.Line)
	}
	if len(projection.StaticRoutes) != 2 {
		t.Fatalf("static routes = %d, want the two routes of the static protocol", len(projection.StaticRoutes))
	}
	for _, route := range projection.StaticRoutes {
		if route.Table.Value != "t_extra4" || route.Table.Origin != configmap.OriginUnsupported || route.Table.Span.Start.Line != 63 {
			t.Errorf("route %s table = %+v, want the unsupported table t_extra4 at line 63", route.Prefix.Value, route.Table)
		}
	}

	got := structurePlaces(unmodeledStructures(source.parsed, env.srv.configDir()))

	const structureFile = "bgp.d/zzz-structure.conf"
	want := []unmodeledStructure{
		{Type: "cli", Category: "cli", File: "bird.conf", Line: 3},
		{Type: "filter", Category: "filter", Name: "verizon_in", File: "bgp.d/verizon.conf", Line: 1},
		{Type: "template static", Category: "template", Subtype: "static", Name: "t_static", File: structureFile, Line: 1},
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned4", File: structureFile, Line: 9},
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned6", File: structureFile, Line: 13},
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned_mpls", File: structureFile, Line: 17},
		{Type: "protocol device", Category: "protocol", Subtype: "device", File: structureFile, Line: 21},
		{Type: "protocol direct", Category: "protocol", Subtype: "direct", Name: "lan", File: structureFile, Line: 25},
		{Type: "protocol ospf", Category: "protocol", Subtype: "ospf", Name: "area0", File: structureFile, Line: 30},
		{Type: "protocol pipe", Category: "protocol", Subtype: "pipe", Name: "to_kernel", File: structureFile, Line: 41},
		{Type: "function", Category: "function", Name: "is_v4_rpki_invalid", File: structureFile, Line: 46},
		{Type: "ipv4 table", Category: "table", Subtype: "ipv4", Name: "t_extra4", File: structureFile, Line: 50},
		{Type: "scan time", Category: "scan time", File: structureFile, Line: 52},
		{Type: "log", Category: "log", File: structureFile, Line: 54},
		{Type: "filter", Category: "filter", Name: "lab_only", File: structureFile, Line: 56},
		{Type: "table", Category: "table", Name: "t_extra4", File: structureFile, Line: 63, Rubric: rubricStatic},
		{Type: "roa4 table", Category: "table", Subtype: "roa4", Name: "r4", File: structureFile, Line: 69},
		{Type: "roa6 table", Category: "table", Subtype: "roa6", Name: "r6", File: structureFile, Line: 70},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("structures = %+v, want %+v", got, want)
	}

	rec := env.do(t, http.MethodGet, "/changes", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /changes = %d, want %d", rec.Code, http.StatusOK)
	}
	page := rec.Body.String()
	const heading = "Config structure"
	start := strings.Index(page, heading)
	if start < 0 {
		t.Fatal("the adaptive changes page does not draw the structure card")
	}
	inventory := page[start:]
	if end := strings.Index(inventory, `class="page-tabs"`); end >= 0 {
		inventory = inventory[:end]
	}

	for _, want := range []string{
		`<span class="chip">18</span>`,
		`class="mono">protocol</span>`,
		`id="structure-modal-0"`,
		`<span class="chip">1 static</span>`,
		`<span class="chip">3 kernel</span>`,
		`<span class="chip">1 device</span>`,
		`<span class="chip">1 direct</span>`,
		`<span class="chip">1 ospf</span>`,
		`<span class="chip">1 pipe</span>`,
		`<td>Tables</td>`,
		`<td>Filters and functions</td>`,
	} {
		if !strings.Contains(inventory, want) {
			t.Errorf("the structure inventory does not show %q", want)
		}
	}
	for _, target := range regexp.MustCompile(`data-structure-modal="([^"]+)"`).FindAllStringSubmatch(inventory, -1) {
		if !strings.Contains(inventory, `id="`+target[1]+`"`) {
			t.Errorf("the row opens %q, which the page does not render", target[1])
		}
	}
	structureRow(t, inventory, rubricStatic, "table")
	row := structureRow(t, inventory, rubricRPKI, "table")
	for _, table := range []string{`<span class="chip">roa4 table r4</span>`, `<span class="chip">roa6 table r6</span>`} {
		if !strings.Contains(row, table) {
			t.Errorf("the RPKI row does not show %s without opening the dialog", table)
		}
	}

	if !strings.Contains(page, `<details class="card collapse-card">`) {
		t.Error("the unchanged structure inventory should start collapsed")
	}
	if strings.Contains(page, `<details class="card collapse-card" open>`) {
		t.Error("the unchanged structure inventory should not open by default")
	}
	if !regexp.MustCompile(`class="file-entry file-[a-z]+" open>`).MatchString(page) {
		t.Error("a changed file's diff should be open in the adaptive page")
	}
	if !strings.Contains(page, `href="?tab=diff#changes-diff"`) {
		t.Error("the page should link to the per-file diff")
	}

	if !strings.Contains(inventory, `<span class="mono">function is_v4_rpki_invalid</span>`) {
		t.Error("the function dialog does not name its construct")
	}
	if !strings.Contains(inventory, "function is_v4_rpki_invalid() -&gt; bool {") {
		t.Error("the function dialog does not quote the function's own head")
	}
	if !strings.Contains(inventory, "return net ~ [ 192.0.2.0/24 ];") {
		t.Error("the function dialog does not quote the function's body")
	}
	if !strings.Contains(inventory, "log &#34;CANARY-NOT-ON-THE-CARD&#34; syslog;") {
		t.Error("the log dialog does not quote the whole statement")
	}
	if !strings.Contains(inventory, `<span class="mono">filter lab_only</span>`) {
		t.Error("the filter dialog does not name the named filter")
	}
	if !strings.Contains(inventory, "if net ~ [ 192.0.2.0/24 ] then accept;") {
		t.Error("the filter dialog does not quote the filter body")
	}
	if !strings.Contains(inventory, "bgp.d/verizon.conf:1") {
		t.Error("the filter finding does not name its file and line")
	}
	if !strings.Contains(inventory, `<span class="mono">table t_extra4</span>`) {
		t.Error("the table finding does not name the table statement")
	}
	if !strings.Contains(inventory, "table t_extra4;") {
		t.Error("the table finding does not quote the table statement")
	}
	if !strings.Contains(inventory, "bgp.d/zzz-structure.conf:63") {
		t.Error("the table finding does not name its file and line")
	}
	if !strings.Contains(inventory, `password &#34;********&#34;;`) {
		t.Error("the OSPF dialog should quote the block with its password masked")
	}
	if strings.Contains(page, "CANARY-SECRET-NOT-ON-THE-PAGE") {
		t.Error("an unmasked session password reached the page")
	}

	finding := inventory[strings.Index(inventory, `<span class="mono">protocol kernel learned4</span>`):]
	if end := strings.Index(finding, "</details>"); end >= 0 {
		finding = finding[:end]
	}
	anchor := regexp.MustCompile(`href="\?tab=config#candidate-line-(\d+)"`).FindStringSubmatch(finding)
	if anchor == nil {
		t.Fatal("the protocol finding links to no line in the candidate")
	}
	line := regexp.MustCompile(`id="candidate-line-` + anchor[1] + `">([^<]*)</span>`).FindStringSubmatch(page)
	if line == nil {
		t.Fatalf("the candidate renders no line %s", anchor[1])
	}
	if got := strings.TrimSpace(line[1]); got != "protocol kernel learned4 {" {
		t.Errorf("candidate line %s = %q, want the protocol's head", anchor[1], got)
	}
}

func TestStructureInventoryGroupsConstructsByKind(t *testing.T) {
	findings := []unmodeledStructure{
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned4"},
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned6"},
		{Type: "protocol kernel", Category: "protocol", Subtype: "kernel", Name: "learned_mpls"},
		{Type: "protocol device", Category: "protocol", Subtype: "device"},
		{Type: "protocol direct", Category: "protocol", Subtype: "direct", Name: "lan"},
		{Type: "function", Category: "function", Name: "is_v4_rpki_invalid"},
		{Type: "scan time", Category: "scan time"},
	}
	got := groupStructures(findings)
	want := structureCategories{
		{Rubric: rubricProtocols, Label: "protocol", Subtypes: []structureSubtype{
			{Label: "kernel", Count: 3},
			{Label: "device", Count: 1},
			{Label: "direct", Count: 1},
		}, Findings: findings[:5]},
		{Rubric: rubricFilters, Label: "function", Findings: findings[5:6]},
		{Rubric: rubricSettings, Label: "scan time", Findings: findings[6:]},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("categories = %+v, want %+v", got, want)
	}
	if total := got.Total(); total != 7 {
		t.Errorf("total = %d, want 7 constructs, not 3 kinds", total)
	}
	if label := findings[5].Label(); label != "function is_v4_rpki_invalid" {
		t.Errorf("finding label = %q, want the kind and the name", label)
	}
	if !slices.Equal(got[0].Findings, findings[:5]) {
		t.Error("the protocol findings should keep the order the files were read in")
	}
}

func TestStructureRubricPlacesKindsByProvenType(t *testing.T) {
	findings := []unmodeledStructure{
		{Category: "scan time"},
		{Category: "protocol", Subtype: "ospf"},
		{Category: "table", Subtype: "roa4"},
		{Category: "protocol", Subtype: "static"},
		{Category: "table", Subtype: "ipv4"},
		{Category: "filter"},
		{Category: "statement"},
	}
	var got []string
	for _, category := range groupStructures(findings) {
		got = append(got, category.Rubric+"/"+category.Label)
	}
	want := []string{
		"Static routes/protocol", "RPKI/table", "Routing protocols/protocol",
		"Tables/table", "Filters and functions/filter", "Router settings/scan time",
		"Other/statement",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rubric rows = %v, want %v", got, want)
	}
}

func TestMaskedStructureCodeMasksSecretsAndWithholdsBrokenText(t *testing.T) {
	source := "protocol kernel learned4 {\n\tpassword \"lab-secret\";\n}\n"
	span := birdcfg.Span{End: birdcfg.Position{Offset: len(source)}}
	want := "protocol kernel learned4 {\n\tpassword \"********\";\n}\n"
	if got := maskedStructureCode(source, span); got != want {
		t.Errorf("code = %q, want the construct with the secret masked", got)
	}

	// A construct that does not lex keeps no code: without a known extent of the
	// secret, nothing of it may reach the page.
	broken := "protocol kernel learned4 {\n\tpassword \"lab-secret\n"
	span = birdcfg.Span{End: birdcfg.Position{Offset: len(broken)}}
	if got := maskedStructureCode(broken, span); got != "" {
		t.Errorf("code = %q, want nothing for an unmaskable construct", got)
	}
}

func TestChangesAPIWithholdsUnmodeledStructures(t *testing.T) {
	env := structureEnv(t)
	rec := env.do(t, http.MethodGet, "/api/changes", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/changes = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, absent := range []string{
		`"structures"`, `"Structures"`, "protocol ospf", "to_kernel",
		"CANARY-SECRET-NOT-ON-THE-PAGE", "is_v4_rpki_invalid",
	} {
		if strings.Contains(body, absent) {
			t.Errorf("the change state carries %q", absent)
		}
	}
}

func TestRemoteChangesPageHasNoStructureCard(t *testing.T) {
	target := newApplyCommandTarget(t, false, 0)
	env := newCentralApplyEnv(t, target.server.URL)

	rec := env.do(t, http.MethodGet, "/changes")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /changes = %d, want %d", rec.Code, http.StatusOK)
	}
	page := rec.Body.String()
	if !strings.Contains(page, "remote_orphan_a") || !strings.Contains(page, "Adaptive") {
		t.Fatal("the remote adaptive changes page did not render")
	}
	if strings.Contains(page, "Config structure") {
		t.Error("the remote page draws a structure card the target never sent")
	}
}

func TestStructureInventoryStartsCollapsedWithNothingChanged(t *testing.T) {
	view := changesView{
		Active:     "changes",
		ConfigMode: store.ConfigModeAdaptive,
		Structures: structureCategories{{
			Rubric:   rubricStatic,
			Label:    "table",
			Findings: []unmodeledStructure{{Type: "table", Name: "t_static", File: "bgp.d/zzz-structure.conf", Line: 3}},
		}},
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "changes.html", view); err != nil {
		t.Fatalf("render the changes page: %v", err)
	}
	page := buf.String()
	if !strings.Contains(page, `<details class="card collapse-card">`) {
		t.Fatal("the structure inventory should start collapsed")
	}
	if strings.Contains(page, `<details class="card collapse-card" open>`) {
		t.Error("the structure inventory opens by default when nothing changed")
	}
}
