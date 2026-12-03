package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

// withUnmodelledFeed puts an RPKI protocol "rpki1" into BIRD that no model
// server names, and re-polls so discovery and save can see it. Its refresh and
// expire intervals differ from birdy's defaults, so an import that pins the
// observed values is distinguishable from one that fills in defaults.
func withUnmodelledFeed(t *testing.T, env *testEnv) {
	t.Helper()
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "rpki1", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"})
	env.fc.details["rpki1"] = birdc.ProtocolDetail{
		Summary: birdc.ProtocolSummary{Name: "rpki1", Proto: "RPKI"},
		RPKI: &birdc.RPKICache{
			Status: "Established", Version: 2, VersionReported: true, SessionID: 34595, Serial: 0,
			CacheServer: "10.99.0.30", CachePort: 3323, Transport: "Unprotected over TCP",
			Refresh: 600, Expire: 7200,
		},
		Channels: []birdc.ChannelDetail{
			{AFI: "roa4", State: "UP", RoutesImported: 38, RoutesReported: true},
			{AFI: "roa6", State: "UP", RoutesImported: 1, RoutesReported: true},
		},
	}
	env.srv.poller.Run(cancelledCtx())
}

// The seed page offers the RPKI protocols BIRD runs that the model does not
// name, with the live numbers the operator needs to judge the feed.
func TestRPKISeedDiscoversUnmodelledSessions(t *testing.T) {
	env := newTestEnv(t, false)
	withUnmodelledFeed(t, env)

	reads := env.fc.detailCalls
	body := html.UnescapeString(env.do(t, "GET", "/rpki/seed", nil).Body.String())
	if env.fc.detailCalls != reads {
		t.Errorf("the seed page asked BIRD for %d detail read(s); it should answer from the poller", env.fc.detailCalls-reads)
	}
	for _, want := range []string{"rpki1", "10.99.0.30:3323", "v2", "session 34595", "serial 0", "38 + 1",
		// BIRD hides the inactive retry timer, so the row says which interval
		// came from birdy's default and that it is pinned with the others.
		"birdy's default applies to retry", "pinned with the others"} {
		if !strings.Contains(body, want) {
			t.Errorf("seed page should show %q, body:\n%s", want, body)
		}
	}
	if strings.Contains(body, "cloudflare") {
		t.Error("an RTR server the model already names must not be offered for import")
	}
}

