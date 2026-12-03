package birdc

import "fmt"

// Status is the result of "show status".
type Status struct {
	Version      string
	RouterID     string
	Hostname     string
	CurrentTime  string
	LastReboot   string
	LastReconfig string
	Message      string // terminal line, e.g. "Daemon is up and running"
}

// ProtocolSummary is one row of "show protocols".
type ProtocolSummary struct {
	Name  string
	Proto string
	Table string
	State string
	Since string
	Info  string
}

// ChannelDetail is one address-family channel of a protocol (e.g. ipv4/ipv6 on a BGP session).
type ChannelDetail struct {
	AFI               string // "ipv4" or "ipv6"
	State             string
	Table             string
	Preference        string
	ImportFilter      string
	ExportFilter      string
	ImportLimit       string
	ImportLimitAction string
	RoutesImported    int
	// RoutesFiltered is what the import filter rejected. BIRD only prints it
	// when the channel keeps filtered routes, so zero can mean "none" or
	// "not reported".
	RoutesFiltered  int
	RoutesExported  int
	RoutesPreferred int
	// RoutesReported is set when the channel's "Routes:" line was read. BIRD
	// prints it for every channel that is not DOWN, so an UP channel without it
	// is a cut-off reply: its zero counts are lines that never arrived.
	RoutesReported bool
}

// ProtocolDetail is the result of "show protocols all <name>", covering any
// protocol type. BGP-specific fields are empty for non-BGP protocols.
type ProtocolDetail struct {
	Summary ProtocolSummary

	// BGP-specific
	BGPState        string
	NeighborAddress string
	NeighborAS      string
	LocalAS         string
	NeighborID      string
	SessionType     string // e.g. "external multihop AS4"
	SourceAddress   string
	HoldTimer       string
	KeepaliveTimer  string

	Channels []ChannelDetail

	// RPKI is the RTR session state of an RPKI protocol; nil for any other kind.
	RPKI *RPKICache

	// RawLines holds every detail line verbatim, for anything the
	// structured fields above don't capture yet.
	RawLines []string
}

// RPKICache is what BIRD reports about an RPKI protocol's session with its RTR
// cache.
//
// The serial is the only field that says whether the ROA data is moving. BIRD's
// "Last update" is the last *successful refresh*: a cache that keeps answering
// "nothing new" — a stale anycast backend, seen in production — resets it every
// refresh interval while the serial and the ROA table stand still, and the
// expire timer resets with it, so the stale table never expires either.
type RPKICache struct {
	Status  string // the cache state: "Established", "Connecting", "Transport-Error", …
	Version int    // the RTR version in use, or the one BIRD will try next
	// VersionReported is set when BIRD printed the version line, which it does for
	// every cache it runs. 0 is a real RTR version (RFC 6810), so the value alone
	// cannot tell "version 0" from "not read".
	VersionReported bool
	// SessionID and Serial are -1 until the cache has assigned a session and the
	// first sync has completed (BIRD prints "---").
	SessionID int64
	Serial    int64
	// LastUpdate is BIRD's text, e.g. "before 4.059 s"; empty before the first sync.
	LastUpdate string

	// CacheServer is the RTR endpoint as BIRD prints it: the host string from the
	// config, which may be a name or an address. Empty when BIRD printed no cache
	// block at all, which it does for a protocol that is administratively down.
	CacheServer string
	// CachePort is 0 when BIRD printed no line, which it does only for the RTR
	// default port of the transport in use (323 over TCP, 22 over SSH). Do not
	// read 0 as "unset endpoint".
	CachePort int
	// Transport is what BIRD printed for the RTR transport: "Unprotected over
	// TCP", "TCP-MD5" or "SSHv2". Empty for BIRD that predates the transports,
	// which only ever spoke plain TCP, so absence is not an unknown transport.
	Transport string
	// Refresh, Retry and Expire are the configured intervals in seconds, read off
	// BIRD's "remaining/configured" timer line. 0 means BIRD hid the timer because
	// it was inactive, not that the interval is unset: an established session
	// hides the retry timer, a down one hides refresh and expire.
	Refresh, Retry, Expire int
}

// ROAs sums the routes imported into the protocol's roa4 and roa6 channels —
// the size of the table this cache contributes. Channels come from the same
// ProtocolDetail. Reported is set per family BIRD printed a count for: a channel
// that is down has no Routes line, and that zero is an absence, not a count.
func (c RPKICache) ROAs(channels []ChannelDetail) (roa4, roa6 int, roa4Reported, roa6Reported bool) {
	for _, ch := range channels {
		switch ch.AFI {
		case "roa4":
			roa4 += ch.RoutesImported
			roa4Reported = roa4Reported || ch.RoutesReported
		case "roa6":
			roa6 += ch.RoutesImported
			roa6Reported = roa6Reported || ch.RoutesReported
		}
	}
	return roa4, roa6, roa4Reported, roa6Reported
}

// RouteEntry is one route within a "show route" family reply.
type RouteEntry struct {
	Network    string
	Type       string // unicast, unreachable, blackhole, prohibit
	Protocol   string
	Since      string
	From       string // present for e.g. route-reflected / multihop routes
	Primary    bool   // marked '*' — the best/selected route
	Preference int
	ASPath     string // raw bracketed AS-path/origin text, e.g. "AS64496i"
	NextHop    string // "via <ip> on <iface>" or "dev <iface>", raw

	// The fields below are only populated by "show route ... all", which emits
	// per-route BGP attribute detail lines. They are zero for a summary query.
	// BIRD 2 and BIRD 3 spell these attributes differently on the wire; the
	// parser normalises both spellings, see ParseRoutesWithMode.
	Origin      string      // BGP.origin / bgp_origin, e.g. "IGP" / "Incomplete"
	LocalPref   string      // BGP.local_pref / bgp_local_pref, kept as text (absent on eBGP-learned)
	MED         string      // BGP.med / bgp_med
	Communities []Community // BGP.community + BGP.large_community / bgp_community + bgp_large_community, in wire order

	// Attrs holds every detail line no structured field above consumed, verbatim.
	Attrs []string
}

// Community is a BGP community read off a route's detail lines. A standard
// community has two parts (A:B); a large community has three (A:B:C).
type Community struct {
	Large   bool
	A, B, C int64
}

// String renders the tuple the way BIRD writes it, e.g. "(65535, 666)".
func (c Community) String() string {
	if c.Large {
		return fmt.Sprintf("(%d, %d, %d)", c.A, c.B, c.C)
	}
	return fmt.Sprintf("(%d, %d)", c.A, c.B)
}

// RouteTable groups routes returned for one BIRD routing table.
type RouteTable struct {
	Name   string
	Routes []RouteEntry
}

// RouteCountEntry is one line of "show route count".
type RouteCountEntry struct {
	Table    string
	Routes   int
	Networks int
}
