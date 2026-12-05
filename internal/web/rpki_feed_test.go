package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/store"
)

// withLiveFeed puts an enabled RTR server "cf" in the model and a matching RPKI
// protocol in BIRD, stuck on session 25012 / serial 1, and re-polls so the
// poller has read it.
func withLiveFeed(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := env.store.CreateRPKIServer(store.RPKIServer{
		Name: "cf", Host: "rtr.rpki.cloudflare.com", Port: 8282, Enabled: true, Refresh: 900, Expire: 172800,
	}); err != nil {
		t.Fatal(err)
	}
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "cf", Proto: "RPKI", Table: "---", State: "up", Since: "2026-11-12", Info: "Established"})
	env.fc.details["cf"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{Status: "Established", Version: 1, VersionReported: true, SessionID: 25012, Serial: 1, LastUpdate: "before 621.000 s",
			CacheServer: "192.0.2.30", CachePort: 3323, Transport: "Unprotected over TCP"},
		Channels: []birdc.ChannelDetail{
			{AFI: "roa4", State: "UP", RoutesImported: 795569, RoutesReported: true},
			{AFI: "roa6", State: "UP", RoutesImported: 237784, RoutesReported: true},
		},
	}
	env.srv.poller.Run(cancelledCtx())
}

// The RPKI page answers "is this feed's data moving?" — session, serial, how
// long birdy has seen that serial stand still, and how many ROAs it holds (the
// number to compare with another router on the same cache).
func TestRPKIPageShowsFeedState(t *testing.T) {
	env := newTestEnv(t, false)
	withLiveFeed(t, env)
	body := env.do(t, "GET", "/rpki", nil).Body.String()
	for _, want := range []string{"session 25012", "serial 1", "795,569", "237,784", "RTR v1"} {
		if !strings.Contains(body, want) {
			t.Errorf("RPKI page is missing %q", want)
		}
	}
	if !strings.Contains(body, `action="/rpki/cf/restart"`) {
		t.Error("an enabled, live feed should offer a restart")
	}
}

// The "In BIRD" badge and the payload's up flag follow the protocol state BIRD
// prints. RPKI is not BGP, so State is the whole story: up is up, anything else
// is not, whatever the RTR session's own status still says.
func TestRPKILiveRowsFollowTheProtocolState(t *testing.T) {
	env := newTestEnv(t, false)
	withLiveFeed(t, env)

	body := env.do(t, "GET", "/rpki", nil).Body.String()
	if !strings.Contains(body, `badge-success"><span class="dot"></span>Established`) {
		t.Error("a running RPKI protocol does not show in the up badge")
	}
	if up := liveUp(t, env, "cf"); up == nil {
		t.Error("the API carries no up flag for the running RPKI protocol")
	} else if !*up {
		t.Error("the API reports the running RPKI protocol as down")
	}

	for i := range env.fc.protocols {
		if env.fc.protocols[i].Name == "cf" {
			env.fc.protocols[i].State = "down"
			env.fc.protocols[i].Info = ""
		}
	}
	env.srv.poller.Run(cancelledCtx())

	body = env.do(t, "GET", "/rpki", nil).Body.String()
	if !strings.Contains(body, `badge-danger"><span class="dot"></span>down`) {
		t.Error("a stopped RPKI protocol does not show in the down badge")
	}
	if up := liveUp(t, env, "cf"); up == nil {
		t.Error("the API carries no up flag for the stopped RPKI protocol")
	} else if *up {
		t.Error("the API reports the stopped RPKI protocol as up")
	}
}

// liveUp reads one protocol's up flag from the RPKI payload, nil when the answer
// carries no flag at all: absent and false are different claims.
func liveUp(t *testing.T, env *testEnv, name string) *bool {
	t.Helper()
	var payload struct {
		Live map[string]struct {
			Up *bool `json:"up"`
		} `json:"live"`
	}
	if err := json.Unmarshal([]byte(env.do(t, "GET", "/api/rpki", nil).Body.String()), &payload); err != nil {
		t.Fatalf("decode the RPKI payload: %v", err)
	}
	return payload.Live[name].Up
}

func TestRPKIRestart(t *testing.T) {
	env := newTestEnv(t, false)
	withLiveFeed(t, env)
	rec := env.do(t, "POST", "/rpki/cf/restart", url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("restart: %d %s", rec.Code, rec.Body.String())
	}
	if len(env.fc.restarts) != 1 || env.fc.restarts[0] != "cf" {
		t.Fatalf("restarts = %q, want [cf]", env.fc.restarts)
	}
	// It is an operator acting on the live router, so it belongs on the timeline.
	events, err := env.store.ListEvents(20, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Kind == store.EventRPKIRestart && strings.Contains(e.Message, "cf") {
			found = true
		}
	}
	if !found {
		t.Errorf("no %s event for the restart: %+v", store.EventRPKIRestart, events)
	}
}