// An RPKI protocol the poller has not read has no RTR version at all: the zero
// value of the row must not read as RFC 6810's version 0. A feed that negotiated
// version 0 still shows it.
func TestRPKISeedShowsRTRVersionOnlyWhenRead(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "rpki_unread", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"},
		birdc.ProtocolSummary{Name: "rpki_v0", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"})
	env.fc.details["rpki_v0"] = birdc.ProtocolDetail{
		Summary: birdc.ProtocolSummary{Name: "rpki_v0", Proto: "RPKI"},
		RPKI: &birdc.RPKICache{
			Status: "Established", Version: 0, VersionReported: true, SessionID: 7, Serial: 3,
			CacheServer: "10.99.0.30", CachePort: 3323, Transport: "Unprotected over TCP",
		},
	}
	env.srv.poller.Run(cancelledCtx())

	body := env.do(t, "GET", "/rpki/seed", nil).Body.String()
	if !strings.Contains(body, "rpki_unread") || !strings.Contains(body, "not read yet") {
		t.Error("the seed page does not mark an unread session's RTR version as unread")
	}
	if got := strings.Count(body, "RTR v0"); got != 1 {
		t.Errorf("the seed page shows RTR v0 %d times, want once for the feed that negotiated it", got)
	}
}

// Importing a checked session creates a model server built from what BIRD
// reported, including the endpoint and the timers BIRD does print. The observed
// intervals are non-default, so the model shows it pinned them rather than its
// own defaults.
func TestRPKISeedCreatesServer(t *testing.T) {
	env := newTestEnv(t, false)
	withUnmodelledFeed(t, env)

	rec := env.do(t, "POST", "/rpki/seed", url.Values{"include": {"rpki1"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("seed save: code=%d body=%s", rec.Code, rec.Body.String())
	}

	srv, err := env.store.GetRPKIServerByName("rpki1")
	if err != nil {
		t.Fatalf("seeded RTR server not created: %v", err)
	}
	if srv.Host != "10.99.0.30" || srv.Port != 3323 || !srv.Enabled {
		t.Errorf("seeded server has wrong endpoint: %+v", srv)
	}
	if srv.Refresh != 600 || srv.Retry != 90 || srv.Expire != 7200 {
		t.Errorf("seeded server has wrong timers: %+v, want the observed 600/7200 and the default 90", srv)
	}
	if srv.MaxVersion != store.RTRVersionDefault {
		t.Errorf("MaxVersion = %d; the negotiated RTR version must not be pinned", srv.MaxVersion)
	}
}

// BIRD can run an RTR session over SSH or with TCP-MD5 keys, but birdy's model
// renders plain TCP only. Importing one as if it were plain would silently drop
// the transport, so the page marks it and the save skips it.
func TestRPKISeedRefusesAnUnsupportedTransport(t *testing.T) {
	env := newTestEnv(t, false)
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "rpki2", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"})
	env.fc.details["rpki2"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{
			Status: "Established", Version: 2, VersionReported: true, SessionID: 4711, Serial: 3,
			CacheServer: "10.99.0.31", CachePort: 3323, Transport: "TCP-MD5",
		},
	}
	env.srv.poller.Run(cancelledCtx())

	body := env.do(t, "GET", "/rpki/seed", nil).Body.String()
	for _, want := range []string{"rpki2", "can't import", "TCP-MD5", "renders plain TCP only"} {
		if !strings.Contains(body, want) {
			t.Errorf("the seed page does not mark the TCP-MD5 session: missing %q", want)
		}
	}

	env.do(t, "POST", "/rpki/seed", url.Values{"include": {"rpki2"}})
	if _, err := env.store.GetRPKIServerByName("rpki2"); err == nil {
		t.Error("birdy imported a session over TCP-MD5 as if it were plain TCP")
	}
}

// A protocol already in the model is not offered again, and the page says so.
func TestRPKISeedSkipsModelledServers(t *testing.T) {
	env := newTestEnv(t, false)
	withUnmodelledFeed(t, env)
	env.do(t, "POST", "/rpki/seed", url.Values{"include": {"rpki1"}})

	body := env.do(t, "GET", "/rpki/seed", nil).Body.String()
	if strings.Contains(body, "rpki1") {
		t.Errorf("a protocol already modelled must not appear on the seed page, body:\n%s", body)
	}
	if !strings.Contains(body, "already models every RPKI protocol") {
		t.Error("with nothing left to import the page should say so")
	}

	// The imported session is in the RTR table now, not in the read-only block.
	page := env.do(t, "GET", "/rpki", nil).Body.String()
	if !strings.Contains(page, `href="/rpki/rpki1/edit"`) {
		t.Error("the imported session does not show up as an RTR server")
	}
	if strings.Contains(page, "does not model") {
		t.Error("the imported session still shows in the unmanaged block")
	}
}

// Only the model is written, so adopting a router's RTR sessions works on a
// read-only instance, which is exactly the case the lab and a viewer run.
func TestRPKISeedImportsInReadOnlyMode(t *testing.T) {
	env := newTestEnv(t, true)
	withUnmodelledFeed(t, env)

	env.do(t, "POST", "/rpki/seed", url.Values{"include": {"rpki1"}})
	if _, err := env.store.GetRPKIServerByName("rpki1"); err != nil {
		t.Errorf("read-only birdy did not import the RTR server: %v", err)
	}
	if len(env.fc.restarts) != 0 || len(env.fc.calls) != 0 {
		t.Errorf("read-only birdy sent BIRD a write: restarts=%q calls=%q", env.fc.restarts, env.fc.calls)
	}
}

// BIRD omits the port line for the RTR default and hides an inactive timer. A
// seeded server must fall back to 323 and birdy's retry default rather than
// storing zero, which the form reads as "leave BIRD's default alone".
func TestSeedRPKIServerDefaultsWhatBIRDHides(t *testing.T) {
	srv, note := seedRPKIServerFromCache("rpki1", birdc.RPKICache{
		CacheServer: "192.0.2.10", Refresh: 900, Expire: 172800,
	})
	if srv.Port != store.DefaultRTRPort {
		t.Errorf("Port = %d, want %d when BIRD prints no port line", srv.Port, store.DefaultRTRPort)
	}
	if srv.Retry != 90 {
		t.Errorf("Retry = %d, want birdy's default 90 when BIRD hides the timer", srv.Retry)
	}
	if !strings.Contains(note, "retry") {
		t.Errorf("note = %q, should name the timer that was assumed", note)
	}
}
