package birdc

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ParseStatus parses the reply to "show status".
func ParseStatus(r Reply) (Status, error) {
	var st Status
	for _, line := range r.Lines() {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "BIRD "):
			st.Version = strings.TrimPrefix(line, "BIRD ")
		case strings.HasPrefix(line, "Router ID is "):
			st.RouterID = strings.TrimPrefix(line, "Router ID is ")
		case strings.HasPrefix(line, "Hostname is "):
			st.Hostname = strings.TrimPrefix(line, "Hostname is ")
		case strings.HasPrefix(line, "Current server time is "):
			st.CurrentTime = strings.TrimPrefix(line, "Current server time is ")
		case strings.HasPrefix(line, "Last reboot on "):
			st.LastReboot = strings.TrimPrefix(line, "Last reboot on ")
		case strings.HasPrefix(line, "Last reconfiguration on "):
			st.LastReconfig = strings.TrimPrefix(line, "Last reconfiguration on ")
		}
	}
	st.Message = strings.TrimSpace(r.Terminal.Lines[0])
	return st, nil
}

var (
	reProtoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reProtoTime = regexp.MustCompile(`^\d{2}:\d{2}(:\d{2}(\.\d+)?)?$`)
)

// parseProtocolRow parses one "show protocols" summary row. BIRD prints these
// with minimum-width columns, so a protocol name longer than its column — e.g.
// "originate_ANNOUNCE_V4", exactly the kind of name birdy generates — overflows
// and pushes every later field to the right. Slicing at fixed header offsets then
// reads the wrong bytes (the table lands where the state was, the name gets cut,
// and the row is miscounted as down). Splitting on whitespace avoids that: the
// leading fields (name, proto, table, state) never contain spaces. Only Since (a
// timestamp — one token for a date or time, two for "date time") and Info (free
// text, possibly empty) can, so they are separated by shape, not position.
func parseProtocolRow(row string) (ProtocolSummary, bool) {
	f := strings.Fields(row)
	if len(f) < 4 {
		return ProtocolSummary{}, false
	}
	s := ProtocolSummary{Name: f[0], Proto: f[1], Table: f[2], State: f[3]}
	rest := f[4:]
	n := 0
	if n < len(rest) && reProtoDate.MatchString(rest[n]) {
		n++
		if n < len(rest) && reProtoTime.MatchString(rest[n]) {
			n++
		}
	} else if n < len(rest) && reProtoTime.MatchString(rest[n]) {
		n++
	}
	s.Since = strings.Join(rest[:n], " ")
	s.Info = strings.Join(rest[n:], " ")
	return s, true
}

// ErrUnexpectedReply marks a reply that arrived whole but is not shaped like an
// answer, such as "show protocols" with no table under its header. The socket
// worked, so unlike a dial or read error it says nothing about BIRD being down;
// callers use errors.Is to tell the two apart.
var ErrUnexpectedReply = errors.New("unexpected reply shape")

