package birdc

import (
	"fmt"
	"slices"
	"testing"
)

func TestParseStatusBird3(t *testing.T) {
	st, err := ParseStatus(mustFrame(t, fixtureBird3ShowStatus))
	if err != nil {
		t.Fatal(err)
	}
	want := Status{
		Version:      "3.3.4",
		RouterID:     "192.0.2.1",
		Hostname:     "r1.example.net",
		CurrentTime:  "2026-12-03 01:03:49.341",
		LastReboot:   "2026-12-03 01:03:39.243",
		LastReconfig: "2026-12-03 01:03:39.243",
		Message:      "Daemon is up and running",
	}
	if st != want {
		t.Errorf("got %+v, want %+v", st, want)
	}
}

func TestParseProtocolsBird3(t *testing.T) {
	rows, err := ParseProtocols(mustFrame(t, fixtureBird3ShowProtocols))
	if err != nil {
		t.Fatal(err)
	}
	want := []ProtocolSummary{
		{Name: "device1", Proto: "Device", Table: "---", State: "up", Since: "01:03:39.243"},
		{Name: "direct1", Proto: "Direct", Table: "---", State: "up", Since: "01:03:39.243"},
		{Name: "static4", Proto: "Static", Table: "master4", State: "up", Since: "01:03:39.243"},
		{Name: "static6", Proto: "Static", Table: "master6", State: "up", Since: "01:03:39.243"},
		{Name: "rpki1", Proto: "RPKI", Table: "---", State: "up", Since: "01:03:39.244", Info: "Established"},
		{Name: "to_r2", Proto: "BGP", Table: "---", State: "up", Since: "01:03:43.251", Info: "Established"},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("rows = %+v, want %+v", rows, want)
	}
}

