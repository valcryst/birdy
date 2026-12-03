package poller

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
)

func rpkiProto(name string) birdc.ProtocolSummary {
	return birdc.ProtocolSummary{Name: name, Proto: "RPKI", Table: "---", State: "up", Since: "12:00:00", Info: "Established"}
}

func rpkiDetail(session, serial int64, roa4, roa6 int) birdc.ProtocolDetail {
	return birdc.ProtocolDetail{
		RPKI: &birdc.RPKICache{Status: "Established", Version: 1, VersionReported: true, SessionID: session, Serial: serial, LastUpdate: "before 3.000 s"},
		Channels: []birdc.ChannelDetail{
			{AFI: "roa4", State: "UP", RoutesImported: roa4, RoutesReported: true},
			{AFI: "roa6", State: "UP", RoutesImported: roa6, RoutesReported: true},
		},
	}
}

// The serial is the only clock on how fresh a feed's data is: BIRD's own "Last
// update" resets on every refresh even when the cache has nothing new. The
// poller must remember when it first saw the current serial, and only move
// that mark when the serial (or the session) actually changes.
func TestRPKIFeedTracksHowLongTheSerialStoodStill(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": rpkiDetail(25012, 1, 795569, 237784)}}
	p := New(fc, openTestStore(t), time.Second, nil)
	protos := []birdc.ProtocolSummary{rpkiProto("cf")}
	t0 := time.Date(2026, 11, 12, 23, 10, 0, 0, time.UTC)

	p.refreshRPKI(context.Background(), protos, t0)
	f := p.RPKIFeeds()["cf"]
	if f.Cache.Serial != 1 || f.ROAs4 != 795569 || f.ROAs6 != 237784 || !f.SerialSince.Equal(t0) {
		t.Fatalf("first sight = %+v, want serial 1, the ROA counts, and SerialSince = t0", f)
	}

	// Hours of refreshes that bring nothing new: the mark must not move.
	for _, after := range []time.Duration{time.Hour, 4 * time.Hour, 96 * time.Hour} {
		p.refreshRPKI(context.Background(), protos, t0.Add(after))
	}
	f = p.RPKIFeeds()["cf"]
	if !f.SerialSince.Equal(t0) {
		t.Errorf("SerialSince moved to %v with the serial unchanged, want %v", f.SerialSince, t0)
	}
	if age := f.SerialAge(t0.Add(96 * time.Hour)); age != 96*time.Hour {
		t.Errorf("SerialAge = %v, want 96h", age)
	}

	// A new serial moves it.
	fc.detail["cf"] = rpkiDetail(25012, 2, 796982, 238005)
	t1 := t0.Add(97 * time.Hour)
	p.refreshRPKI(context.Background(), protos, t1)
	if f = p.RPKIFeeds()["cf"]; !f.SerialSince.Equal(t1) || f.ROAs4 != 796982 {
		t.Errorf("after a new serial: %+v, want SerialSince = %v and the new count", f, t1)
	}

	// So does a new session with the same serial number: serials are per session,
	// so serial 2 of one session says nothing about serial 2 of another.
	fc.detail["cf"] = rpkiDetail(14447, 2, 796982, 238005)
	t2 := t1.Add(time.Hour)
	p.refreshRPKI(context.Background(), protos, t2)
	if f = p.RPKIFeeds()["cf"]; !f.SerialSince.Equal(t2) {
		t.Errorf("a new session kept SerialSince %v, want %v", f.SerialSince, t2)
	}
}

// Reading a feed costs a socket round trip; the data moves on a scale of
// minutes to hours, so the poller reads it once a rpkiInterval, not every poll.
func TestRPKIFeedIsReadOncePerInterval(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": rpkiDetail(1, 1, 10, 5)}}
	p := New(fc, openTestStore(t), time.Second, nil)
	protos := []birdc.ProtocolSummary{rpkiProto("cf")}
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)

	p.refreshRPKI(context.Background(), protos, t0)
	fc.detail["cf"] = rpkiDetail(1, 2, 11, 5)
	p.refreshRPKI(context.Background(), protos, t0.Add(rpkiInterval/2))
	if got := p.RPKIFeeds()["cf"].Cache.Serial; got != 1 {
		t.Errorf("serial = %d half an interval later, want the feed not re-read (1)", got)
	}
	p.refreshRPKI(context.Background(), protos, t0.Add(rpkiInterval))
	if got := p.RPKIFeeds()["cf"].Cache.Serial; got != 2 {
		t.Errorf("serial = %d a full interval later, want it re-read (2)", got)
	}
}