// ParseProtocols parses the reply to "show protocols" into one row per protocol.
func ParseProtocols(r Reply) ([]ProtocolSummary, error) {
	if len(r.Blocks) < 2 {
		return nil, fmt.Errorf("birdc: show protocols: %w", ErrUnexpectedReply)
	}

	// r.Blocks[0] is the header row; every later block holds protocol rows.
	var out []ProtocolSummary
	for _, blk := range r.Blocks[1:] {
		for _, row := range blk.Lines {
			if s, ok := parseProtocolRow(row); ok {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

var (
	reHold      = regexp.MustCompile(`^Hold timer:\s*(\S+)`)
	reKeepalive = regexp.MustCompile(`^Keepalive timer:\s*(\S+)`)
	reChannel   = regexp.MustCompile(`^Channel (\S+)`)
	reRoutes    = regexp.MustCompile(`^Routes:\s*(\d+) imported(?:,\s*(\d+) filtered)?,\s*(\d+) exported,\s*(\d+) preferred`)
)

// ParseProtocolDetail parses the reply to "show protocols all <name>". It
// works for any protocol type: fields that don't apply (e.g. BGP fields on a
// static protocol) are left zero-valued, and RawLines always holds the full
// detail text so nothing is silently lost.
func ParseProtocolDetail(r Reply) (ProtocolDetail, error) {
	var d ProtocolDetail
	if len(r.Blocks) < 2 {
		return d, fmt.Errorf("birdc: unexpected show protocols all reply shape")
	}
	// r.Blocks[0] is the header row; r.Blocks[1] holds the one summary row.
	if s, ok := parseProtocolRow(r.Blocks[1].Lines[0]); ok {
		d.Summary = s
	}

	if d.Summary.Proto == "RPKI" {
		d.RPKI = &RPKICache{SessionID: -1, Serial: -1}
	}

	var curChannel *ChannelDetail
	flush := func() {
		if curChannel != nil {
			d.Channels = append(d.Channels, *curChannel)
			curChannel = nil
		}
	}

	for _, blk := range r.Blocks[2:] {
		for _, raw := range blk.Lines {
			line := strings.TrimRight(raw, " ")
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			d.RawLines = append(d.RawLines, raw)

			switch {
			case strings.HasPrefix(trimmed, "BGP state:"):
				d.BGPState = strings.TrimSpace(strings.TrimPrefix(trimmed, "BGP state:"))
			case strings.HasPrefix(trimmed, "Neighbor address:"):
				d.NeighborAddress = strings.TrimSpace(strings.TrimPrefix(trimmed, "Neighbor address:"))
			case strings.HasPrefix(trimmed, "Neighbor AS:"):
				d.NeighborAS = strings.TrimSpace(strings.TrimPrefix(trimmed, "Neighbor AS:"))
			case strings.HasPrefix(trimmed, "Local AS:"):
				d.LocalAS = strings.TrimSpace(strings.TrimPrefix(trimmed, "Local AS:"))
			case strings.HasPrefix(trimmed, "Neighbor ID:"):
				d.NeighborID = strings.TrimSpace(strings.TrimPrefix(trimmed, "Neighbor ID:"))
			case strings.HasPrefix(trimmed, "Session:"):
				d.SessionType = strings.TrimSpace(strings.TrimPrefix(trimmed, "Session:"))
			case strings.HasPrefix(trimmed, "Source address:"):
				d.SourceAddress = strings.TrimSpace(strings.TrimPrefix(trimmed, "Source address:"))
			case d.RPKI != nil && curChannel == nil && parseRPKILine(d.RPKI, trimmed):
			case reHold.MatchString(trimmed):
				d.HoldTimer = reHold.FindStringSubmatch(trimmed)[1]
			case reKeepalive.MatchString(trimmed):
				d.KeepaliveTimer = reKeepalive.FindStringSubmatch(trimmed)[1]
			case reChannel.MatchString(trimmed):
				flush()
				curChannel = &ChannelDetail{AFI: reChannel.FindStringSubmatch(trimmed)[1]}
			case curChannel != nil && strings.HasPrefix(trimmed, "State:"):
				curChannel.State = strings.TrimSpace(strings.TrimPrefix(trimmed, "State:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Table:"):
				curChannel.Table = strings.TrimSpace(strings.TrimPrefix(trimmed, "Table:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Preference:"):
				curChannel.Preference = strings.TrimSpace(strings.TrimPrefix(trimmed, "Preference:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Input filter:"):
				curChannel.ImportFilter = strings.TrimSpace(strings.TrimPrefix(trimmed, "Input filter:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Output filter:"):
				curChannel.ExportFilter = strings.TrimSpace(strings.TrimPrefix(trimmed, "Output filter:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Import limit:"):
				curChannel.ImportLimit = strings.TrimSpace(strings.TrimPrefix(trimmed, "Import limit:"))
			case curChannel != nil && strings.HasPrefix(trimmed, "Action:"):
				curChannel.ImportLimitAction = strings.TrimSpace(strings.TrimPrefix(trimmed, "Action:"))
			case curChannel != nil && reRoutes.MatchString(trimmed):
				m := reRoutes.FindStringSubmatch(trimmed)
				curChannel.RoutesImported, _ = strconv.Atoi(m[1])
				curChannel.RoutesFiltered, _ = strconv.Atoi(m[2]) // "" when BIRD omits it
				curChannel.RoutesExported, _ = strconv.Atoi(m[3])
				curChannel.RoutesPreferred, _ = strconv.Atoi(m[4])
				curChannel.RoutesReported = true
			}
		}
	}
	flush()
	return d, nil
}

// ParseImportLimit reads a channel's ImportLimit as BIRD prints it. The bare
// number becomes "1000 [HIT]" once the limit triggers (BIRD 2's format is
// "%-16s%d%s" with " [HIT]"), so a plain Atoi fails exactly when the limit
// matters. The marker stays after the count falls back under the limit, until
// the channel is reloaded, so hit is its own signal and not only count >= limit.
// limit is 0 when no numeric limit is set.
func ParseImportLimit(s string) (limit int, hit bool) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(f[0])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, slices.Contains(f[1:], "[HIT]")
}

// parseRPKILine fills one field of an RPKI protocol's cache block and reports
// whether the line was one of them. BIRD prints "---" for a value it does not
// have yet (no session, no completed sync), which leaves the -1 / "" default.
func parseRPKILine(c *RPKICache, line string) bool {
	key, val, ok := strings.Cut(line, ":")
	if !ok {
		return false
	}
	val = strings.TrimSpace(val)
	known := val != "---"
	switch strings.TrimSpace(key) {
	case "Status":
		c.Status = val
	case "Protocol version":
		if n, err := strconv.Atoi(val); err == nil {
			c.Version, c.VersionReported = n, true
		}
	case "Session ID":
		if n, err := strconv.ParseInt(val, 10, 64); known && err == nil {
			c.SessionID = n
		}
	case "Serial number":
		if n, err := strconv.ParseInt(val, 10, 64); known && err == nil {
			c.Serial = n
		}
	case "Last update":
		if known {
			c.LastUpdate = val
		}
	case "Cache server":
		if known {
			c.CacheServer = val
		}
	case "Cache port":
		if n, err := strconv.Atoi(val); known && err == nil {
			c.CachePort = n
		}
	case "Transport":
		if known {
			c.Transport = val
		}
	case "Refresh timer":
		c.Refresh = configuredSeconds(val)
	case "Retry timer":
		c.Retry = configuredSeconds(val)
	case "Expire timer":
		c.Expire = configuredSeconds(val)
	default:
		return false
	}
	return true
}

// configuredSeconds reads the configured interval off BIRD's timer line, which
// prints "<remaining>/<configured>", e.g. "675.554/900". BIRD prints "---" for
// an inactive timer, and that says nothing about what was configured.
func configuredSeconds(val string) int {
	_, configured, ok := strings.Cut(val, "/")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(configured))
	if err != nil {
		return 0
	}
	return n
}

// ParseRoutingTables returns the routing table names of a "show symbols table"
// reply, sorted because BIRD prints its symbol hash in no stable order.
func ParseRoutingTables(r Reply) []string {
	var names []string
	for _, line := range r.Lines() {
		f := strings.Fields(line)
		if len(f) == 3 && f[1] == "routing" && f[2] == "table" && ValidateRoutingTableName(f[0]) == nil {
			names = append(names, f[0])
		}
	}
	slices.Sort(names)
	return names
}

var reRouteCount = regexp.MustCompile(`^(\d+) of (\d+) routes for (\d+) networks in table (\S+)`)

// ParseRouteCount parses the reply to "show route count": per-table counts
// plus the grand total.
func ParseRouteCount(r Reply) ([]RouteCountEntry, error) {
	var out []RouteCountEntry
	for _, line := range r.Lines() {
		m := reRouteCount.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		routes, _ := strconv.Atoi(m[1])
		nets, _ := strconv.Atoi(m[3])
		out = append(out, RouteCountEntry{Table: m[4], Routes: routes, Networks: nets})
	}
	return out, nil
}

// ParseRoutes parses any "show route ..." reply using the BIRD 2.x dialect.
func ParseRoutes(r Reply) ([]RouteTable, error) {
	return ParseRoutesWithMode(r, Mode2)
}

// ParseRoutesWithMode parses any "show route ..." reply (plain, protocol,
// export, noexport, for, with or without "all") in the given dialect. The
// dialects differ in how a per-route attribute is spelled (BIRD 2 writes
// "BGP.origin:", BIRD 3 "bgp_origin:"); route and table lines are identical.
func ParseRoutesWithMode(r Reply, mode Mode) ([]RouteTable, error) {
	var tables []RouteTable
	var cur *RouteTable
	details := routeDetailFolder{mode: mode}
	lastNetwork := ""

	for _, raw := range r.Lines() {
		line := strings.TrimRight(raw, " ")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "Table ") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			name := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(line, "Table ")), ":")
			tables = append(tables, RouteTable{Name: name})
			cur = &tables[len(tables)-1]
			details.start(nil)
			lastNetwork = ""
			continue
		}
		if strings.HasPrefix(line, "\t") {
			details.attach(line)
			continue
		}
		if entry, network, ok := parseRouteLine(line, lastNetwork); ok {
			if cur == nil {
				tables = append(tables, RouteTable{Name: "master"})
				cur = &tables[len(tables)-1]
			}
			cur.Routes = append(cur.Routes, entry)
			details.start(&cur.Routes[len(cur.Routes)-1])
			lastNetwork = network
			continue
		}
		// Unrecognized line (e.g. an extra attribute row from "show route all"
		// that doesn't start with a tab) — attach to the last route so nothing
		// is silently dropped.
		details.attach(line)
	}
	return tables, nil
}

// Canonical per-route attribute keys. BIRD 2 and BIRD 3 print the same
// attributes under different names, so both spellings are mapped onto these
// keys before the shared field and community parsers run.
const (
	routeAttrCommunity      = "community"
	routeAttrLargeCommunity = "large_community"
	routeAttrLocalPref      = "local_pref"
	routeAttrOrigin         = "origin"
	routeAttrMED            = "med"
)

// routeAttrNames maps each dialect's printed attribute name onto the canonical
// key setRouteAttribute stores. Only spelling differs: BIRD 2 writes
// "BGP.local_pref", BIRD 3 "bgp_local_pref".
var routeAttrNames = map[Mode]map[string]string{
	Mode2: {
		"BGP.community":       routeAttrCommunity,
		"BGP.large_community": routeAttrLargeCommunity,
		"BGP.local_pref":      routeAttrLocalPref,
		"BGP.origin":          routeAttrOrigin,
		"BGP.med":             routeAttrMED,
	},
	Mode3: {
		"bgp_community":       routeAttrCommunity,
		"bgp_large_community": routeAttrLargeCommunity,
		"bgp_local_pref":      routeAttrLocalPref,
		"bgp_origin":          routeAttrOrigin,
		"bgp_med":             routeAttrMED,
	},
}

// routeDetailFolder folds the per-route detail lines that follow a route line
// into that route. BIRD 3 breaks a community list that does not fit one CLI line
// over further lines, and only the first of them carries the attribute name
// (rt-attr.c ea_show_int_set / ea_show_lc_set print the rest as bare "\t\t"
// lines), so the folder remembers which community list is still open. start
// resets that, so a wrapped line can never be credited to the next route. Both
// control-socket paths fold through here, which keeps them from drifting apart.
type routeDetailFolder struct {
	mode   Mode
	entry  *RouteEntry
	openAt string // canonical key of the community list that may continue; "" for none
}

// start points the folder at e, the route whose detail lines come next. A nil e
// (no route seen yet, or a new table) makes attach drop the following lines.
func (f *routeDetailFolder) start(e *RouteEntry) {
	f.entry = e
	f.openAt = ""
}

// attach folds one detail line into the started route: a wrapped community
// list, the next hop, one recognised BGP attribute in the dialect's spelling,
// or, for everything else BIRD prints, the raw Attrs list, so nothing is dropped.
func (f *routeDetailFolder) attach(line string) {
	if f.entry == nil {
		return
	}
	trimmed := strings.TrimSpace(line)
	if f.mode == Mode3 && f.openAt != "" && strings.HasPrefix(trimmed, "(") {
		setRouteAttribute(f.entry, f.openAt, trimmed)
		return
	}
	f.openAt = ""
	fields := strings.Fields(trimmed)
	switch {
	case len(fields) >= 4 && fields[0] == "via" && fields[2] == "on":
		f.entry.NextHop = trimmed
	case len(fields) >= 2 && fields[0] == "dev":
		f.entry.NextHop = trimmed
	default:
		key, value, ok := routeAttribute(trimmed, f.mode)
		if !ok {
			f.entry.Attrs = append(f.entry.Attrs, trimmed)
			return
		}
		setRouteAttribute(f.entry, key, value)
		if key == routeAttrCommunity || key == routeAttrLargeCommunity {
			f.openAt = key
		}
	}
}

// routeAttribute splits a detail line into the canonical key and value when the
// dialect prints it under a name birdy parses into a structured field.
func routeAttribute(line string, mode Mode) (key, value string, ok bool) {
	name, value, found := strings.Cut(line, ":")
	if !found {
		return "", "", false
	}
	canonical, known := routeAttrNames[mode.normalize()][strings.TrimSpace(name)]
	if !known {
		return "", "", false
	}
	return canonical, strings.TrimSpace(value), true
}

// setRouteAttribute stores one attribute value under its canonical key.
func setRouteAttribute(e *RouteEntry, key, value string) {
	switch key {
	case routeAttrCommunity:
		e.Communities = append(e.Communities, parseCommunityList(value, false)...)
	case routeAttrLargeCommunity:
		e.Communities = append(e.Communities, parseCommunityList(value, true)...)
	case routeAttrLocalPref:
		e.LocalPref = value
	case routeAttrOrigin:
		e.Origin = value
	case routeAttrMED:
		e.MED = value
	}
}

// parseCommunityList parses a whitespace-separated list of parenthesised
// community tuples, e.g. "(65000,100) (65000, 200)" or "(64496, 1, 1000)".
// Tuples whose arity does not match large (3) / standard (2) are skipped
// rather than guessed at.
func parseCommunityList(s string, large bool) []Community {
	var out []Community
	for len(s) > 0 {
		i := strings.IndexByte(s, '(')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i:], ')')
		if j < 0 {
			break
		}
		body := s[i+1 : i+j]
		s = s[i+j+1:]

		parts := strings.Split(body, ",")
		nums := make([]int64, 0, len(parts))
		ok := true
		for _, p := range parts {
			n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
			if err != nil {
				ok = false
				break
			}
			nums = append(nums, n)
		}
		if !ok {
			continue
		}
		switch {
		case large && len(nums) == 3:
			out = append(out, Community{Large: true, A: nums[0], B: nums[1], C: nums[2]})
		case !large && len(nums) == 2:
			out = append(out, Community{A: nums[0], B: nums[1]})
		}
	}
	return out
}

var routeTypes = map[string]bool{"unicast": true, "unreachable": true, "blackhole": true, "prohibit": true}

// parseRouteLine parses one route summary line, e.g.:
//
//	192.0.2.0/24      unicast [direct1 2026-07-08] * (240)
//	                     unreachable [anchors4 2026-07-08] (200)
//	0.0.0.0/0            unicast [edge_v4 2026-07-08] * (100) [AS64496i]
//
// A blank network field means "same network as the previous entry"; lastNetwork
// supplies it. Returns the resolved network alongside the entry.
func parseRouteLine(line string, lastNetwork string) (RouteEntry, string, bool) {
	i1 := strings.IndexByte(line, '[')
	if i1 < 0 {
		return RouteEntry{}, "", false
	}
	j1 := strings.IndexByte(line[i1:], ']')
	if j1 < 0 {
		return RouteEntry{}, "", false
	}
	j1 += i1

	head := strings.Fields(strings.TrimSpace(line[:i1]))
	var network, typ string
	switch len(head) {
	case 1:
		typ = head[0]
		network = lastNetwork
	case 2:
		network, typ = head[0], head[1]
	default:
		return RouteEntry{}, "", false
	}
	if !routeTypes[typ] {
		return RouteEntry{}, "", false
	}

	b1 := strings.Fields(line[i1+1 : j1])
	var protocol, since, from string
	if len(b1) >= 2 {
		protocol, since = b1[0], b1[1]
	}
	for i, f := range b1 {
		if f == "from" && i+1 < len(b1) {
			from = b1[i+1]
		}
	}

	rest := strings.TrimSpace(line[j1+1:])
	primary := strings.HasPrefix(rest, "*")
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "*"))

	var pref int
	if strings.HasPrefix(rest, "(") {
		if end := strings.IndexByte(rest, ')'); end > 0 {
			pref, _ = strconv.Atoi(rest[1:end])
			rest = strings.TrimSpace(rest[end+1:])
		}
	}
	var aspath string
	if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
		aspath = rest[1 : len(rest)-1]
	}

	return RouteEntry{
		Network:    network,
		Type:       typ,
		Protocol:   protocol,
		Since:      since,
		From:       from,
		Primary:    primary,
		Preference: pref,
		ASPath:     aspath,
	}, network, true
}
