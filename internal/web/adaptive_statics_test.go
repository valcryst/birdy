package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

const adaptiveStaticRouteConf = `router id 10.99.0.1;
ipv4 table T_VERIZON;

protocol static AS702_BGP_NH {
  ipv4 { table T_VERIZON; };
  route 149.227.0.55/32 via 213.68.195.37;
  route 91.217.86.0/23 reject;
  route 198.18.0.0/15 blackhole {
    igp_metric = 10;
  };
}

protocol static EMPTY_V4 {
  ipv4;
}

protocol static AS197269_PI6 {
  ipv6;
  route 2001:67c:a8::/48 via 2001:67c:a8:0:10:255:255:1;
}

include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`

var staticRouteEditHref = regexp.MustCompile(`href="/library/static-routes/([^"]+)/edit"`)

func staticRouteEnv(t *testing.T) *testEnv {
	t.Helper()
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, adaptiveStaticRouteConf)
	adoptValidAdaptiveConfig(t, env)
	return env
}

// staticRouteEditPath reads the link the list page offers for one prefix. The id
// is opaque, so only the page can name the route the operator would open.
func staticRouteEditPath(t *testing.T, env *testEnv, prefix string) string {
	t.Helper()
	row := tableRowNaming(t, env.do(t, "GET", adaptiveStaticRoutesPath, nil).Body.String(), prefix)
	match := staticRouteEditHref.FindStringSubmatch(row)
	if match == nil {
		t.Fatalf("the list row of %s carries no edit link: %s", prefix, row)
	}
	return adaptiveStaticRoutesPath + "/" + match[1] + "/edit"
}

// staticRouteDraftView is the view token a fresh form renders. The create form
// always carries one, while a list of read-only rows carries no delete control.
func staticRouteDraftView(t *testing.T, env *testEnv) string {
	t.Helper()
	return shownDraftView(t, env, adaptiveStaticRoutesPath+"/new")
}

