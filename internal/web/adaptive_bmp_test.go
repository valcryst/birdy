package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptiveBMPConf = `router id 10.99.0.1;

protocol bmp collector {
  station address ip 198.51.100.10 port 1790;
  monitoring rib in pre_policy;
  monitoring rib in post_policy;
  tx buffer limit 64;
}

protocol bmp stand_by {
  station address ip 198.51.100.11 port 1791;
}
`

func adaptiveBMPEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveBMPConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

func TestAdaptiveBMPEditStagesStationFieldsAndKeepsMonitoring(t *testing.T) {
	env := adaptiveBMPEnv(t)
	if _, err := env.store.CreateBMPStation(store.BMPStation{
		Name: "native_only", Address: "203.0.113.1", Port: 1790, Enabled: true,
	}); err != nil {
		t.Fatalf("seed the native station: %v", err)
	}

	page := env.do(t, "GET", "/bmp", nil).Body.String()
	row := tableRowNaming(t, page, "collector")
	for _, want := range []string{"198.51.100.10", ":1790", "pre-policy", "post-policy", "64 MB"} {
		if !strings.Contains(row, want) {
			t.Errorf("the station row does not show %q: %s", want, row)
		}
	}
	if strings.Contains(page, "native_only") {
		t.Error("the adaptive page carries a name only the native model holds")
	}
	if !strings.Contains(page, `href="/bmp/new"`) {
		t.Error("the page should offer adding a station")
	}
	if strings.Contains(page, "Declared at") {
		t.Error("the page should not claim where a station is declared")
	}

	const editPath = "/bmp/collector/edit"
	form := env.do(t, "GET", editPath, nil).Body.String()
	for _, want := range []string{
		`value="198.51.100.10"`, `value="1790"`, `value="64"`,
		"Monitor pre-policy RIB", "Monitor post-policy RIB",
		"birdy stages no monitoring change",
	} {
		if !strings.Contains(form, want) {
			t.Errorf("the edit form does not show %q", want)
		}
	}
	if strings.Contains(form, `name="name"`) {
		t.Error("the name addresses the block and must not be an editable field")
	}

	rec := postAdaptiveForm(t, env, editPath, url.Values{
		"address": {"198.51.100.20"}, "port": {"1792"}, "txBufferLimit": {"128"},
	})
	assertSeeOther(t, rec, "edit")
	if flash := flashOf(rec); !strings.Contains(flash, "Saved a pending change to collector") {
		t.Errorf("flash = %q", flash)
	}
	draft := storedDraft(t, env)
	if len(draft.Changes.BMPStations) != 1 {
		t.Fatalf("staged stations = %+v, want one change", draft.Changes.BMPStations)
	}
	change := draft.Changes.BMPStations[0]
	if change.Name != "collector" || change.Kind != configmap.ChangeUpdate ||
		change.Address == nil || *change.Address != "198.51.100.20" ||
		change.Port == nil || *change.Port != 1792 ||
		change.TxBufferLimit == nil || *change.TxBufferLimit != 128 {
		t.Fatalf("staged change = %+v", change)
	}
	const edited = `router id 10.99.0.1;

protocol bmp collector {
  station address ip 198.51.100.20 port 1792;
  monitoring rib in pre_policy;
  monitoring rib in post_policy;
  tx buffer limit 128;
}

protocol bmp stand_by {
  station address ip 198.51.100.11 port 1791;
}
`
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", edited)
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveBMPConf {
		t.Error("the save wrote a config file")
	}
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 1: BMP station collector updated" {
		t.Errorf("event = %q", event.Message)
	}
	changes := env.do(t, "GET", "/changes", nil).Body.String()
	for _, want := range []string{"198.51.100.20", "tx buffer limit 128"} {
		if !strings.Contains(changes, want) {
			t.Errorf("the changes page does not show the staged BMP change %q", want)
		}
	}

	form = env.do(t, "GET", editPath, nil).Body.String()
	for _, want := range []string{`value="198.51.100.20"`, `value="1792"`, `value="128"`} {
		if !strings.Contains(form, want) {
			t.Errorf("the form does not show the staged value %q", want)
		}
	}
	rec = postAdaptiveForm(t, env, editPath, url.Values{
		"address": {"198.51.100.20"}, "port": {"1792"}, "txBufferLimit": {"128"},
	})
	if !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
	if after := storedDraft(t, env); after.Revision != 1 {
		t.Errorf("the unchanged save moved the draft to revision %d", after.Revision)
	}

	rec = postAdaptiveForm(t, env, editPath, url.Values{
		"address": {"collector.example.com"}, "port": {"1792"}, "txBufferLimit": {"128"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not a hostname") {
		t.Errorf("a hostname was not refused: code=%d", rec.Code)
	}
	rec = postAdaptiveForm(t, env, editPath, url.Values{
		"address": {"198.51.100.20"}, "port": {"1792"}, "txBufferLimit": {"0"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "at least 1 MB") {
		t.Errorf("a tx buffer of zero was not refused: code=%d", rec.Code)
	}
	if after := storedDraft(t, env); after.Revision != 1 {
		t.Errorf("a refused save moved the draft to revision %d", after.Revision)
	}
}

func TestAdaptiveBMPDeleteStagesOnlyAddressableStations(t *testing.T) {
	t.Run("removal", func(t *testing.T) {
		env := adaptiveBMPEnv(t)
		rec := env.do(t, "POST", "/bmp/collector/delete",
			url.Values{"draftView": {shownDraftView(t, env, "/bmp/collector/edit")}})
		assertSeeOther(t, rec, "delete")
		if flash := flashOf(rec); !strings.Contains(flash, "Staged the removal of collector") {
			t.Errorf("flash = %q", flash)
		}
		draft := storedDraft(t, env)
		if len(draft.Changes.BMPStations) != 1 {
			t.Fatalf("staged stations = %+v, want one change", draft.Changes.BMPStations)
		}
		if change := draft.Changes.BMPStations[0]; change.Name != "collector" || change.Kind != configmap.ChangeDelete {
			t.Fatalf("staged change = %+v", change)
		}
		const removed = `router id 10.99.0.1;

protocol bmp stand_by {
  station address ip 198.51.100.11 port 1791;
}
`
		assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", removed)
		if got := readAdaptiveFile(t, env.confPath); got != adaptiveBMPConf {
			t.Error("the delete wrote a config file")
		}
		if event := newestEvent(t, env); event.Message !=
			"saved pending config draft revision 1: BMP station collector removed" {
			t.Errorf("event = %q", event.Message)
		}
	})

	t.Run("ambiguous block", func(t *testing.T) {
		env := localPeerEnv(t)
		writeAdaptiveFile(t, env.confPath, `router id 10.99.0.1;

protocol bmp duplicate {
  station address ip 198.51.100.10 port 1790;
}

protocol bmp duplicate {
  station address ip 198.51.100.11 port 1790;
}

protocol bmp live_one {
  station address ip 198.51.100.12 port 1790;
}
`)
		adoptAdaptiveConfig(t, env)

		page := env.do(t, "GET", "/bmp", nil).Body.String()
		row := tableRowNaming(t, page, "duplicate")
		if !strings.Contains(row, "read-only") || strings.Contains(row, "/delete") {
			t.Errorf("the duplicated station must stay read-only: %s", row)
		}
		rec := env.do(t, "POST", "/bmp/duplicate/delete",
			url.Values{"draftView": {shownDraftView(t, env, "/bmp")}})
		if !strings.Contains(flashOf(rec), "more than once") {
			t.Errorf("the removal of a duplicated station was not refused: flash=%q", flashOf(rec))
		}
		if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
			t.Errorf("a refused removal left a draft: ok=%v err=%v", ok, err)
		}
	})

	t.Run("unnamed block", func(t *testing.T) {
		env := localPeerEnv(t)
		writeAdaptiveFile(t, env.confPath, `router id 10.99.0.1;

protocol bmp {
  station address ip 198.51.100.13 port 1790;
  tx buffer limit 32;
}

protocol bmp named {
  station address ip 198.51.100.14 port 1791;
}
`)
		adoptAdaptiveConfig(t, env)

		page := env.do(t, "GET", "/bmp", nil).Body.String()
		row := tableRowNaming(t, page, "unnamed")
		if !strings.Contains(row, `href="/bmp/@/edit"`) {
			t.Errorf("the unnamed station carries no edit link: %s", row)
		}
		if !strings.Contains(row, `action="/bmp/@/delete"`) {
			t.Errorf("the unnamed station carries no delete control: %s", row)
		}
		form := env.do(t, "GET", "/bmp/@/edit", nil).Body.String()
		if !strings.Contains(form, `action="/bmp/@/edit"`) || !strings.Contains(form, "no protocol name") {
			t.Errorf("the unnamed edit form does not address the block: %s", form)
		}

		rec := env.do(t, "POST", "/bmp/@/delete",
			url.Values{"draftView": {shownDraftView(t, env, "/bmp/@/edit")}})
		assertSeeOther(t, rec, "delete the unnamed station")
		if flash := flashOf(rec); !strings.Contains(flash, "Staged the removal of the unnamed protocol bmp block") {
			t.Errorf("flash = %q", flash)
		}
		draft := storedDraft(t, env)
		if len(draft.Changes.BMPStations) != 1 {
			t.Fatalf("staged stations = %+v, want one change", draft.Changes.BMPStations)
		}
		if change := draft.Changes.BMPStations[0]; change.Name != "" || change.Kind != configmap.ChangeDelete {
			t.Fatalf("staged change = %+v, want the unnamed block's removal", change)
		}
		candidate := writtenCandidateContent(t, env, draft.Changes, "bird.conf")
		if strings.Contains(candidate, "protocol bmp {") {
			t.Errorf("the candidate still declares the unnamed block:\n%s", candidate)
		}
		if !strings.Contains(candidate, "protocol bmp named") {
			t.Errorf("the candidate dropped the named station:\n%s", candidate)
		}
		if event := newestEvent(t, env); event.Message !=
			"saved pending config draft revision 1: unnamed BMP station removed" {
			t.Errorf("event = %q", event.Message)
		}
	})
}

func TestAdaptiveBMPCreateStagesANewBlock(t *testing.T) {
	env := adaptiveBMPEnv(t)

	form := env.do(t, "GET", "/bmp/new", nil).Body.String()
	for _, want := range []string{
		`action="/bmp/new"`, `name="name"`, `value="1790"`,
		`name="monitorPre" checked`, `name="monitorPost" checked`, "Stage new station",
	} {
		if !strings.Contains(form, want) {
			t.Errorf("the create form does not show %q", want)
		}
	}
	for _, unwanted := range []string{`name="description"`, `name="enabled"`} {
		if strings.Contains(form, unwanted) {
			t.Errorf("the create form offers %q, which the config files do not carry", unwanted)
		}
	}

	rec := postAdaptiveForm(t, env, "/bmp/new", url.Values{
		"name": {"new_collector"}, "address": {"198.51.100.30"}, "port": {"1790"},
		"txBufferLimit": {"128"}, "monitorPre": {"on"},
	})
	assertSeeOther(t, rec, "create")
	if flash := flashOf(rec); !strings.Contains(flash, "Staged a new BMP station new_collector") {
		t.Errorf("flash = %q", flash)
	}
	draft := storedDraft(t, env)
	if len(draft.Changes.BMPStations) != 1 {
		t.Fatalf("staged stations = %+v, want one change", draft.Changes.BMPStations)
	}
	change := draft.Changes.BMPStations[0]
	if change.Name != "new_collector" || change.Kind != configmap.ChangeCreate ||
		change.Address == nil || *change.Address != "198.51.100.30" ||
		change.Port == nil || *change.Port != 1790 ||
		change.TxBufferLimit == nil || *change.TxBufferLimit != 128 ||
		change.PrePolicy == nil || !*change.PrePolicy ||
		change.PostPolicy == nil || *change.PostPolicy {
		t.Fatalf("staged change = %+v", change)
	}
	const created = adaptiveBMPConf + `
protocol bmp new_collector {
  station address ip 198.51.100.30 port 1790;
  monitoring rib in pre_policy;
  tx buffer limit 128;
}
`
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", created)
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveBMPConf {
		t.Error("the create wrote a config file")
	}
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 1: BMP station new_collector created" {
		t.Errorf("event = %q", event.Message)
	}
	changes := env.do(t, "GET", "/changes", nil).Body.String()
	if !strings.Contains(changes, "protocol bmp new_collector") {
		t.Error("the changes page does not show the staged block")
	}
	stations, err := env.store.ListBMPStations()
	if err != nil {
		t.Fatal(err)
	}
	if len(stations) != 0 {
		t.Errorf("the create wrote the native model: %+v", stations)
	}
}

func TestAdaptiveBMPCreateRefusesANameTheConfigDeclares(t *testing.T) {
	env := adaptiveBMPEnv(t)
	rec := postAdaptiveForm(t, env, "/bmp/new", url.Values{
		"name": {"collector"}, "address": {"198.51.100.30"}, "port": {"1790"}, "monitorPost": {"on"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "already declares this name") {
		t.Fatalf("a declared name: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused create left a draft: ok=%v err=%v", ok, err)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveBMPConf {
		t.Error("the refused create wrote a config file")
	}
}

func TestAdaptiveBMPDoesNotUseTheNativeModel(t *testing.T) {
	env := adaptiveBMPEnv(t)
	if _, err := env.store.CreateBMPStation(store.BMPStation{
		Name: "native_only", Address: "203.0.113.1", Port: 1790, Enabled: true,
	}); err != nil {
		t.Fatalf("seed the native station: %v", err)
	}

	if rec := env.do(t, "GET", "/bmp/native_only/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a native name on the adaptive form: code=%d, want 404", rec.Code)
	}
	if rec := env.do(t, "POST", "/bmp/native_only/delete",
		url.Values{"draftView": {shownDraftView(t, env, "/bmp/collector/edit")}}); rec.Code != http.StatusNotFound {
		t.Errorf("a native name on the adaptive delete: code=%d, want 404", rec.Code)
	}
	if got := readAdaptiveFile(t, env.confPath); got != adaptiveBMPConf {
		t.Error("an adaptive request wrote the config file")
	}
}