func TestParseRouteCountBird3(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		want    []RouteCountEntry
	}{
		{
			name:    "plain count lists every table",
			fixture: fixtureBird3ShowRouteCount,
			want: []RouteCountEntry{
				{Table: "master4", Routes: 7, Networks: 5},
				{Table: "master6", Routes: 2, Networks: 2},
				{Table: "rpki4", Routes: 38, Networks: 38},
				{Table: "rpki6", Routes: 1, Networks: 1},
			},
		},
		{
			// BIRD 3 prints a line for every table even when the where-clause
			// matches nothing; those zero rows must not be dropped.
			name:    "filtered count keeps zero rows",
			fixture: fixtureBird3ShowRouteWhereLargeCommunityCount,
			want: []RouteCountEntry{
				{Table: "master4", Routes: 1, Networks: 5},
				{Table: "master6", Routes: 0, Networks: 2},
				{Table: "rpki4", Routes: 0, Networks: 38},
				{Table: "rpki6", Routes: 0, Networks: 1},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRouteCount(mustFrame(t, tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("entries = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestParseRoutesBird3Attributes covers the BIRD 3 per-route block: attributes
// are printed bare ("bgp_origin: IGP") and every route carries its own 1012
// block, so a parser that keeps the BIRD 2 spelling leaves Origin, MED,
// LocalPref and Communities empty while silently filing the values in Attrs.
func TestParseRoutesBird3Attributes(t *testing.T) {
	tables, err := ParseRoutesWithMode(mustFrame(t, fixtureBird3ShowRouteProtocolAll), Mode3)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || tables[0].Name != "master4" {
		t.Fatalf("tables = %+v, want one master4 table", tables)
	}
	routes := tables[0].Routes
	if len(routes) != 4 {
		t.Fatalf("got %d routes, want 4: %+v", len(routes), routes)
	}

	egp := routes[0]
	if egp.Network != "203.0.113.0/24" || egp.Protocol != "to_r2" || egp.Primary {
		t.Errorf("first route summary = %+v, want non-best 203.0.113.0/24 from to_r2", egp)
	}
	if egp.Origin != "EGP" || egp.LocalPref != "100" || egp.MED != "" {
		t.Errorf("first route attrs = origin %q, local_pref %q, med %q; want EGP/100/none", egp.Origin, egp.LocalPref, egp.MED)
	}
	if egp.ASPath != "AS64500e" {
		t.Errorf("first route AS path = %q, want AS64500e (EGP origin marker)", egp.ASPath)
	}
	if egp.NextHop != "via 203.0.113.57 on eth0" {
		t.Errorf("first route next hop = %q", egp.NextHop)
	}
	wantEGP := []Community{{A: 65535, B: 700}, {Large: true, A: 64496, B: 2, C: 1}}
	if !slices.Equal(egp.Communities, wantEGP) {
		t.Errorf("first route communities = %v, want %v", egp.Communities, wantEGP)
	}

	minimal := routes[1]
	if minimal.Network != "203.0.113.56/30" || minimal.Origin != "IGP" || minimal.LocalPref != "100" || minimal.MED != "" {
		t.Errorf("route without med/communities = %+v", minimal)
	}
	if len(minimal.Communities) != 0 {
		t.Errorf("route without communities got %v", minimal.Communities)
	}

	full := routes[2]
	if full.Network != "198.51.100.0/24" || !full.Primary || full.MED != "50" || full.LocalPref != "300" {
		t.Errorf("route with the full attribute block = %+v", full)
	}
	wantFull := []Community{
		{A: 65000, B: 100},
		{A: 65535, B: 100},
		{Large: true, A: 64496, B: 1, C: 1000},
	}
	if !slices.Equal(full.Communities, wantFull) {
		t.Errorf("full communities = %v, want %v", full.Communities, wantFull)
	}
	wantAttrs := []string{
		"preference: 100",
		"from: 203.0.113.57",
		"source: BGP",
		"bgp_path: 64496 64500",
		"bgp_next_hop: 203.0.113.57",
		"Internal route handling values: 0L 9G 0S id 4",
	}
	if !slices.Equal(full.Attrs, wantAttrs) {
		t.Errorf("remaining attrs = %v, want %v", full.Attrs, wantAttrs)
	}

	incomplete := routes[3]
	if incomplete.Origin != "Incomplete" || incomplete.ASPath != "AS64500?" {
		t.Errorf("incomplete route = origin %q, as path %q; want Incomplete/AS64500?", incomplete.Origin, incomplete.ASPath)
	}
	wantIncomplete := []Community{{Large: true, A: 65551, B: 2, C: 1}}
	if !slices.Equal(incomplete.Communities, wantIncomplete) {
		t.Errorf("incomplete route communities = %v, want %v", incomplete.Communities, wantIncomplete)
	}
}

// TestParseRoutesBird3ExportNoExport pins that "show route export/noexport
// <peer>" returns the channel's routes without reading a stored export table:
// the command evaluates the output filter when it runs (nest/rt-show.c
// rt_show_net runs ec->out_filter). Only "show route export table
// <peer>.<channel>" reads that table.
func TestParseRoutesBird3ExportNoExport(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		want    []string
	}{
		{
			name:    "export",
			fixture: fixtureBird3ShowRouteExport,
			want: []string{
				`203.0.113.0/24 unreachable static4 primary=true pref=200 next=""`,
				`203.0.113.56/30 unicast direct1 primary=true pref=240 next="dev eth0"`,
			},
		},
		{
			name:    "noexport",
			fixture: fixtureBird3ShowRouteNoExport,
			want:    []string{`198.18.0.0/15 blackhole static4 primary=true pref=200 next=""`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tables, err := ParseRoutesWithMode(mustFrame(t, tc.fixture), Mode3)
			if err != nil {
				t.Fatal(err)
			}
			if len(tables) != 1 || tables[0].Name != "master4" {
				t.Fatalf("tables = %+v, want one master4 table", tables)
			}
			var got []string
			for _, r := range tables[0].Routes {
				got = append(got, bird3RouteSignature(r))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("routes = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestParseRoutesBird3WrappedCommunities covers a community list that does not
// fit one CLI line. BIRD prints the rest of the list on bare continuation lines
// that carry no attribute name, so a parser keyed on the name alone keeps only
// the tuples before the first wrap. The route right behind the wrapped one has
// no communities, which is where a continuation line credited to the wrong
// route would show up.
func TestParseRoutesBird3WrappedCommunities(t *testing.T) {
	tables, err := ParseRoutesWithMode(mustFrame(t, fixtureBird3ShowRouteProtocolAllWrapped), Mode3)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || len(tables[0].Routes) != 4 {
		t.Fatalf("tables = %+v, want master4 with 4 routes", tables)
	}
	routes := tables[0].Routes

	wrapped := routes[0]
	if wrapped.Network != "192.0.2.0/24" {
		t.Fatalf("first route = %+v, want 192.0.2.0/24", wrapped)
	}
	// 45 standard communities, then 30 large ones; the tuples from 44 on are
	// printed on the continuation lines.
	if got := len(wrapped.Communities); got != 75 {
		t.Fatalf("communities = %d, want 75: %v", got, wrapped.Communities)
	}
	for _, tc := range []struct {
		index int
		want  Community
	}{
		{index: 43, want: Community{A: 65000, B: 44}},
		{index: 44, want: Community{A: 65000, B: 45}},
		{index: 45, want: Community{Large: true, A: 64496, B: 1, C: 1}},
		{index: 74, want: Community{Large: true, A: 64496, B: 4, C: 30}},
	} {
		if got := wrapped.Communities[tc.index]; got != tc.want {
			t.Errorf("community[%d] = %v, want %v", tc.index, got, tc.want)
		}
	}

	next := routes[1]
	wantAttrs := []string{"preference: 200", "source: static", "Internal route handling values: 0L 1G 0S id 2"}
	if next.Network != "198.18.0.0/15" || len(next.Communities) != 0 || !slices.Equal(next.Attrs, wantAttrs) {
		t.Errorf("route after the wrapped one = %+v, want no communities and attrs %v", next, wantAttrs)
	}

	oneLine := routes[2]
	wantOneLine := []Community{{A: 65535, B: 666}, {Large: true, A: 64496, B: 2, C: 1}}
	if !slices.Equal(oneLine.Communities, wantOneLine) {
		t.Errorf("one-line communities = %v, want %v", oneLine.Communities, wantOneLine)
	}
}

// bird3RouteSignature projects the fields export/noexport replies must agree
// on; timestamps and detail lines differ between captures.
func bird3RouteSignature(r RouteEntry) string {
	return fmt.Sprintf("%s %s %s primary=%t pref=%d next=%q", r.Network, r.Type, r.Protocol, r.Primary, r.Preference, r.NextHop)
}

// TestParseProtocolDetailBird3 covers the BIRD 3 BGP detail block: the channel
// gained "Import state"/"Export state"/"Send hold timer" lines and a protocol
// level "Created:" line, while "Routes:" and the BGP fields stay as on 2.x.
func TestParseProtocolDetailBird3(t *testing.T) {
	d, err := ParseProtocolDetail(mustFrame(t, fixtureBird3ShowProtocolsAllBGP))
	if err != nil {
		t.Fatal(err)
	}
	if d.Summary != (ProtocolSummary{Name: "to_r2", Proto: "BGP", Table: "---", State: "up", Since: "01:03:43.251", Info: "Established"}) {
		t.Errorf("summary = %+v", d.Summary)
	}
	if d.BGPState != "Established" || d.NeighborAddress != "203.0.113.57" || d.NeighborID != "192.0.2.2" {
		t.Errorf("BGP identity = %q / %q / %q", d.BGPState, d.NeighborAddress, d.NeighborID)
	}
	if d.NeighborAS != "64496" || d.LocalAS != "65551" || d.SessionType != "external AS4" {
		t.Errorf("AS fields = %q / %q, session %q", d.NeighborAS, d.LocalAS, d.SessionType)
	}
	if d.SourceAddress != "203.0.113.58" || d.HoldTimer != "226.978/240" || d.KeepaliveTimer != "62.956/80" {
		t.Errorf("address/timers = %q / %q / %q", d.SourceAddress, d.HoldTimer, d.KeepaliveTimer)
	}
	if d.RPKI != nil {
		t.Errorf("RPKI = %+v on a BGP protocol, want nil", *d.RPKI)
	}
	if len(d.Channels) != 1 {
		t.Fatalf("got %d channels, want 1: %+v", len(d.Channels), d.Channels)
	}
	ch := d.Channels[0]
	if ch.AFI != "ipv4" || ch.State != "UP" || ch.Table != "master4" || ch.Preference != "100" {
		t.Errorf("channel = %+v", ch)
	}
	if ch.ImportFilter != "r1_import" || ch.ExportFilter != "r1_export" {
		t.Errorf("filters = %q / %q; the Import/Export state lines must not overwrite them", ch.ImportFilter, ch.ExportFilter)
	}
	if ch.ImportLimit != "" || ch.ImportLimitAction != "" {
		t.Errorf("import limit = %q action %q, want empty: this neighbor has no limit", ch.ImportLimit, ch.ImportLimitAction)
	}
	if ch.RoutesImported != 4 || ch.RoutesExported != 2 || ch.RoutesPreferred != 2 || !ch.RoutesReported {
		t.Errorf("route counts = %+v, want 4 imported, 2 exported, 2 preferred", ch)
	}
}

// TestParseProtocolDetailBird3RPKI pins the RTR fields BIRD 3.3.4 prints:
// protocol version 2 and a serial number of 0, which is a real value and must
// stay distinguishable from the "---" BIRD prints before the first sync.
func TestParseProtocolDetailBird3RPKI(t *testing.T) {
	d, err := ParseProtocolDetail(mustFrame(t, fixtureBird3ShowProtocolsAllRPKI))
	if err != nil {
		t.Fatal(err)
	}
	if d.RPKI == nil {
		t.Fatal("RPKI = nil, want the cache state")
	}
	want := RPKICache{Status: "Established", Version: 2, VersionReported: true, SessionID: 48992, Serial: 0, LastUpdate: "before 10.097 s",
		CacheServer: "192.0.2.10", CachePort: 3323, Transport: "Unprotected over TCP", Refresh: 60, Expire: 600}
	if *d.RPKI != want {
		t.Errorf("RPKI = %+v, want %+v", *d.RPKI, want)
	}
	if roa4, roa6, rec4, rec6 := d.RPKI.ROAs(d.Channels); roa4 != 38 || roa6 != 1 || !rec4 || !rec6 {
		t.Errorf("ROAs = %d/%d reported %v/%v, want 38/1 reported", roa4, roa6, rec4, rec6)
	}
	if len(d.Channels) != 2 || d.Channels[0].AFI != "roa4" || d.Channels[1].AFI != "roa6" {
		t.Fatalf("channels = %+v, want roa4 then roa6", d.Channels)
	}
	if d.Channels[0].Table != "rpki4" || d.Channels[1].Table != "rpki6" {
		t.Errorf("channel tables = %q / %q, want rpki4/rpki6", d.Channels[0].Table, d.Channels[1].Table)
	}
}