func TestAdaptiveStaticRouteEditStagesAndKeepsTheRest(t *testing.T) {
	env := staticRouteEnv(t)

	page := env.do(t, "GET", adaptiveStaticRoutesPath, nil).Body.String()
	row := tableRowNaming(t, page, "149.227.0.55/32")
	for _, want := range []string{"AS702_BGP_NH", "ipv4", "T_VERIZON", "213.68.195.37"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row does not show %q: %s", want, row)
		}
	}
	rejectRow := tableRowNaming(t, page, "91.217.86.0/23")
	if strings.Contains(rejectRow, "read-only") || !strings.Contains(rejectRow, "/edit") {
		t.Errorf("the reject route must be editable: %s", rejectRow)
	}
	row = tableRowNaming(t, page, "198.18.0.0/15")
	if !strings.Contains(row, "read-only") || strings.Contains(row, "/delete") {
		t.Errorf("the route with per-route attributes must stay read-only: %s", row)
	}

	editPath := staticRouteEditPath(t, env, "149.227.0.55/32")
	form := env.do(t, "GET", editPath, nil).Body.String()
	for _, want := range []string{"AS702_BGP_NH", "T_VERIZON", "149.227.0.55/32", "213.68.195.37"} {
		if !strings.Contains(form, want) {
			t.Errorf("the edit form does not show %q", want)
		}
	}
	if strings.Contains(form, `name="prefix"`) {
		t.Error("the prefix addresses the route and must not be an editable field")
	}

	rec := postAdaptiveForm(t, env, editPath, url.Values{"action": {"blackhole"}})
	assertSeeOther(t, rec, "edit")
	if flash := flashOf(rec); !strings.Contains(flash, "Saved a pending change to 149.227.0.55/32 in AS702_BGP_NH") {
		t.Errorf("flash = %q", flash)
	}
	draft := storedDraft(t, env)
	if len(draft.Changes.StaticRoutes) != 1 {
		t.Fatalf("staged routes = %+v, want one change", draft.Changes.StaticRoutes)
	}
	if change := draft.Changes.StaticRoutes[0]; change.Protocol != "AS702_BGP_NH" || change.Kind != configmap.ChangeUpdate ||
		change.Prefix != "149.227.0.55/32" || change.Action != configmap.StaticRouteBlackhole || change.NextHop != "" {
		t.Fatalf("staged change = %+v", change)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(adaptiveStaticRouteConf,
		"route 149.227.0.55/32 via 213.68.195.37;", "route 149.227.0.55/32 blackhole;", 1))
	if got := readAdaptiveFile(t, peerFile(env)); got != adaptivePeerConf {
		t.Error("the save wrote another file of the config")
	}
	if event := newestEvent(t, env); event.Message !=
		"saved pending config draft revision 1: static route 149.227.0.55/32 in AS702_BGP_NH updated" {
		t.Errorf("event = %q", event.Message)
	}

	form = env.do(t, "GET", editPath, nil).Body.String()
	if !strings.Contains(form, `<option value="blackhole" selected>`) {
		t.Error("the form does not show the staged action")
	}
	if rec := postAdaptiveForm(t, env, editPath, url.Values{"action": {"blackhole"}}); !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
	rec = postAdaptiveForm(t, env, editPath, url.Values{"action": {"discard"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Choose via, blackhole, drop, unreachable, reject or prohibit.") {
		t.Errorf("an unknown action was not refused: code=%d", rec.Code)
	}
	if draft := storedDraft(t, env); draft.Revision != 1 || len(draft.Changes.StaticRoutes) != 1 ||
		draft.Changes.StaticRoutes[0].Action != configmap.StaticRouteBlackhole {
		t.Fatalf("a refused save changed the draft: %+v", draft.Changes.StaticRoutes)
	}
}

func TestAdaptiveStaticRejectRouteEditKeepsItsVerb(t *testing.T) {
	env := staticRouteEnv(t)
	list := env.do(t, "GET", adaptiveStaticRoutesPath, nil).Body.String()
	if strings.Contains(list, "Declared at") {
		t.Error("the static route list still shows a Declared at column")
	}
	editPath := staticRouteEditPath(t, env, "91.217.86.0/23")
	form := env.do(t, "GET", editPath, nil).Body.String()
	for _, gone := range []string{"Declared at", "Saving stages"} {
		if strings.Contains(form, gone) {
			t.Errorf("the static route form still shows %q", gone)
		}
	}
	if !strings.Contains(form, `<option value="reject" selected>`) {
		t.Fatal("the form does not show the route's reject action")
	}

	if rec := postAdaptiveForm(t, env, editPath, url.Values{"action": {"reject"}}); !strings.Contains(flashOf(rec), "changed nothing") {
		t.Errorf("flash = %q, want the unchanged refusal", flashOf(rec))
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Fatalf("an unchanged reject save left a draft: ok=%v err=%v", ok, err)
	}

	assertSeeOther(t, postAdaptiveForm(t, env, editPath, url.Values{"action": {"unreachable"}}), "edit reject")
	draft := storedDraft(t, env)
	if len(draft.Changes.StaticRoutes) != 1 {
		t.Fatalf("staged routes = %+v, want one change", draft.Changes.StaticRoutes)
	}
	change := draft.Changes.StaticRoutes[0]
	if change.Protocol != "AS702_BGP_NH" || change.Kind != configmap.ChangeUpdate ||
		change.Prefix != "91.217.86.0/23" || change.Action != configmap.StaticRouteUnreachable || change.NextHop != "" {
		t.Fatalf("staged change = %+v", change)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(adaptiveStaticRouteConf,
		"route 91.217.86.0/23 reject;", "route 91.217.86.0/23 unreachable;", 1))
}

func TestAdaptiveStaticActionAliasesRoundTrip(t *testing.T) {
	for _, want := range []struct {
		form   string
		action configmap.StaticAction
	}{
		{"drop", configmap.StaticRouteDrop},
		{"reject", configmap.StaticRouteReject},
	} {
		action, ok := adaptiveStaticAction(want.form)
		if !ok || action != want.action {
			t.Errorf("adaptiveStaticAction(%q) = %v, %v", want.form, action, ok)
		}
		if got := adaptiveStaticActionValue(want.action); got != want.form {
			t.Errorf("adaptiveStaticActionValue(%v) = %q, want %q", want.action, got, want.form)
		}
	}
}

func TestAdaptiveStaticRouteCreateAndDeleteStayInTheExistingProtocol(t *testing.T) {
	env := staticRouteEnv(t)
	const createPath = adaptiveStaticRoutesPath + "/new"
	page := env.do(t, "GET", createPath, nil).Body.String()
	for _, want := range []string{"EMPTY_V4 (ipv4)", "AS702_BGP_NH (ipv4, table T_VERIZON)"} {
		if !strings.Contains(page, want) {
			t.Errorf("the create form does not offer %q", want)
		}
	}

	assertSeeOther(t, postAdaptiveForm(t, env, createPath, url.Values{
		"protocol": {"EMPTY_V4"}, "prefix": {"203.0.113.0/24"},
		"action": {"via"}, "nextHop": {"10.9.0.1"},
	}), "create")
	draft := storedDraft(t, env)
	want := configmap.StaticRouteDraft{Protocol: "EMPTY_V4", Kind: configmap.ChangeCreate,
		Prefix: "203.0.113.0/24", Action: configmap.StaticRouteVia, NextHop: "10.9.0.1"}
	if len(draft.Changes.StaticRoutes) != 1 || draft.Changes.StaticRoutes[0] != want {
		t.Fatalf("staged routes = %+v, want %+v", draft.Changes.StaticRoutes, want)
	}
	created := strings.Replace(adaptiveStaticRouteConf,
		"protocol static EMPTY_V4 {\n  ipv4;\n}",
		"protocol static EMPTY_V4 {\n  ipv4;\n  route 203.0.113.0/24 via 10.9.0.1;\n}", 1)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", created)

	rec := postAdaptiveForm(t, env, createPath, url.Values{
		"protocol": {"AS702_BGP_NH"}, "prefix": {"2001:db8:99::/48"}, "action": {"blackhole"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "carries ipv4 routes") {
		t.Errorf("a prefix of the other family was not refused: code=%d", rec.Code)
	}
	rec = postAdaptiveForm(t, env, createPath, url.Values{
		"protocol": {"EMPTY_V4"}, "prefix": {"203.0.113.0/24"}, "action": {"blackhole"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "already creates this route") {
		t.Errorf("a second create of the staged route: code=%d", rec.Code)
	}
	if draft := storedDraft(t, env); draft.Revision != 1 || len(draft.Changes.StaticRoutes) != 1 {
		t.Fatalf("a refused create changed the draft: %+v", draft.Changes.StaticRoutes)
	}

	rejectDelete := adaptiveStaticRoutesPath + "/" +
		adaptiveStaticRouteID("AS702_BGP_NH", "91.217.86.0/23") + "/delete"
	assertSeeOther(t, env.do(t, "POST", rejectDelete, url.Values{"draftView": {staticRouteDraftView(t, env)}}), "delete reject")
	draft = storedDraft(t, env)
	if len(draft.Changes.StaticRoutes) != 2 || draft.Changes.StaticRoutes[1].Kind != configmap.ChangeDelete ||
		draft.Changes.StaticRoutes[1].Prefix != "91.217.86.0/23" {
		t.Fatalf("staged routes = %+v, want the create and the reject removal", draft.Changes.StaticRoutes)
	}
	withoutReject := strings.Replace(created, "  route 91.217.86.0/23 reject;\n", "", 1)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", withoutReject)

	deletePath := strings.TrimSuffix(staticRouteEditPath(t, env, "149.227.0.55/32"), "/edit") + "/delete"
	assertSeeOther(t, env.do(t, "POST", deletePath, url.Values{"draftView": {staticRouteDraftView(t, env)}}), "delete")
	draft = storedDraft(t, env)
	if len(draft.Changes.StaticRoutes) != 3 || draft.Changes.StaticRoutes[2].Kind != configmap.ChangeDelete ||
		draft.Changes.StaticRoutes[2].Prefix != "149.227.0.55/32" {
		t.Fatalf("staged routes = %+v, want the create and both removals", draft.Changes.StaticRoutes)
	}
	deleted := strings.Replace(withoutReject, "  route 149.227.0.55/32 via 213.68.195.37;\n", "", 1)
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", deleted)
}

func TestAdaptiveStaticDeleteThenCreateKeepsThePrefixAsWritten(t *testing.T) {
	const conf = `router id 10.99.0.1;
protocol static UPPER6 {
  ipv6;
  route 2001:DB8:99::/48 via 2001:db8::1;
}
include "bgp.d/*.conf";
cli "/run/birdy/bird.ctl";
`
	env := localPeerEnv(t)
	writeAdaptiveFile(t, env.confPath, conf)
	adoptValidAdaptiveConfig(t, env)

	deletePath := strings.TrimSuffix(staticRouteEditPath(t, env, "2001:DB8:99::/48"), "/edit") + "/delete"
	assertSeeOther(t, env.do(t, "POST", deletePath, url.Values{"draftView": {staticRouteDraftView(t, env)}}), "delete")

	assertSeeOther(t, postAdaptiveForm(t, env, adaptiveStaticRoutesPath+"/new", url.Values{
		"protocol": {"UPPER6"}, "prefix": {"2001:db8:99::/48"}, "action": {"blackhole"},
	}), "create after delete")

	draft := storedDraft(t, env)
	if len(draft.Changes.StaticRoutes) != 1 {
		t.Fatalf("staged routes = %+v, want one folded change", draft.Changes.StaticRoutes)
	}
	change := draft.Changes.StaticRoutes[0]
	if change.Kind != configmap.ChangeUpdate || change.Prefix != "2001:DB8:99::/48" ||
		change.Action != configmap.StaticRouteBlackhole {
		t.Fatalf("staged change = %+v, want an update of the prefix as written", change)
	}
	assertAdaptiveCandidateExact(t, env, draft.Changes, "bird.conf", strings.Replace(conf,
		"route 2001:DB8:99::/48 via 2001:db8::1;", "route 2001:DB8:99::/48 blackhole;", 1))
}

func TestAdaptiveStaticRoutesDoNotFallBackToNativeWrites(t *testing.T) {
	env := staticRouteEnv(t)
	id, err := env.store.CreateStaticRoute(store.StaticRoute{
		Prefix: "198.51.100.0/26", Action: store.StaticVia, NextHop: "10.0.0.2", Enabled: true,
	})
	if err != nil {
		t.Fatalf("seed the native route: %v", err)
	}
	idText := strconv.FormatInt(id, 10)
	if page := env.do(t, "GET", adaptiveStaticRoutesPath, nil).Body.String(); strings.Contains(page, "198.51.100.0/26") {
		t.Error("the adaptive list read the native model instead of the files")
	}

	view := staticRouteDraftView(t, env)
	if rec := env.do(t, "POST", adaptiveStaticRoutesPath+"/"+idText+"/edit",
		url.Values{"draftView": {view}, "action": {"blackhole"}}); rec.Code != http.StatusNotFound {
		t.Errorf("a native id on the adaptive edit path: code=%d, want 404", rec.Code)
	}
	if rec := env.do(t, "POST", adaptiveStaticRoutesPath+"/"+idText+"/delete",
		url.Values{"draftView": {view}}); rec.Code != http.StatusNotFound {
		t.Errorf("a native id on the adaptive delete path: code=%d, want 404", rec.Code)
	}
	if rec := env.do(t, "GET", adaptiveStaticRoutesPath+"/"+idText+"/edit", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a native id on the adaptive form: code=%d, want 404", rec.Code)
	}

	route, err := env.store.GetStaticRoute(id)
	if err != nil || route.Action != store.StaticVia || route.NextHop != "10.0.0.2" {
		t.Fatalf("an adaptive request wrote the native model: %+v, err %v", route, err)
	}
	if _, ok, err := localDrafts(t, env).CurrentDraft(); err != nil || ok {
		t.Errorf("a refused target left a draft: ok=%v err=%v", ok, err)
	}
}
