package web

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// structureConfig holds one construct per model gap the card reports, plus a
// string literal no report may quote.
const structureConfig = `template static t_static {
	ipv4;
}

template bgp peering {
	neighbor 192.0.2.1 as 64500;
}

protocol ospf area0 {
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

ipv4 table t_extra4;

persist;

scan time 30;

log "CANARY-NOT-ON-THE-CARD" syslog;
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

func TestAdaptiveStructuresReportUnmodeledTopLevelConstructs(t *testing.T) {
	env := structureEnv(t)
	// A define at the top of the entry file moves the cli line; the card must stay on disk.
	saveTestDraft(t, env, localDrafts(t, env), configmap.Draft{PrefixSets: []configmap.SetDraft{{
		Name: "zz_test_prefixes", Kind: configmap.ChangeCreate, Entries: []string{"192.0.2.0/24"},
	}}})
	source, err := env.srv.readAdaptiveConfig()
	if err != nil {
		t.Fatalf("readAdaptiveConfig: %v", err)
	}
	got := unmodeledStructures(source.parsed, env.srv.configDir())

	const structureFile = "bgp.d/zzz-structure.conf"
	want := []unmodeledStructure{
		{Type: "cli", File: "bird.conf", Line: 3},
		{Type: "template static", Name: "t_static", File: structureFile, Line: 1},
		{Type: "protocol ospf", Name: "area0", File: structureFile, Line: 9},
		{Type: "protocol pipe", Name: "to_kernel", File: structureFile, Line: 19},
		{Type: "ipv4 table", Name: "t_extra4", File: structureFile, Line: 24},
		{Type: "persist", File: structureFile, Line: 26},
		{Type: "scan time", File: structureFile, Line: 28},
		{Type: "log", File: structureFile, Line: 30},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("structures = %+v, want %+v", got, want)
	}

	rec := env.do(t, http.MethodGet, "/changes", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /changes = %d, want %d", rec.Code, http.StatusOK)
	}
	page := rec.Body.String()
	const heading = "Structure birdy's model does not carry"
	if !strings.Contains(page, heading) {
		t.Fatal("the adaptive changes page does not draw the structure card")
	}
	if !strings.Contains(page, "CANARY-NOT-ON-THE-CARD") {
		t.Fatal("the candidate tab should carry the fixture's string literal")
	}
	card := page[strings.Index(page, heading):]
	if end := strings.Index(card, "</table>"); end >= 0 {
		card = card[:end]
	}
	for _, want := range []string{"template static", "t_static", structureFile + ":1", "scan time", "bird.conf:3"} {
		if !strings.Contains(card, want) {
			t.Errorf("the structure card does not show %q", want)
		}
	}
	if strings.Contains(card, "bird.conf:4") {
		t.Error("the structure card follows the draft's line numbers instead of the files on disk")
	}
	if strings.Contains(card, "CANARY") {
		t.Error("the structure card quotes a string literal from the config")
	}
}

func TestChangesAPIWithholdsUnmodeledStructures(t *testing.T) {
	env := structureEnv(t)
	rec := env.do(t, http.MethodGet, "/api/changes", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/changes = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, absent := range []string{`"structures"`, `"Structures"`, "protocol ospf", "to_kernel"} {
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
	if strings.Contains(page, "Structure birdy's model does not carry") {
		t.Error("the remote page draws a structure card the target never sent")
	}
}
