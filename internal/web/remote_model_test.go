package web

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/federation"
	"github.com/floreabogdan/birdy/internal/store"
)

const remoteModelToken = "mmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmm"

// Named so a rendered page can only show objects from the instance that produced it.
type modelFixture struct {
	prefixSet, asSet, asSetSource, community, policy, route, nextHop, template string
	templateImport, templateExport, templatePeer                               string
}

var (
	targetModel = modelFixture{
		prefixSet: "TARGET_PREFIXES", asSet: "TARGET_AS_SET", asSetSource: "AS-TARGET",
		community: "target_community", policy: "target_policy",
		route: "203.0.113.0/24", nextHop: "192.0.2.1", template: "TARGET_TEMPLATE",
		templateImport: "TARGET_TEMPLATE_IN", templateExport: "TARGET_TEMPLATE_OUT",
		templatePeer: "TARGET_TEMPLATE_PEER",
	}
	centralModel = modelFixture{
		prefixSet: "CENTRAL_PREFIXES", asSet: "AS_CENTRAL", asSetSource: "AS-CENTRAL",
		community: "central_community", policy: "central_policy",
		route: "198.18.0.0/15", nextHop: "198.19.0.1", template: "CENTRAL_TEMPLATE",
		templateImport: "CENTRAL_TEMPLATE_IN", templateExport: "CENTRAL_TEMPLATE_OUT",
		templatePeer: "CENTRAL_TEMPLATE_PEER",
	}
)