// After an operator restarts a feed, or an apply adds one, the page should not
// wait up to a minute to show it.
func TestRPKIFeedIsReadAtOnceWhenAskedOrNew(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{
		"cf":    rpkiDetail(1, 1, 10, 5),
		"local": rpkiDetail(7, 40, 12, 6),
	}}
	p := New(fc, openTestStore(t), time.Second, nil)
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf")}, t0)

	// A feed that was not there before is read on the next poll.
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf"), rpkiProto("local")}, t0.Add(time.Second))
	if _, ok := p.RPKIFeeds()["local"]; !ok {
		t.Error("a newly appeared feed was not read until the interval passed")
	}

	// A restart asks for a re-read on the next poll.
	fc.detail["cf"] = rpkiDetail(2, 1, 10, 5)
	p.RefreshRPKISoon()
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf"), rpkiProto("local")}, t0.Add(2*time.Second))
	if got := p.RPKIFeeds()["cf"].Cache.SessionID; got != 2 {
		t.Errorf("session = %d after RefreshRPKISoon, want the new session (2)", got)
	}

	// A restart while a reappeared feed's failed retry is still waiting out
	// rpkiInterval reads it too: the operator asked, a schedule is no request.
	fc.detailErr = map[string]error{"cf": errors.New("birdc: read: i/o timeout")}
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("local")}, t0.Add(3*time.Second))
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf"), rpkiProto("local")}, t0.Add(4*time.Second))
	if got, want := fc.detailReads["cf"], 3; got != want {
		t.Fatalf("cf detail reads = %d, want %d: the reappearance was not read at once", got, want)
	}
	fc.detailErr = nil
	fc.detail["cf"] = rpkiDetail(3, 1, 10, 5)
	p.RefreshRPKISoon()
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf"), rpkiProto("local")}, t0.Add(5*time.Second))
	if got := p.RPKIFeeds()["cf"].Cache.SessionID; got != 3 {
		t.Errorf("session = %d after RefreshRPKISoon, want the restarted session (3) though the retry wait had not passed", got)
	}
}

// A hiccup must not reset the clock. A failed detail read, or a "show protocols"
// reply that came back without the feed (BIRD answers partially while it reloads
// ROA tables), keeps the last known state; only a feed gone for longer than
// rpkiForget — removed by an apply — is dropped.
func TestRPKIFeedSurvivesHiccups(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": rpkiDetail(25012, 1, 100, 50)}}
	p := New(fc, openTestStore(t), time.Second, nil)
	protos := []birdc.ProtocolSummary{rpkiProto("cf")}
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	p.refreshRPKI(context.Background(), protos, t0)

	fc.detailErr = map[string]error{"cf": errors.New("birdc: read: i/o timeout")}
	p.refreshRPKI(context.Background(), protos, t0.Add(rpkiInterval))
	f := p.RPKIFeeds()["cf"]
	if !f.SerialSince.Equal(t0) || f.ROAs4 != 100 {
		t.Errorf("after a failed read: %+v, want the last known state", f)
	}
	// BIRD still lists the protocol, so the failure is a socket hiccup, not a
	// vanished session: the page keeps showing the last reading.
	if f.Retained() {
		t.Error("a failed detail read hid the feed as if BIRD had stopped listing it")
	}
	fc.detailErr = nil

	p.refreshRPKI(context.Background(), nil, t0.Add(2*rpkiInterval))
	f, ok := p.RPKIFeeds()["cf"]
	if !ok || !f.SerialSince.Equal(t0) || !f.CheckedAt.Equal(t0) {
		t.Errorf("after a reply without the feed: %+v (present=%v), want the last reading and its clock", f, ok)
	}
	if !f.Retained() {
		t.Error("a feed BIRD no longer lists is presented as a current reading")
	}

	p.refreshRPKI(context.Background(), nil, t0.Add(rpkiForget+rpkiInterval))
	if _, ok := p.RPKIFeeds()["cf"]; ok {
		t.Error("a feed missing for longer than rpkiForget is still listed")
	}
}