// A viewer never issues write commands to BIRD, and "restart" is one.
func TestRPKIRestartRefusedReadOnly(t *testing.T) {
	env := newTestEnv(t, true)
	withLiveFeed(t, env)
	env.do(t, "POST", "/rpki/cf/restart", url.Values{})
	if len(env.fc.restarts) != 0 {
		t.Fatalf("read-only birdy restarted %q", env.fc.restarts)
	}
	if body := env.do(t, "GET", "/rpki", nil).Body.String(); strings.Contains(body, `action="/rpki/cf/restart"`) {
		t.Error("read-only birdy should not offer a restart")
	}
}

// Only feeds birdy manages can be restarted from here: the name in the URL must
// be an RTR server in the model.
func TestRPKIRestartUnknownServer(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.do(t, "POST", "/rpki/edge_v4/restart", url.Values{})
	if rec.Code != http.StatusNotFound {
		t.Errorf("restarting a non-RTR protocol: %d, want 404", rec.Code)
	}
	if len(env.fc.restarts) != 0 {
		t.Errorf("restarted %q", env.fc.restarts)
	}
}

func TestRPKIFormSavesMaxVersion(t *testing.T) {
	env := newTestEnv(t, false)
	form := url.Values{
		"name": {"cf"}, "host": {"rtr.rpki.cloudflare.com"}, "port": {"8282"},
		"refresh": {"900"}, "retry": {"90"}, "expire": {"172800"}, "enabled": {"on"}, "maxVersion": {"1"},
	}
	if rec := env.do(t, "POST", "/rpki/new", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	srv, err := env.store.GetRPKIServerByName("cf")
	if err != nil {
		t.Fatal(err)
	}
	if srv.MaxVersion != 1 {
		t.Errorf("MaxVersion = %d, want 1", srv.MaxVersion)
	}
	body := env.do(t, "GET", "/rpki/cf/edit", nil).Body.String()
	if !strings.Contains(body, `<option value="1" selected>`) {
		t.Error("the edit form should show the pinned version selected")
	}
}

func TestKernelNetlinkRxBufferSavedFromForm(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.SaveSettings(store.Settings{RouterLabel: "rtr1", RouterID: "192.0.2.1"}); err != nil {
		t.Fatal(err)
	}
	identity := func(mb string) url.Values {
		return url.Values{"routerLabel": {"rtr1"}, "routerId": {"192.0.2.1"}, "localAsn": {"64500"}, "kernelNetlinkRxBufferMb": {mb}}
	}

	env.do(t, "POST", "/settings/identity", identity("32"))
	if got, _, _ := env.store.GetSettings(); got.KernelNetlinkRxBufferMB != 32 {
		t.Fatalf("KernelNetlinkRxBufferMB = %d, want 32", got.KernelNetlinkRxBufferMB)
	}

	rec := env.do(t, "POST", "/settings/identity", identity("100000"))
	if !strings.Contains(rec.Body.String(), "MiB between 1 and") {
		t.Error("an absurd buffer size should be refused on the form")
	}
	if got, _, _ := env.store.GetSettings(); got.KernelNetlinkRxBufferMB != 32 {
		t.Errorf("a refused value was saved: %d", got.KernelNetlinkRxBufferMB)
	}
}

// The feed numbers are what a monitoring system compares across routers.
func TestMetricsRPKIFeeds(t *testing.T) {
	env := newTestEnvMetrics(t)
	if err := env.store.SaveSettings(store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SaveAccessWhitelist("192.0.2.0/24\n127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	env.srv.reloadAccess()
	withLiveFeed(t, env)

	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`birdy_rpki_feed_established{name="cf"} 1`,
		`birdy_rpki_roas{name="cf",afi="ipv4"} 795569`,
		`birdy_rpki_roas{name="cf",afi="ipv6"} 237784`,
		`birdy_rpki_serial{name="cf"} 1`,
		`# TYPE birdy_rpki_serial_unchanged_seconds gauge`,
		`birdy_rpki_serial_unchanged_seconds{name="cf"}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

// withUnmodelledRPKISessions puts three RPKI protocols into BIRD that no model
// server names: one established with data, one before its first sync, and one
// the poller has not read yet. It re-polls so the page has the protocol list and
// the feeds for the first two.
func withUnmodelledRPKISessions(t *testing.T, env *testEnv) {
	t.Helper()
	for _, row := range []struct{ name, info string }{
		{name: "rpki1", info: "Established"},
		{name: "rpki2", info: "Connecting"},
		{name: "rpki3", info: "Established"},
	} {
		env.fc.protocols = append(env.fc.protocols,
			birdc.ProtocolSummary{Name: row.name, Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: row.info})
	}
	env.fc.details["rpki1"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{
			Status: "Established", Version: 2, VersionReported: true, SessionID: 34595, Serial: 7,
			CacheServer: "192.0.2.30", CachePort: 3323, Transport: "Unprotected over TCP",
		},
		Channels: []birdc.ChannelDetail{
			{AFI: "roa4", State: "UP", RoutesImported: 812, RoutesReported: true},
			{AFI: "roa6", State: "UP", RoutesImported: 211, RoutesReported: true},
		},
	}
	// BIRD prints no port line for the transport's default, and the SSH default is
	// not the plain-TCP one.
	env.fc.details["rpki2"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{Status: "Connecting", Version: 2, VersionReported: true, SessionID: -1, Serial: -1, CacheServer: "2001:db8::31", Transport: "SSHv2"},
	}
	// rpki3 has no detail entry: the poller has not read it, so it has no feed.
	env.srv.poller.Run(cancelledCtx())
}

// The page lists the RTR sessions BIRD runs that the model does not name, with
// the numbers the poller already read, and without a new socket query.
func TestRPKIPageListsUnmanagedRTRSessions(t *testing.T) {
	env := newTestEnv(t, false)
	withUnmodelledRPKISessions(t, env)

	reads := env.fc.detailCalls
	body := html.UnescapeString(env.do(t, "GET", "/rpki", nil).Body.String())
	if env.fc.detailCalls != reads {
		t.Errorf("the RPKI page asked BIRD for %d detail read(s); it should answer from the poller", env.fc.detailCalls-reads)
	}
	for _, want := range []string{
		"does not model",
		"rpki1", "192.0.2.30:3323", "Unprotected over TCP", "RTR v2", "session 34595", "serial 7", "812 + 211 ROAs",
		"rpki2", "[2001:db8::31]:22", "SSHv2", "Connecting, no data yet",
		"rpki3",
		"adopts one into the model",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the RPKI page does not list the unmanaged sessions: missing %q", want)
		}
	}
	// A session without a first sync has no session or serial yet, and one the
	// poller has not read shows nothing at all: neither may be filled with zeros.
	if strings.Contains(body, "session -1") || strings.Contains(body, ">:323<") {
		t.Error("an unmanaged row invented data for a session that has none")
	}
	// The unread session's endpoint, state and numbers all say they are not read:
	// an endpoint BIRD was never asked for must not be guessed from the port alone.
	if got := strings.Count(body, "not read yet"); got != 3 {
		t.Errorf("the page says %q %d times, want 3 for the unread session's endpoint, version and session", "not read yet", got)
	}
	for _, forbidden := range []string{`href="/rpki/rpki1/edit"`, `action="/rpki/rpki1/restart"`} {
		if strings.Contains(body, forbidden) {
			t.Errorf("the unmanaged block offers the write affordance %q", forbidden)
		}
	}
}

// A model server owns the session of its own name, whatever endpoint the model
// has: BIRD acts on protocol names, and the session must not be listed twice.
// The name set is taken before paging, so it holds with the model row on a later
// page too.
func TestRPKIPageUnmanagedBlockSkipsModelledSessions(t *testing.T) {
	env := newTestEnv(t, false)
	if _, err := env.store.CreateRPKIServer(store.RPKIServer{
		Name: "rpki1", Host: "192.0.2.99", Port: 3323, Enabled: true, Refresh: 900, Expire: 172800,
	}); err != nil {
		t.Fatal(err)
	}
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "rpki1", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"})
	env.fc.details["rpki1"] = birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{Status: "Established", Version: 2, VersionReported: true, SessionID: 34595, Serial: 7, CacheServer: "192.0.2.30", CachePort: 3323},
	}
	env.srv.poller.Run(cancelledCtx())

	// Page one holds only "cloudflare"; the model row for rpki1 is on page two.
	body := env.do(t, "GET", "/rpki?limit=1&soffset=0", nil).Body.String()
	if !strings.Contains(body, "rows 1\u20131 of 2") {
		t.Fatal("the page does not show the first of the model's two RTR servers")
	}
	if strings.Contains(body, "does not model") {
		t.Error("a modelled session must not appear in the unmanaged block")
	}
	if strings.Contains(body, "192.0.2.30") {
		t.Error("the modelled session's live endpoint shows up as an unmanaged one")
	}
}

// The poller keeps a feed for a while after its protocol disappears. The block
// follows the protocol list, so that cache cannot draw a session BIRD no longer
// runs.
func TestRPKIPageUnmanagedBlockSkipsFeedsWithoutAProtocol(t *testing.T) {
	env := newTestEnv(t, false)
	withUnmodelledRPKISessions(t, env)

	env.fc.protocols = slices.DeleteFunc(env.fc.protocols, func(p birdc.ProtocolSummary) bool { return p.Name == "rpki1" })
	env.srv.poller.Run(cancelledCtx())
	if _, held := env.srv.poller.RPKIFeeds()["rpki1"]; !held {
		t.Fatal("the poller dropped the feed as well; this test would prove nothing")
	}

	body := env.do(t, "GET", "/rpki", nil).Body.String()
	if strings.Contains(body, "rpki1") {
		t.Error("the page draws an RTR session BIRD no longer reports")
	}
	if !strings.Contains(body, "rpki2") {
		t.Error("the unmanaged block lost a session BIRD still reports")
	}
}

// A feed the poller retains after BIRD stopped listing its protocol is not a
// reading. The page hides it, and the payload carries neither it nor any of its
// last numbers and endpoint, so a central view cannot draw the old session as the
// current one. The poller keeps them, so a protocol that comes back continues its
// serial clock instead of starting over.
func TestRPKIPagePublishesNothingForAFeedBIRDStoppedListing(t *testing.T) {
	env := newTestEnv(t, false)
	withLiveFeed(t, env)

	env.fc.protocols = slices.DeleteFunc(env.fc.protocols, func(p birdc.ProtocolSummary) bool { return p.Name == "cf" })
	env.srv.poller.Run(cancelledCtx())

	body := html.UnescapeString(env.do(t, "GET", "/rpki", nil).Body.String())
	if !strings.Contains(body, `href="/rpki/cf/edit"`) {
		t.Error("the modelled server disappeared from the page; this test would prove nothing")
	}
	for _, forbidden := range []string{"session 25012", "serial unchanged for", "795,569"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("the page still shows the retained feed's %q", forbidden)
		}
	}

	api := env.do(t, "GET", "/api/rpki", nil).Body.String()
	var payload struct {
		Feeds map[string]json.RawMessage `json:"feeds"`
	}
	if err := json.Unmarshal([]byte(api), &payload); err != nil {
		t.Fatalf("decode the RPKI payload: %v", err)
	}
	if _, carried := payload.Feeds["cf"]; carried {
		t.Error("the payload carries a feed for a protocol BIRD no longer lists")
	}
	for _, forbidden := range []string{"25012", "795569", "192.0.2.30"} {
		if strings.Contains(api, forbidden) {
			t.Errorf("the payload still carries the retained feed's %q", forbidden)
		}
	}

	if f, held := env.srv.poller.RPKIFeeds()["cf"]; !held || !f.Retained() || f.Cache.SessionID != 25012 {
		t.Errorf("the poller dropped the last reading: %+v (held=%v)", f, held)
	}
}

// rpkiDetailReply is the reply shape readFrame builds for "show protocols all
// <name>": the header block, the one summary row, then the detail block.
func rpkiDetailReply(name, info string, detail ...string) birdc.Reply {
	return birdc.Reply{
		Blocks: []birdc.Block{
			{Code: 2002, Lines: []string{"Name       Proto      Table      State  Since         Info"}},
			{Code: 1002, Lines: []string{name + " RPKI --- up 12:18:37.239 " + info}},
			{Code: 1006, Lines: detail},
		},
		Terminal: birdc.Block{Code: 0},
	}
}

// withParsedFeed puts a model server "cf" in the model and fills the poller's
// feed for it from a real BIRD reply, so the page is asserted against what the
// parser read rather than a hand-built struct.
func withParsedFeed(t *testing.T, env *testEnv, reply birdc.Reply) {
	t.Helper()
	if _, err := env.store.CreateRPKIServer(store.RPKIServer{
		Name: "cf", Host: "192.0.2.30", Port: 3323, Enabled: true, Refresh: 900, Expire: 172800,
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := birdc.ParseProtocolDetail(reply)
	if err != nil {
		t.Fatal(err)
	}
	if detail.RPKI == nil {
		t.Fatal("the reply is not an RPKI protocol; the page would assert nothing")
	}
	env.fc.protocols = append(env.fc.protocols,
		birdc.ProtocolSummary{Name: "cf", Proto: "RPKI", Table: "---", State: "up", Since: "2026-12-03", Info: "Established"})
	env.fc.details["cf"] = detail
	env.srv.poller.Run(cancelledCtx())
}

// RTR version 0 is RFC 6810 and BIRD negotiates it, session and serial 0 are
// values, and a family whose count BIRD printed is a reading even at zero. The family
// BIRD printed nothing for is left out of the count, so the reading cannot be mistaken
// for a total.
func TestRPKIPageFeedSummaryKeepsAReportedZero(t *testing.T) {
	env := newTestEnv(t, false)
	withParsedFeed(t, env, rpkiDetailReply("cf", "Established",
		"  Cache server:     192.0.2.30",
		"  Status:           Established",
		"  Protocol version: 0",
		"  Session ID:       0",
		"  Serial number:    0",
		"  Last update:      before 3.000 s",
		"  Channel roa4",
		"    State:          UP",
		"    Routes:         0 imported, 0 exported, 0 preferred",
	))

	body := html.UnescapeString(env.do(t, "GET", "/rpki", nil).Body.String())
	for _, want := range []string{"session 0", "serial 0", "RTR v0", "IPv4 0 ROAs"} {
		if !strings.Contains(body, want) {
			t.Errorf("the feed summary lost the reported zero: missing %q", want)
		}
	}
	if strings.Contains(body, "no data yet") {
		t.Error("a feed with session 0 and serial 0 reads as never synced")
	}
}

// A protocol BIRD does not run has no cache block, so there is no version, no status
// and no count. None of them may be zero-filled into "RTR v0", a dangling
// ", no data yet" or a count that names the families it never read.
func TestRPKIPageFeedSummaryWithoutACacheBlock(t *testing.T) {
	env := newTestEnv(t, false)
	withParsedFeed(t, env, rpkiDetailReply("cf", ""))

	body := html.UnescapeString(env.do(t, "GET", "/rpki", nil).Body.String())
	for _, want := range []string{"no data yet", "not reported"} {
		if !strings.Contains(body, want) {
			t.Errorf("the feed summary invents a value where BIRD printed none: missing %q", want)
		}
	}
	for _, forbidden := range []string{"v0", ", no data yet", "session -1", "IPv4", "IPv6", "serial unchanged"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("the feed summary renders %q for a cache BIRD never printed", forbidden)
		}
	}
}

// The API keeps version, roas4 and roas6 as numbers, because that is what a
// consumer of the payload has parsed since the feed existed. Which of them were
// read travels in a separate presence field: 0 is a real RTR version and a real
// count, so the number alone cannot tell the two apart.
func TestRPKIFeedPayloadKeepsNumbersAndPresence(t *testing.T) {
	t.Run("reported zero and an unprinted family", func(t *testing.T) {
		env := newTestEnv(t, false)
		withParsedFeed(t, env, rpkiDetailReply("cf", "Established",
			"  Cache server:     192.0.2.30",
			"  Status:           Established",
			"  Protocol version: 0",
			"  Session ID:       0",
			"  Serial number:    0",
			"  Last update:      before 3.000 s",
			"  Channel roa4",
			"    State:          UP",
			"    Routes:         0 imported, 0 exported, 0 preferred",
		))

		var payload struct {
			Feeds map[string]struct {
				Version  *int            `json:"version"`
				ROAs4    *int            `json:"roas4"`
				ROAs6    *int            `json:"roas6"`
				Reported map[string]bool `json:"reported"`
			} `json:"feeds"`
		}
		body := env.do(t, "GET", "/api/rpki", nil).Body.String()
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatalf("decode the RPKI payload: %v", err)
		}
		feed := payload.Feeds["cf"]
		// A nil pointer after decoding means the wire held null or no value; the
		// contract is a number that consumers can read without a check.
		for name, value := range map[string]*int{"version": feed.Version, "roas4": feed.ROAs4, "roas6": feed.ROAs6} {
			if value == nil || *value != 0 {
				t.Errorf("%s = %v on the wire, want the number 0", name, value)
			}
		}
		if !feed.Reported["version"] || !feed.Reported["roas4"] {
			t.Errorf("reported = %v, want the version and IPv4 zero marked as read", feed.Reported)
		}
		if feed.Reported["roas6"] {
			t.Error("the IPv6 count is marked as read although BIRD printed no Routes line")
		}
	})

	t.Run("everything read", func(t *testing.T) {
		env := newTestEnv(t, false)
		withLiveFeed(t, env)
		body := env.do(t, "GET", "/api/rpki", nil).Body.String()
		if strings.Contains(body, `"reported"`) {
			t.Error("a feed whose numbers were all read carries a presence field")
		}
		if !strings.Contains(body, `"version":1`) {
			t.Error("the payload lost the version number")
		}
	})
}