func seedModelFixture(t *testing.T, env *testEnv, f modelFixture) {
	t.Helper()
	setID, err := env.store.CreatePrefixSet(store.PrefixSet{
		Name: f.prefixSet, Family: store.FamilyV4,
		Entries: []store.PrefixEntry{{Prefix: "10.0.0.0/8"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	asSetID, err := env.store.CreateASSet(store.ASSet{
		Name: f.asSet, Source: f.asSetSource, Entries: []store.ASNRange{{Low: 64500, High: 64500}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateCommunityDef(store.CommunityDef{Name: f.community, A: 65535, B: 666}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreatePolicy(store.Policy{
		Name: f.policy, Direction: store.DirImport, DefaultRoute: store.DefaultReject,
		BogonASNs: store.BogonASNsAll, ROV: store.ROVOff,
		AcceptOnlySetID: sql.NullInt64{Int64: setID, Valid: true},
		OriginASSetID:   sql.NullInt64{Int64: asSetID, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateStaticRoute(store.StaticRoute{
		Prefix: f.route, Action: store.StaticVia, NextHop: f.nextHop, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	templateImportID, err := env.store.CreatePolicy(store.Policy{
		Name: f.templateImport, Direction: store.DirImport, DefaultRoute: store.DefaultReject,
		BogonASNs: store.BogonASNsAll, ROV: store.ROVOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	templateExportID, err := env.store.CreatePolicy(store.Policy{
		Name: f.templateExport, Direction: store.DirExport, AnnounceFromCustomer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	templateID, err := env.store.CreatePeerTemplate(store.PeerTemplate{
		Name: f.template, Role: store.RoleIXPeer, ImportLimit: 2000, ImportLimitAction: "restart",
		EnforceFirstAS: true,
	}, []int64{templateImportID}, []int64{templateExportID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreatePeer(store.Peer{
		Name: f.templatePeer, Role: store.RoleIXPeer, NeighborIP: "192.0.2.2", RemoteASN: 64500,
		Enabled: true, Password: "template-peer-secret",
		TemplateID: sql.NullInt64{Int64: templateID, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
}

func remoteModelGet(t *testing.T, env *testEnv, path string, instance int64) string {
	t.Helper()
	rec := remoteSelectedAPI(t, env, path, instance)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s (instance %d): %d %s", path, instance, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func remoteSelectedAPI(t *testing.T, env *testEnv, path string, instance int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(env.cookie)
	if instance != 0 {
		req.AddCookie(&http.Cookie{Name: instanceCookieName, Value: fmt.Sprint(instance)})
	}
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)
	return rec
}

func seedExtraPolicies(t *testing.T, env *testEnv, imports, exports int) {
	t.Helper()
	for i := 1; i <= imports; i++ {
		if _, err := env.store.CreatePolicy(store.Policy{
			Name: fmt.Sprintf("paged_import_%d", i), Direction: store.DirImport,
			DefaultRoute: store.DefaultReject, BogonASNs: store.BogonASNsAll, ROV: store.ROVOff,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= exports; i++ {
		if _, err := env.store.CreatePolicy(store.Policy{
			Name: fmt.Sprintf("paged_export_%d", i), Direction: store.DirExport,
			AnnounceFromCustomer: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func countPoliciesByDirection(t *testing.T, env *testEnv) (imports, exports int) {
	t.Helper()
	policies, err := env.store.ListPolicies()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range policies {
		if p.IsImport() {
			imports++
			continue
		}
		exports++
	}
	return imports, exports
}

func TestRemoteModelPagesRenderTheTargetsLibraryWithoutWrites(t *testing.T) {
	// The two instances disagree about IRR expansion on purpose, so the page has to report the target's setting.
	enableBgpq4 := func(c *Config) { c.Bgpq4Bin = "bgpq4-not-installed" }
	target := newTestEnv(t, true)
	if err := target.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(remoteModelToken)); err != nil {
		t.Fatal(err)
	}
	seedModelFixture(t, target, targetModel)
	seedExtraPolicies(t, target, 4, 4)
	targetSrv := httptest.NewServer(target.srv)
	defer targetSrv.Close()

	central := newTestEnv(t, false, enableBgpq4)
	seedModelFixture(t, central, centralModel)
	id, err := central.store.CreateInstance("Edge 7", targetSrv.URL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}

	pages := []struct {
		path        string
		shows       []string
		writes      []string
		targetForms []string
		local       []string
		controls    []string
		also        func(t *testing.T, remote, local string)
	}{
		{
			path:        "/policies",
			shows:       []string{"target_policy", "only TARGET_PREFIXES"},
			writes:      []string{`href="/policies/new?direction=import"`, `class="row-actions"`},
			targetForms: []string{`href="/policies/target_policy/edit"`, `action="/policies/target_policy/delete"`},
			local:       []string{"central_policy", "only CENTRAL_PREFIXES"},
			also: func(t *testing.T, _, _ string) {
				importTotal, exportTotal := countPoliciesByDirection(t, target)
				if importTotal == exportTotal {
					t.Fatalf("fixture: %d imports and %d exports; the page has to show two distinct totals", importTotal, exportTotal)
				}
				paged := remoteModelGet(t, central, "/policies?limit=2&eoffset=2", id)
				for _, want := range []string{
					"IMPORT_DEFAULT_ONLY", "EXPORT_FULL_TABLE", "EXPORT_OWN",
					fmt.Sprintf("rows 1\u20132 of %d", importTotal),
					fmt.Sprintf("rows 3\u20134 of %d", exportTotal),
					`href="/policies?eoffset=2&amp;limit=2&amp;offset=2"`,
					`href="/policies?eoffset=0&amp;limit=2"`,
				} {
					if !strings.Contains(paged, want) {
						t.Errorf("the paged policy page does not show %q", want)
					}
				}
				for _, unwanted := range []string{"IMPORT_SANITY_PRIVATE_AS", "EXPORT_DEFAULT_ONLY", "EXPORT_DOWNSTREAM"} {
					if strings.Contains(paged, unwanted) {
						t.Errorf("the paged policy page still shows %q", unwanted)
					}
				}
			},
		},
		{
			path:        "/library/prefix-sets",
			shows:       []string{"TARGET_PREFIXES", `<td class="num mono">1</td>`, "1 policy"},
			writes:      []string{`href="/library/prefix-sets/new"`, `class="row-actions"`},
			targetForms: []string{`action="/library/prefix-sets/TARGET_PREFIXES/toggle"`, `action="/library/prefix-sets/TARGET_PREFIXES/delete"`},
			local:       []string{"CENTRAL_PREFIXES"},
			controls:    []string{`action="/library/prefix-sets/CENTRAL_PREFIXES/toggle"`},
		},
		{
			path:        "/library/as-sets",
			shows:       []string{"TARGET_AS_SET", "AS-TARGET", "1 policy"},
			writes:      []string{`href="/library/as-sets/new"`, `class="row-actions"`},
			targetForms: []string{`action="/library/as-sets/TARGET_AS_SET/refresh"`, `action="/library/as-sets/TARGET_AS_SET/delete"`},
			local:       []string{"AS_CENTRAL", "Give a set its AS-SET name"},
			controls:    []string{`action="/library/as-sets/AS_CENTRAL/refresh"`},
			also: func(t *testing.T, remote, _ string) {
				if !strings.Contains(remote, "--bgpq4 bgpq4") {
					t.Error("the remote AS-set page does not describe the target's IRR setup")
				}
				api := remoteModelGet(t, central, "/api/model/as-sets", id)
				if !strings.Contains(api, `"bgpq4":false`) {
					t.Errorf("the relayed AS-set model carries this instance's bgpq4 setting: %s", api)
				}
			},
		},
		{
			path:        "/library/communities",
			shows:       []string{"target_community", "(65535, 666)"},
			writes:      []string{`href="/library/communities/new"`, `class="row-actions"`},
			targetForms: []string{`href="/library/communities/target_community/edit"`, `action="/library/communities/target_community/delete"`},
			local:       []string{"central_community"},
		},
		{
			path:        "/library/static-routes",
			shows:       []string{"203.0.113.0/24", "192.0.2.1"},
			writes:      []string{`href="/library/static-routes/new"`, `class="row-actions"`},
			targetForms: []string{`action="/library/static-routes/`},
			local:       []string{"198.18.0.0/15"},
		},
		{
			path:        "/peers/templates",
			shows:       []string{targetModel.template, "IX peer", "2,000", "first AS"},
			writes:      []string{`href="/peers/templates/new"`, `class="row-actions"`},
			targetForms: []string{`href="/peers/templates/` + targetModel.template + `/edit"`, `action="/peers/templates/` + targetModel.template + `/delete"`},
			local:       []string{centralModel.template, centralModel.templateImport, centralModel.templateExport},
			also: func(t *testing.T, remote, local string) {
				for _, chain := range []string{targetModel.templateImport, targetModel.templateExport} {
					if !strings.Contains(remote, chain) {
						t.Errorf("the remote page does not show the template's chain %q", chain)
					}
				}
				usage, err := target.store.TemplateUsage()
				if err != nil {
					t.Fatal(err)
				}
				linked, err := target.store.GetPeerTemplateByName(targetModel.template)
				if err != nil {
					t.Fatal(err)
				}
				if got := usage[linked.ID]; got != 1 {
					t.Fatalf("fixture: the target counts %d peers for %s, want 1", got, targetModel.template)
				}
				const badge = `<span class="badge badge-warning">1 peer</span>`
				if got := strings.Count(remote, badge); got != 1 {
					t.Errorf("the remote page shows the usage badge %q %d times, want exactly 1", badge, got)
				}
				if strings.Contains(remote, `href="/peers?template=`) {
					t.Error("the remote page links the usage badge to this instance's peer filter")
				}
				want := `<a href="/peers?template=` + centralModel.template + `">` + badge + `</a>`
				if !strings.Contains(local, want) {
					t.Errorf("the local page does not link its usage count to the peer filter: want %s", want)
				}
				if strings.Contains(remote, "template-peer-secret") {
					t.Error("the remote page carries the linked peer's session password")
				}
				for _, instruction := range []string{"Save as template", "<strong>Add peer</strong>"} {
					if strings.Contains(remote, instruction) {
						t.Errorf("the remote page still carries the local instruction %q", instruction)
					}
					if !strings.Contains(local, instruction) {
						t.Errorf("the local page lost the instruction %q", instruction)
					}
				}
			},
		},
	}
	for _, page := range pages {
		t.Run(page.path, func(t *testing.T) {
			remote := remoteModelGet(t, central, page.path, id)
			for _, want := range page.shows {
				if !strings.Contains(remote, want) {
					t.Errorf("the remote page does not show %q from the target", want)
				}
			}
			if !strings.Contains(remote, "Read-only view") {
				t.Error("the remote page does not say it is a read-only view")
			}
			if !strings.Contains(remote, `data-remote="true"`) {
				t.Error("the remote page does not mark its body as remote")
			}
			for _, forbidden := range page.writes {
				if strings.Contains(remote, forbidden) {
					t.Errorf("the remote page carries the write affordance %q", forbidden)
				}
			}
			for _, forbidden := range page.targetForms {
				if strings.Contains(remote, forbidden) {
					t.Errorf("the remote page carries the write affordance %q", forbidden)
				}
			}
			for _, forbidden := range page.local {
				if strings.Contains(remote, forbidden) {
					t.Errorf("the remote page carries %q, which belongs to this instance", forbidden)
				}
			}

			local := remoteModelGet(t, central, page.path, 0)
			for _, want := range page.local {
				if !strings.Contains(local, want) {
					t.Errorf("the local page lost %q", want)
				}
			}
			for _, want := range page.writes {
				if !strings.Contains(local, want) {
					t.Errorf("the local page lost the write affordance %q", want)
				}
			}
			for _, want := range page.controls {
				if !strings.Contains(local, want) {
					t.Errorf("the local page lost the local-only control %q", want)
				}
			}
			if page.also != nil {
				page.also(t, remote, local)
			}
			if strings.Contains(local, "Read-only view") {
				t.Error("the local page claims to be a read-only remote view")
			}
			if strings.Contains(local, `data-remote="true"`) {
				t.Error("the local page marks its body as remote")
			}
		})
	}
}

func TestRemoteModelKeepsTemplateOnlyPolicyUsage(t *testing.T) {
	const templateHeld = "TEMPLATE_HELD_POLICY"

	target := newTestEnv(t, false)
	if err := target.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(remoteModelToken)); err != nil {
		t.Fatal(err)
	}
	policyID, err := target.store.CreatePolicy(store.Policy{
		Name: templateHeld, Direction: store.DirImport, DefaultRoute: store.DefaultReject,
		BogonASNs: store.BogonASNsAll, ROV: store.ROVOff,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.store.CreatePeerTemplate(store.PeerTemplate{
		Name: "edge_template", Role: store.RoleUpstream,
	}, []int64{policyID}, nil); err != nil {
		t.Fatal(err)
	}
	targetSrv := httptest.NewServer(target.srv)
	defer targetSrv.Close()

	central := newTestEnv(t, false)
	id, err := central.store.CreateInstance("Edge 8", targetSrv.URL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}

	page := remoteModelGet(t, central, "/policies", id)
	const badge = `<span class="badge badge-warning">1 template</span>`
	if got := strings.Count(page, badge); got != 1 {
		t.Errorf("the remote policy page shows %q %d times, want exactly 1", badge, got)
	}
	api := remoteModelGet(t, central, "/api/model/policies", id)
	if want := fmt.Sprintf(`"templateUse":{"%d":1}`, policyID); !strings.Contains(api, want) {
		t.Errorf("the relayed policy model does not carry %q: %s", want, api)
	}
}

func TestRemoteModelRefusesAnIncompleteEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name  string
		page  string
		api   string
		body  string
		local string
	}{
		{name: "null", page: "/policies", api: "/api/model/policies", body: `null`, local: "central_policy"},
		{name: "empty object", page: "/policies", api: "/api/model/policies", body: `{}`, local: "central_policy"},
		{name: "unrelated object", page: "/policies", api: "/api/model/policies", body: `{"protocols":[],"sessionCounters":{}}`, local: "central_policy"},
		{name: "wrong type", page: "/policies", api: "/api/model/policies", body: `{"imports":"not a list","exports":[],"inUse":{},"templateUse":{},"setNames":{}}`, local: "central_policy"},
		{name: "policies without set names", page: "/policies", api: "/api/model/policies", body: `{"imports":[],"exports":[],"inUse":{},"templateUse":{}}`, local: "central_policy"},
		{name: "policies without template usage", page: "/policies", api: "/api/model/policies", body: `{"imports":[],"exports":[],"inUse":{},"setNames":{}}`, local: "central_policy"},
		{name: "prefix sets without usage", page: "/library/prefix-sets", api: "/api/model/prefix-sets", body: `{"sets":[]}`, local: "CENTRAL_PREFIXES"},
		{name: "AS sets without bgpq4", page: "/library/as-sets", api: "/api/model/as-sets", body: `{"sets":[],"inUse":{}}`, local: "AS_CENTRAL"},
		{name: "AS sets with a null bgpq4", page: "/library/as-sets", api: "/api/model/as-sets", body: `{"sets":[],"inUse":{},"bgpq4":null}`, local: "AS_CENTRAL"},
		{name: "communities without defs", page: "/library/communities", api: "/api/model/communities", body: `{}`, local: "central_community"},
		{name: "static routes without routes", page: "/library/static-routes", api: "/api/model/static-routes", body: `{"count":0}`, local: "198.18.0.0/15"},
		{name: "peer templates without usage", page: "/peers/templates", api: "/api/model/peer-templates", body: `{"templates":[]}`, local: "CENTRAL_TEMPLATE"},
		{name: "peer templates without templates", page: "/peers/templates", api: "/api/model/peer-templates", body: `{"usage":{}}`, local: "CENTRAL_TEMPLATE"},
		{name: "peer templates with a null row", page: "/peers/templates", api: "/api/model/peer-templates", body: `{"templates":[null],"usage":{}}`, local: "CENTRAL_TEMPLATE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.api {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.body)
			}))
			defer target.Close()

			central := newTestEnv(t, false)
			seedModelFixture(t, central, centralModel)
			id, err := central.store.CreateInstance(tc.name, target.URL, remoteModelToken)
			if err != nil {
				t.Fatal(err)
			}

			body := remoteModelGet(t, central, tc.page, id)
			if !strings.Contains(body, "returned invalid model data") {
				t.Errorf("the page accepted an incomplete envelope: %s", body)
			}
			if strings.Contains(body, tc.local) {
				t.Errorf("the page fell back to this instance: it shows %q", tc.local)
			}

			rec := remoteSelectedAPI(t, central, tc.api, id)
			answer := rec.Body.String()
			if rec.Code != http.StatusBadGateway || !strings.Contains(answer, "returned invalid model data") {
				t.Errorf("the JSON read answers %d with %s", rec.Code, answer)
			}
			if strings.Contains(answer, "cannot unmarshal") || strings.Contains(answer, "decode") {
				t.Errorf("the JSON answer quotes the decoder: %s", answer)
			}
			if strings.Contains(answer, tc.local) {
				t.Errorf("the JSON answer carries this instance's row %q", tc.local)
			}
		})
	}
}

func TestRemoteModelEmptyCollections(t *testing.T) {
	empty := map[string]string{
		"/api/model/policies":       `{"imports":[],"exports":null,"inUse":{},"setNames":null,"templateUse":{}}`,
		"/api/model/prefix-sets":    `{"sets":[],"inUse":null}`,
		"/api/model/as-sets":        `{"sets":null,"inUse":{},"bgpq4":false}`,
		"/api/model/communities":    `{"defs":[]}`,
		"/api/model/static-routes":  `{"routes":[]}`,
		"/api/model/peer-templates": `{"templates":[],"usage":null}`,
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := empty[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer target.Close()

	central := newTestEnv(t, false)
	id, err := central.store.CreateInstance("empty edge", target.URL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}

	localPage := func(page string) string { return page + "?offset=100&eoffset=100" }
	for _, tc := range []struct {
		page          string
		row           string
		remote, local int
	}{
		{page: "/policies", row: "No import policies.", remote: 5, local: 6},
		{page: "/policies", row: "No export policies.", remote: 3, local: 4},
		{page: "/library/prefix-sets", row: "No prefix sets.", remote: 5, local: 6},
		{page: "/library/as-sets", row: "No AS sets.", remote: 4, local: 5},
		{page: "/library/communities", row: "No communities yet.", remote: 4, local: 5},
		{page: "/library/static-routes", row: "No static routes, which is the normal state.", remote: 5, local: 6},
		{page: "/peers/templates", row: "No templates yet.", remote: 7, local: 8},
	} {
		t.Run(tc.row, func(t *testing.T) {
			remote := remoteModelGet(t, central, tc.page, id)
			if strings.Contains(remote, "returned invalid model data") {
				t.Errorf("an empty collection was reported as a failure: %s", remote)
			}
			if want := fmt.Sprintf(`colspan="%d" class="empty">`, tc.remote); !strings.Contains(remote, want) || !strings.Contains(remote, tc.row) {
				t.Errorf("the remote empty row is not %q in a %d-column table", tc.row, tc.remote)
			}

			local := remoteModelGet(t, central, localPage(tc.page), 0)
			if want := fmt.Sprintf(`colspan="%d" class="empty">`, tc.local); !strings.Contains(local, want) || !strings.Contains(local, tc.row) {
				t.Errorf("the local empty row is not %q in a %d-column table", tc.row, tc.local)
			}
		})
	}
}

func TestRemoteModelPagesReportReadFailuresWithoutFallback(t *testing.T) {
	central := newTestEnv(t, false)
	seedModelFixture(t, central, centralModel)

	offline := httptest.NewServer(http.NotFoundHandler())
	offlineURL := offline.URL
	offline.Close()

	offlineID, err := central.store.CreateInstance("offline", offlineURL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []struct{ path, api, want, local, absent string }{
		{path: "/policies", api: "/api/model/policies", want: "Could not read the remote policies:", local: "central_policy"},
		{path: "/library/prefix-sets", api: "/api/model/prefix-sets", want: "Could not read the remote prefix sets:", local: "CENTRAL_PREFIXES"},
		{path: "/library/as-sets", api: "/api/model/as-sets", want: "Could not read the remote AS sets:", local: "AS_CENTRAL", absent: "--bgpq4 bgpq4"},
		{path: "/library/communities", api: "/api/model/communities", want: "Could not read the remote communities:", local: "central_community"},
		{path: "/library/static-routes", api: "/api/model/static-routes", want: "Could not read the remote static routes:", local: "198.18.0.0/15"},
		{path: "/peers/templates", api: "/api/model/peer-templates", want: "Could not read the remote peer templates:", local: "CENTRAL_TEMPLATE"},
	} {
		t.Run("offline "+page.path, func(t *testing.T) {
			body := remoteModelGet(t, central, page.path, offlineID)
			if !strings.Contains(body, page.want) {
				t.Errorf("the page does not say %q", page.want)
			}
			if strings.Contains(body, page.local) {
				t.Errorf("the page fell back to this instance: it shows %q", page.local)
			}
			if page.absent != "" && strings.Contains(body, page.absent) {
				t.Errorf("the failure page still shows the guidance %q", page.absent)
			}

			if rec := remoteSelectedAPI(t, central, page.api, offlineID); rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), page.local) {
				t.Errorf("the JSON read answers %d with %s", rec.Code, rec.Body)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"rejected token", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}, "rejected the instance token"},
		{"older Birdy login redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}, "does not offer this read-only view"},
		{"unknown path", http.NotFound, "does not offer this read-only view"},
		{"a login page instead of JSON", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		}, "does not offer this read-only view"},
		{"JSON that is not the view", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"imports":"not a list"}`))
		}, "returned invalid model data"},
		{"over the size limit", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`"` + strings.Repeat("x", 4<<20) + `"`))
		}, "exceeds 4096 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targetSrv := httptest.NewServer(tc.handler)
			defer targetSrv.Close()
			id, err := central.store.CreateInstance(tc.name, targetSrv.URL, remoteModelToken)
			if err != nil {
				t.Fatal(err)
			}
			body := remoteModelGet(t, central, "/policies", id)
			if !strings.Contains(body, "Could not read the remote policies: ") || !strings.Contains(body, tc.want) {
				t.Errorf("the page does not explain that the target does not answer: want %q", tc.want)
			}
			if strings.Contains(body, "central_policy") || strings.Contains(body, targetSrv.URL) {
				t.Error("the failure page shows this instance's data or the target URL")
			}
		})
	}
}

// net/http quotes the trailer line it could not parse, so a marker there stands in for anything a target can put on the wire.
func malformedTrailerTarget(t *testing.T, trailer string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack the stand-in target: %v", err)
			return
		}
		defer conn.Close()
		fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n")
		fmt.Fprint(buf, "2\r\n{}\r\n0\r\n")
		fmt.Fprintf(buf, "%s: v\r\n\r\n", trailer)
		if err := buf.Flush(); err != nil {
			t.Errorf("write the stand-in answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRemoteReadFailuresCarryNoAnswerBytes(t *testing.T) {
	const marker = "/opt/birdy-private/edge7"
	target := malformedTrailerTarget(t, marker+"@trailer")

	central := newTestEnv(t, false)
	seedModelFixture(t, central, centralModel)
	id, err := central.store.CreateInstance("broken edge", target.URL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}

	// The sentence is checked without its apostrophe: html/template escapes it.
	const want = "answer could not be read to the end"
	page := remoteModelGet(t, central, "/policies", id)
	if strings.Contains(page, marker) {
		t.Error("the model page quotes the target's answer")
	}
	if !strings.Contains(page, "Could not read the remote policies: ") || !strings.Contains(page, want) {
		t.Errorf("the model page does not say the answer could not be read: %s", page)
	}
	if rec := remoteSelectedAPI(t, central, "/api/model/policies", id); rec.Code != http.StatusBadGateway ||
		strings.Contains(rec.Body.String(), marker) || !strings.Contains(rec.Body.String(), want) {
		t.Errorf("the relayed model read answers %d with %s", rec.Code, rec.Body)
	}

	for _, path := range []string{"/", "/api/dashboard"} {
		rec := remoteSelectedAPI(t, central, path, id)
		if strings.Contains(rec.Body.String(), marker) {
			t.Errorf("%s quotes the target's answer", path)
		}
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s does not say the answer could not be read: %s", path, rec.Body)
		}
	}
}

func TestRemoteModelSeparatesNullCollectionFromNullRow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		refused bool
	}{
		{name: "null collection", body: `{"routes":null}`},
		{name: "null row", body: `{"routes":[null]}`, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/model/static-routes" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.body)
			}))
			defer target.Close()

			central := newTestEnv(t, false)
			seedModelFixture(t, central, centralModel)
			id, err := central.store.CreateInstance(tc.name, target.URL, remoteModelToken)
			if err != nil {
				t.Fatal(err)
			}

			page := remoteModelGet(t, central, "/library/static-routes", id)
			rec := remoteSelectedAPI(t, central, "/api/model/static-routes", id)
			if !tc.refused {
				if strings.Contains(page, "returned invalid model data") {
					t.Errorf("a null collection was reported as a failure: %s", page)
				}
				if !strings.Contains(page, "No static routes, which is the normal state.") {
					t.Errorf("a null collection did not render as the empty state: %s", page)
				}
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"routes":null`) {
					t.Errorf("the relayed model answers %d with %s", rec.Code, rec.Body)
				}
				return
			}
			if !strings.Contains(page, "returned invalid model data") {
				t.Errorf("the page drew a zero-value row: %s", page)
			}
			if strings.Contains(page, centralModel.route) {
				t.Errorf("the page fell back to this instance: it shows %q", centralModel.route)
			}
			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "returned invalid model data") {
				t.Errorf("the JSON read answers %d with %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestModelAPIsCarryNoSecrets(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken("model-read")); err != nil {
		t.Fatal(err)
	}
	seedModelFixture(t, env, centralModel)
	const peerSecret = "hunter2-peer-secret"
	if _, err := env.store.CreatePeer(store.Peer{
		Name: localOnlyPeer, Role: store.RoleUpstream, NeighborIP: "192.0.2.9", RemoteASN: 64500,
		Enabled: true, Password: peerSecret,
	}); err != nil {
		t.Fatal(err)
	}

	// Spelled out per collection rather than read off the table, so a collection cannot be added without deciding what its answer carries.
	envelope := map[string]string{
		"policies":       `"imports"`,
		"prefix-sets":    `"sets"`,
		"as-sets":        `"bgpq4"`,
		"communities":    `"defs"`,
		"static-routes":  `"routes"`,
		"peer-templates": `"templates"`,
	}
	for _, c := range modelCollections {
		path, ok := c.apiPath()
		if !ok {
			t.Errorf("the collection table row %q has no wire path", c.name)
			continue
		}
		shape, ok := envelope[c.name]
		if !ok {
			t.Errorf("the table serves %q, for which this test has no envelope", c.name)
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			rec := tokenGet(t, env, path, "model-read", "")
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("token read: %d %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			body := rec.Body.String()
			if !strings.Contains(body, shape) {
				t.Errorf("the answer is not the model view: %s", body)
			}
			if strings.Contains(strings.ToLower(body), "password") || strings.Contains(body, peerSecret) {
				t.Errorf("the model answer carries a session password: %s", body)
			}
		})
	}
}

func TestModelCollectionsMatchTheFederation(t *testing.T) {
	seen := map[string]bool{}
	webNames := make([]string, 0, len(modelCollections))
	for _, c := range modelCollections {
		webNames = append(webNames, c.name)
		if seen[c.name] {
			t.Errorf("the collection table names %q twice", c.name)
		}
		seen[c.name] = true
		if _, ok := c.apiPath(); !ok {
			t.Errorf("the table carries %q, which the federation does not serve", c.name)
		}
	}
	federationNames := make([]string, 0, len(federation.ModelCollections))
	for _, c := range federation.ModelCollections {
		federationNames = append(federationNames, c.Name)
		if _, ok := modelCollectionFor(c.Name); !ok {
			t.Errorf("the federation serves %q, for which no model page exists", c.Name)
		}
	}
	slices.Sort(webNames)
	slices.Sort(federationNames)
	if !slices.Equal(webNames, federationNames) {
		t.Errorf("the collection lists disagree: this instance renders %v, the federation serves %v", webNames, federationNames)
	}
}

func TestModelRoutesAgreeAtEveryLayer(t *testing.T) {
	env := newTestEnv(t, false)

	var registered []string
	for _, route := range registeredMuxRoutes(t) {
		if strings.HasPrefix(route.pattern, "GET /api/model/") {
			registered = append(registered, route.pattern)
		}
	}
	if len(registered) != len(federation.ModelCollections) {
		t.Errorf("server.go registers %d model routes %v, the federation serves %d collections", len(registered), registered, len(federation.ModelCollections))
	}

	for _, c := range federation.ModelCollections {
		t.Run(c.Name, func(t *testing.T) {
			pattern := "GET " + c.Path
			shape, ok := modelCollectionFor(c.Name)
			if !ok {
				t.Fatalf("the collection table has no row for %q", c.Name)
			}
			if got, ok := shape.apiPattern(); !ok || got != pattern {
				t.Errorf("the collection table serves %q at %q (found=%v), want %q", c.Name, got, ok, pattern)
			}
			if !modelTokenPathSet[c.Path] {
				t.Errorf("the host exemption does not carry %q", c.Path)
			}
			if !remotePageServed(pattern) {
				t.Errorf("the remote guard does not admit %q", pattern)
			}
			if got, ok := modelCollectionAt(pattern); !ok || got.name != c.Name {
				t.Errorf("the pattern %q dispatches to collection %q (found=%v), want %q", pattern, got.name, ok, c.Name)
			}
			if _, got := env.srv.mux.Handler(httptest.NewRequest(http.MethodGet, c.Path, nil)); got != pattern {
				t.Errorf("a GET of %q ranks as %q on the mux, want %q", c.Path, got, pattern)
			}
			if !slices.Contains(registered, pattern) {
				t.Errorf("server.go registers no route for %q", pattern)
			}
		})
	}
}

func TestRemoteModelLeavesLocalDiagnosticsBehind(t *testing.T) {
	const localDiagnostic = "exec /opt/birdy-private/bgpq4 -h irr.example -S AS-TARGET failed"

	target := newTestEnv(t, false)
	if err := target.store.SaveInstanceAPITokenHash(store.HashInstanceAPIToken(remoteModelToken)); err != nil {
		t.Fatal(err)
	}
	setID, err := target.store.CreateASSet(store.ASSet{Name: "TARGET_AS_SET", Source: "AS-TARGET"})
	if err != nil {
		t.Fatal(err)
	}
	if err := target.store.MarkASSetRefreshError(setID, localDiagnostic); err != nil {
		t.Fatal(err)
	}
	targetSrv := httptest.NewServer(target.srv)
	defer targetSrv.Close()

	central := newTestEnv(t, false)
	id, err := central.store.CreateInstance("Edge 9", targetSrv.URL, remoteModelToken)
	if err != nil {
		t.Fatal(err)
	}

	local := remoteModelGet(t, target, "/library/as-sets", 0)
	if !strings.Contains(local, localDiagnostic) {
		t.Error("the local AS-set page lost the refresh error")
	}

	rec := tokenGet(t, target, "/api/model/as-sets", remoteModelToken, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), localDiagnostic) {
		t.Errorf("the relayed AS-set model answers %d with %s", rec.Code, rec.Body)
	}

	remote := remoteModelGet(t, central, "/library/as-sets", id)
	if strings.Contains(remote, localDiagnostic) {
		t.Error("the remote AS-set page carries this instance's local diagnostics")
	}
	if !strings.Contains(remote, "TARGET_AS_SET") || !strings.Contains(remote, "AS-TARGET") {
		t.Errorf("the remote AS-set page does not show the target's set: %s", remote)
	}
}
