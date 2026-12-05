package poller

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/birdc"
)

// rpkiInterval is how often the poller reads each RPKI protocol's detail. ROA
// data moves on a scale of minutes to hours; a socket round trip per feed on
// every session poll would buy nothing.
const rpkiInterval = time.Minute

// rpkiForget is how long a feed missing from "show protocols" is remembered.
// BIRD can answer partially while it reloads ROA tables, and that must not
// reset how long a serial has stood still; a feed removed by an apply ages out.
const rpkiForget = 10 * time.Minute

// RPKIFeed is the poller's view of one RPKI protocol's session with its RTR
// cache.
type RPKIFeed struct {
	Cache birdc.RPKICache
	// ROAs4 and ROAs6 are the ROAs this feed holds in the rpki4/rpki6 tables. They
	// are the number to compare across routers fed by the same cache: a feed that
	// is connected and refreshing but stuck on an old serial falls behind here.
	ROAs4, ROAs6 int
	// ROAs4Reported and ROAs6Reported say BIRD printed that family's count. A down
	// channel prints no Routes line, and that zero is an absence, not a count.
	ROAs4Reported, ROAs6Reported bool
	// ROATables names the tables this feed's roa channels fill. Their entries are
	// ROAs, so they are kept out of every route count whatever they are called.
	ROATables []string
	// SerialSince is when birdy first saw the current session and serial. BIRD's
	// "Last update" resets on every refresh even when the cache has nothing new,
	// so this is the only clock on how long the data has stood still. It starts
	// when birdy starts, so it understates the age after a restart of birdy.
	SerialSince time.Time
	// CheckedAt is the last successful read of the feed.
	CheckedAt time.Time
	// retainedSince is set while the feed is carried forward because BIRD's
	// protocol list did not include it. Its cache and serial clock are the values
	// from before that reply, and no read has confirmed them since.
	retainedSince time.Time
	// retriedAt is when a read of this retained feed failed, so the next attempt
	// waits out rpkiInterval: the first reply after a gap is read at once, a retry
	// that keeps failing costs one round trip per interval, not one per poll.
	retriedAt time.Time
}

// Retained reports whether this feed is carried forward after BIRD stopped
// listing its protocol. That keeps the serial clock across a partial reply, but
// the cache in it is the last known one, not a current reading: a caller that
// shows session or ROA numbers must wait for a successful read again.
func (f RPKIFeed) Retained() bool { return !f.retainedSince.IsZero() }

// retryPending reports whether a failed retry of this retained feed still has to
// wait out rpkiInterval. The whole-set read falling due does not lift that wait:
// a schedule says nothing new about the feed, only an operator does.
func (f RPKIFeed) retryPending(now time.Time) bool {
	if !f.Retained() || f.retriedAt.IsZero() {
		return false
	}
	return now.Sub(f.retriedAt) < rpkiInterval
}

// SerialAge is how long the feed's serial has stood still, as far as birdy has
// seen. How long is too long depends on the cache: a healthy public cache has
// been seen to go hours without a new serial, so this is a number to show and to
// compare, not a verdict on its own.
func (f RPKIFeed) SerialAge(now time.Time) time.Duration {
	if f.SerialSince.IsZero() {
		return 0
	}
	return now.Sub(f.SerialSince)
}

// RPKIFeeds returns a copy of the latest view of every RPKI protocol, by name,
// including feeds carried forward after BIRD stopped listing them (see Retained).
func (p *Poller) RPKIFeeds() map[string]RPKIFeed {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.rpki)
}

// RPKIProtocol is one RPKI protocol BIRD listed, with the poller's reading of
// whether it is up. RPKI is not BGP, so BIRD's State is the whole story (see
// sessionUp), and the reading travels with the row so a view cannot arrive at a
// second definition of "up".
type RPKIProtocol struct {
	Summary birdc.ProtocolSummary
	Up      bool
}

// RPKIState is one complete RPKI refresh: the RPKI protocols BIRD listed and the
// feeds held for them. Feeds for a protocol the list no longer carries are left
// out; the poller keeps them for their serial clock, not as state to draw.
type RPKIState struct {
	Protocols []RPKIProtocol
	Feeds     map[string]RPKIFeed
	// Err is the failure the last poll recorded, if any. It can be newer than the
	// view above, which a failed poll leaves untouched.
	Err error
}

// RPKIState returns the last completed RPKI refresh, so a caller cannot pair a
// feed with a protocol table from a different poll. It lags the session snapshot
// while a refresh is in flight, which is what keeps the pair whole. It copies
// only those two: the rest of the snapshot is much larger and no RPKI view needs
// it.
func (p *Poller) RPKIState() RPKIState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	st := RPKIState{Feeds: make(map[string]RPKIFeed, len(p.rpki)), Err: p.snap.Err}
	for _, proto := range p.rpkiProtocols {
		st.Protocols = append(st.Protocols, proto)
		if f, seen := p.rpki[proto.Summary.Name]; seen {
			st.Feeds[proto.Summary.Name] = f
		}
	}
	return st
}