// BIRD lists a protocol again after a reply that lacked it. The detail from
// before must not come back as current: the first reply after the gap is read at
// once, whatever the interval says, and a failed read leaves the old session
// retained instead of serving it as the current one.
func TestRPKIFeedReadsAProtocolThatReappearsBeforeShowingIt(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": rpkiDetail(25012, 1, 100, 50)}}
	p := New(fc, openTestStore(t), time.Second, nil)
	protos := []birdc.ProtocolSummary{rpkiProto("cf")}
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	p.refreshRPKI(context.Background(), protos, t0)

	p.refreshRPKI(context.Background(), nil, t0.Add(rpkiInterval))
	if f := p.RPKIFeeds()["cf"]; !f.Retained() {
		t.Fatalf("feed = %+v, want it retained after the protocol disappeared", f)
	}

	// The same name is back with a new session, but the read fails: the old
	// session must not reappear as the current one.
	fc.detail["cf"] = rpkiDetail(14447, 9, 120, 60)
	fc.detailErr = map[string]error{"cf": errors.New("birdc: read: i/o timeout")}
	p.refreshRPKI(context.Background(), protos, t0.Add(rpkiInterval+time.Second))
	if f := p.RPKIFeeds()["cf"]; !f.Retained() || f.Cache.SessionID != 25012 {
		t.Errorf("feed = %+v after a failed read, want the retained old reading", f)
	}

	// The failed retry waits out rpkiInterval from the attempt; the next read after
	// that wait picks the new session up.
	fc.detailErr = nil
	p.refreshRPKI(context.Background(), protos, t0.Add(2*rpkiInterval+2*time.Second))
	f := p.RPKIFeeds()["cf"]
	if f.Retained() || f.Cache.SessionID != 14447 || f.Cache.Serial != 9 || f.ROAs4 != 120 {
		t.Errorf("feed = %+v, want the fresh session after a successful read", f)
	}
}

// The full poll reads RPKI feeds, and only RPKI protocols.
func TestPollReadsRPKIFeeds(t *testing.T) {
	fc := &fakeClient{
		polls: [][]birdc.ProtocolSummary{{bgp("edge_v4", "up", "Established"), rpkiProto("cf")}},
		detail: map[string]birdc.ProtocolDetail{
			"edge_v4": {Channels: []birdc.ChannelDetail{{AFI: "ipv4", State: "UP", RoutesImported: 10}}},
			"cf":      rpkiDetail(25012, 1, 795569, 237784),
		},
	}
	p := New(fc, openTestStore(t), time.Second, nil)
	p.poll(context.Background())
	feeds := p.RPKIFeeds()
	if len(feeds) != 1 || feeds["cf"].ROAs4 != 795569 {
		t.Errorf("RPKIFeeds = %+v, want exactly the cf feed", feeds)
	}
}

// A count BIRD did not print is not a count of zero. BIRD prints the Routes line
// only for a channel that is up, so a down roa6 channel leaves its zero as an
// absence that the page must name.
func TestRPKIFeedKeepsPerFamilyROAEvidence(t *testing.T) {
	detail := rpkiDetail(25012, 1, 0, 0)
	detail.Channels[1].State, detail.Channels[1].RoutesReported = "DOWN", false
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": detail}}
	p := New(fc, openTestStore(t), time.Second, nil)
	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf")}, time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC))

	f := p.RPKIFeeds()["cf"]
	if !f.ROAs4Reported || f.ROAs4 != 0 {
		t.Errorf("IPv4 count = %d reported %v, want a reported zero", f.ROAs4, f.ROAs4Reported)
	}
	if f.ROAs6Reported {
		t.Error("IPv6 count reported without a Routes line")
	}
}

// A feed BIRD lists again after a reply that lacked it is read at once, and a
// read that keeps failing waits out rpkiInterval instead of running on every
// poll. Neither may pull the healthy feeds off their own interval.
func TestRPKIFeedRetriesAReappearanceWithoutTouchingHealthyFeeds(t *testing.T) {
	fc := &fakeClient{detail: map[string]birdc.ProtocolDetail{"cf": rpkiDetail(1, 1, 10, 5), "local": rpkiDetail(7, 40, 12, 6)}}
	p := New(fc, openTestStore(t), time.Second, nil)
	both := []birdc.ProtocolSummary{rpkiProto("cf"), rpkiProto("local")}
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	p.refreshRPKI(context.Background(), both, t0)

	p.refreshRPKI(context.Background(), []birdc.ProtocolSummary{rpkiProto("cf")}, t0.Add(10*time.Second))
	if !p.RPKIFeeds()["local"].Retained() {
		t.Fatal("local was not retained after the reply that lacked it; this test would prove nothing")
	}

	// The name is back and its read fails: that attempt happens at once, so the
	// operator does not see the old session for a minute.
	fc.detailErr = map[string]error{"local": errors.New("birdc: read: i/o timeout")}
	p.refreshRPKI(context.Background(), both, t0.Add(20*time.Second))
	if got := fc.detailReads["local"]; got != 2 {
		t.Fatalf("local detail reads = %d, want 2: the reappearance was not read at once", got)
	}

	// Further polls inside the interval retry neither the failing feed nor the
	// healthy one; a retry on every poll is what rpkiInterval rules out.
	for _, after := range []time.Duration{30 * time.Second, 40 * time.Second, 50 * time.Second} {
		p.refreshRPKI(context.Background(), both, t0.Add(after))
	}
	if got, want := fc.detailReads["local"], 2; got != want {
		t.Errorf("local detail reads = %d, want %d before the interval", got, want)
	}
	if got, want := fc.detailReads["cf"], 1; got != want {
		t.Errorf("cf detail reads = %d, want %d: a retried feed reread the healthy one", got, want)
	}

	// The interval read covers the healthy feed, but not the one whose retry
	// failed: that wait runs from the attempt, not from the schedule.
	p.refreshRPKI(context.Background(), both, t0.Add(rpkiInterval))
	if got, want := fc.detailReads["cf"], 2; got != want {
		t.Errorf("cf detail reads = %d, want %d: the interval read skipped a healthy feed", got, want)
	}
	if got, want := fc.detailReads["local"], 2; got != want {
		t.Errorf("local detail reads = %d, want %d: the interval read shortened the retry wait", got, want)
	}

	// Once the wait is over, the next poll reads it instead of waiting for another
	// whole-set read.
	fc.detailErr = nil
	p.refreshRPKI(context.Background(), both, t0.Add(rpkiInterval+20*time.Second))
	if got, want := fc.detailReads["local"], 3; got != want {
		t.Errorf("local detail reads = %d, want %d once the wait is over", got, want)
	}
	if f := p.RPKIFeeds()["local"]; f.Retained() || f.Cache.SessionID != 7 {
		t.Errorf("local = %+v, want the fresh session once the retry went through", f)
	}
}

// rpkiStateNames lists the protocol names of a captured RPKI view, so a test can
// compare which rows the view serves.
func rpkiStateNames(state RPKIState) []string {
	names := make([]string, 0, len(state.Protocols))
	for _, proto := range state.Protocols {
		names = append(names, proto.Summary.Name)
	}
	return names
}