// RefreshRPKISoon makes the next poll re-read the RPKI feeds instead of waiting
// out rpkiInterval — after an operator restarted one, so the page shows the new
// session within seconds. Safe to call from any goroutine.
func (p *Poller) RefreshRPKISoon() { p.rpkiRefresh.Store(true) }

// refreshRPKI publishes one RPKI view: the RPKI protocols of this poll and the
// feeds held for them, replaced together under the lock so no caller pairs a row
// with a feed of another poll. Which feeds exist follows every reply; only the
// detail read is gated by rpkiInterval. rpkiProtos must already be RPKI-only.
// Runs only on the poll goroutine: p.rpki and p.rpkiProtocols are written under
// the lock and read without it here, their only writer.
func (p *Poller) refreshRPKI(ctx context.Context, rpkiProtos []birdc.ProtocolSummary, now time.Time) {
	readAll, forced := p.rpkiReadDue(now)
	if readAll {
		p.lastRPKI = now
	}

	// Sized by the feeds already held, not by the protocol table: a full-table
	// router lists thousands of protocols and a handful of RPKI feeds.
	next := make(map[string]RPKIFeed, len(p.rpki))
	for _, proto := range rpkiProtos {
		prior, seen := p.rpki[proto.Name]
		// A feed with a current reading is only re-read by the interval read; one
		// whose retry failed waits out its backoff either way.
		if seen && !forced && (prior.retryPending(now) || (!readAll && !prior.Retained())) {
			next[proto.Name] = prior
			continue
		}
		f, read := p.readRPKIFeed(ctx, proto.Name, prior, seen, now)
		if !read {
			// A transient read failure says nothing about the feed; keep what we knew.
			if seen {
				if prior.Retained() {
					prior.retriedAt = now
				}
				next[proto.Name] = prior
			}
			continue
		}
		next[proto.Name] = f
	}

	if len(next) == 0 && len(p.rpki) == 0 && len(rpkiProtos) == 0 {
		return // no RPKI protocol before or now: nothing to publish or age out
	}

	p.mu.Lock()
	for name, f := range p.rpki {
		if _, current := next[name]; current {
			continue
		}
		// BIRD stopped listing it: carry it for the serial clock, unless it has been
		// gone long enough to be a protocol an apply removed.
		if now.Sub(f.CheckedAt) >= rpkiForget {
			continue
		}
		if f.retainedSince.IsZero() {
			f.retainedSince = now
		}
		next[name] = f
	}
	p.rpki = next
	p.rpkiProtocols = rpkiProtocolRows(rpkiProtos)
	p.mu.Unlock()
}

// rpkiProtocolRows reads each listed RPKI protocol's session state once, in the
// poll that listed it. RPKI is not BGP, so sessionUp always has a usable answer
// for these rows and only its verdict travels.
func rpkiProtocolRows(protos []birdc.ProtocolSummary) []RPKIProtocol {
	rows := make([]RPKIProtocol, 0, len(protos))
	for _, proto := range protos {
		up, _ := sessionUp(proto)
		rows = append(rows, RPKIProtocol{Summary: proto, Up: up})
	}
	return rows
}

// rpkiReadDue reports whether this poll reads every feed's detail, and whether an
// operator asked for it. A feed without a current reading is read whatever this
// says (see refreshRPKI): a name BIRD lists again after a reply that lacked it
// must not wait out the interval. The request is consumed here, so one "read
// soon" covers one poll.
func (p *Poller) rpkiReadDue(now time.Time) (all, forced bool) {
	forced = p.rpkiRefresh.Swap(false)
	return forced || p.lastRPKI.IsZero() || now.Sub(p.lastRPKI) >= rpkiInterval, forced
}

// ROATables returns the tables the RPKI feeds fill, as their roa channels last
// named them.
func (p *Poller) ROATables() map[string]bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	tables := map[string]bool{}
	for _, f := range p.rpki {
		for _, t := range f.ROATables {
			tables[t] = true
		}
	}
	return tables
}

// readRPKIFeed reads one feed's detail and reports whether the reading is usable.
// A failed read returns false: it says nothing about the feed, so the caller
// keeps what it knew.
func (p *Poller) readRPKIFeed(ctx context.Context, name string, prior RPKIFeed, seen bool, now time.Time) (RPKIFeed, bool) {
	d, err := p.client.ProtocolDetail(ctx, name)
	if err != nil || d.RPKI == nil {
		return RPKIFeed{}, false
	}
	f := RPKIFeed{Cache: *d.RPKI, CheckedAt: now, SerialSince: now}
	f.ROAs4, f.ROAs6, f.ROAs4Reported, f.ROAs6Reported = d.RPKI.ROAs(d.Channels)
	for _, c := range d.Channels {
		if strings.HasPrefix(c.AFI, "roa") && c.Table != "" {
			f.ROATables = append(f.ROATables, c.Table)
		}
	}
	// Serials are per session: the same number under a new session is new data.
	// A feed that was retained keeps its clock here, so a reply that lost the
	// protocol does not reset how long its data has stood still.
	if seen && prior.Cache.SessionID == f.Cache.SessionID && prior.Cache.Serial == f.Cache.Serial {
		f.SerialSince = prior.SerialSince
	}
	return f, true
}