// The protocol rows and the feeds a page draws are published as one view: while
// the poll is still reading detail off the socket, RPKIState must answer with the
// view the poll before published, not with the incoming protocol table.
func TestRPKIStateIsCapturedFromOnePoll(t *testing.T) {
	fc := &fakeClient{
		polls: [][]birdc.ProtocolSummary{{rpkiProto("cf"), rpkiProto("keep")}, {rpkiProto("keep")}},
		detail: map[string]birdc.ProtocolDetail{
			"cf":   rpkiDetail(25012, 1, 100, 50),
			"keep": rpkiDetail(7, 3, 10, 5),
		},
	}
	p := New(fc, openTestStore(t), time.Second, nil)
	p.poll(context.Background())

	var reads int
	fc.onDetail = func(name string) {
		reads++
		for _, proto := range p.Snapshot().Protocols {
			if proto.Name == "cf" {
				t.Error("the snapshot still lists cf during the detail read")
			}
		}
		if _, held := p.RPKIFeeds()["cf"]; !held {
			t.Fatal("the poller dropped the feed during the read; this test would prove nothing")
		}
		state := p.RPKIState()
		if got := rpkiStateNames(state); !slices.Equal(got, []string{"cf", "keep"}) {
			t.Errorf("RPKIState.Protocols during the read = %v, want the view of the poll before", got)
		}
		if f, paired := state.Feeds["cf"]; !paired || f.Retained() {
			t.Errorf("cf feed during the read = %+v (paired=%v), want the reading of the view still served", f, paired)
		}
	}
	p.RefreshRPKISoon()
	p.poll(context.Background())
	if reads == 0 {
		t.Fatal("the poll read no detail; this test would prove nothing")
	}
	if f := p.RPKIFeeds()["cf"]; !f.Retained() || f.Cache.SessionID != 25012 {
		t.Errorf("cf = %+v, want it carried forward for its serial clock", f)
	}
	state := p.RPKIState()
	if got := rpkiStateNames(state); !slices.Equal(got, []string{"keep"}) {
		t.Errorf("RPKIState.Protocols = %v, want only the protocol BIRD still lists", got)
	}
	if _, paired := state.Feeds["cf"]; paired {
		t.Error("the captured view pairs a feed with a protocol table that does not list it")
	}
}

// A name BIRD lists again after a reply that lacked it must not be paired with
// the feed of the session it replaced. Until the refresh has read it, the view
// stays the complete one from the poll before; a failed read publishes the feed
// as retained, never as the old session.
func TestRPKIStateNeverPairsAReappearanceWithItsPredecessor(t *testing.T) {
	fc := &fakeClient{
		polls: [][]birdc.ProtocolSummary{
			{rpkiProto("cf"), rpkiProto("keep")},
			{rpkiProto("keep")},
			{rpkiProto("cf"), rpkiProto("keep")},
		},
		detail: map[string]birdc.ProtocolDetail{
			"cf":   rpkiDetail(25012, 1, 100, 50),
			"keep": rpkiDetail(7, 3, 10, 5),
		},
	}
	p := New(fc, openTestStore(t), time.Second, nil)
	p.poll(context.Background())

	p.poll(context.Background())
	if got := rpkiStateNames(p.RPKIState()); !slices.Equal(got, []string{"keep"}) {
		t.Fatalf("RPKIState.Protocols = %v, want only keep after the reply that lacked cf", got)
	}

	// cf is back under a new session, and its read fails.
	fc.detail["cf"] = rpkiDetail(14447, 9, 120, 60)
	fc.detailErr = map[string]error{"cf": errors.New("birdc: read: i/o timeout")}
	var checked bool
	fc.onDetail = func(name string) {
		if name != "cf" {
			return
		}
		checked = true
		listed := false
		for _, proto := range p.Snapshot().Protocols {
			listed = listed || proto.Name == "cf"
		}
		if !listed {
			t.Fatal("the session snapshot does not list cf yet; this test would prove nothing")
		}
		if got := rpkiStateNames(p.RPKIState()); !slices.Equal(got, []string{"keep"}) {
			t.Errorf("RPKIState.Protocols during the read = %v, want the view published before", got)
		}
	}
	p.poll(context.Background())
	if !checked {
		t.Fatal("the reappearance was not read; this test would prove nothing")
	}
	state := p.RPKIState()
	if got := rpkiStateNames(state); !slices.Equal(got, []string{"cf", "keep"}) {
		t.Fatalf("RPKIState.Protocols = %v, want BIRD's rows once the refresh completed", got)
	}
	f, paired := state.Feeds["cf"]
	if !paired || !f.Retained() {
		t.Errorf("cf feed = %+v (paired=%v), want it published as retained after the failed read", f, paired)
	}
}
