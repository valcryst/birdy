package birdc

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

// pageQueryTimeout is generous compared to the Client's usual short command
// timeout: a paginated query opens its own connection and, for a deep offset
// into a large table, may need BIRD to walk and transmit a lot of lines
// before reaching the requested page — even though none of them are held in
// memory once skipped.
const pageQueryTimeout = 20 * time.Second

// identRe matches safe BIRD symbol names (protocol names, table names, config
// constants); used to guard against injecting extra commands via user-supplied
// input, since the wire protocol is plain newline-delimited text.
var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SymbolName reports whether name has the shape of a BIRD symbol: the identifier
// form BIRD gives protocol names and the constants a config defines.
func SymbolName(name string) bool { return identRe.MatchString(name) }

// ValidateProtocolName guards a protocol name about to be written into a command.
// A page that links to one session asks this first: a name refused here has no
// session page, because the query that fills it would be refused too.
//
// Besides the shape, it refuses the one name that is also a keyword in that
// position: where BIRD takes a protocol name it also takes "all", so "restart
// all" restarts every protocol on the router and "show route protocol all" is
// not a question about one protocol. BIRD does let a protocol be called "all"
// (verified on 2.17.5) and then reads the word as that protocol, but which of
// the two meanings a command gets depends on what BIRD is running at that
// instant, which a caller cannot know, so the name is never sent. Keywords are
// case-sensitive in BIRD: "ALL" and "All" are ordinary names and pass.
func ValidateProtocolName(name string) error {
	if !SymbolName(name) {
		return fmt.Errorf("birdc: invalid identifier %q", name)
	}
	if name == "all" {
		return fmt.Errorf("birdc: %q is a BIRD keyword meaning every protocol, not a protocol name birdy will send", name)
	}
	return nil
}

// ValidateRoutingTableName guards a routing table name about to be written into
// a command. "show route table all" means every table, so the keyword is refused
// as a name, the same way ValidateProtocolName refuses it; "ALL" and "All" are
// ordinary names.
func ValidateRoutingTableName(name string) error {
	if !SymbolName(name) {
		return fmt.Errorf("birdc: invalid routing table name %q", name)
	}
	if name == "all" {
		return fmt.Errorf("birdc: %q is a BIRD keyword meaning every table, not a table name birdy will send", name)
	}
	return nil
}

func validPrefixOrIP(s string) error {
	if _, _, err := net.ParseCIDR(s); err == nil {
		return nil
	}
	if ip := net.ParseIP(s); ip != nil {
		return nil
	}
	return fmt.Errorf("birdc: invalid prefix or IP %q", s)
}

// Status runs "show status".
func (c *Client) Status(ctx context.Context) (Status, error) {
	r, err := c.Command(ctx, "show status")
	if err != nil {
		return Status{}, err
	}
	if r.IsError() {
		return Status{}, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseStatus(r)
}

// Protocols runs "show protocols".
func (c *Client) Protocols(ctx context.Context) ([]ProtocolSummary, error) {
	r, err := c.Command(ctx, "show protocols")
	if err != nil {
		return nil, err
	}
	if r.IsError() {
		return nil, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseProtocols(r)
}

// ProtocolDetail runs "show protocols all <name>".
func (c *Client) ProtocolDetail(ctx context.Context, name string) (ProtocolDetail, error) {
	if err := ValidateProtocolName(name); err != nil {
		return ProtocolDetail{}, err
	}
	r, err := c.Command(ctx, fmt.Sprintf("show protocols all %s", name))
	if err != nil {
		return ProtocolDetail{}, err
	}
	if r.IsError() {
		return ProtocolDetail{}, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseProtocolDetail(r)
}

// RestartProtocol runs "restart <name>": BIRD takes the protocol down and brings
// it straight back up. For an RPKI protocol that is a new RTR session over a new
// TCP connection — which, against an anycast cache, may land on a different and
// healthier backend. It does not touch the configuration.
func (c *Client) RestartProtocol(ctx context.Context, name string) error {
	if err := ValidateProtocolName(name); err != nil {
		return err
	}
	send := c.Command
	if c.Mode() == Mode3 {
		send = c.oneShot
	}
	r, err := send(ctx, "restart "+name)
	if err != nil {
		return err
	}
	if r.IsError() {
		return fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	// BIRD answers a protocol it would not restart (a disabled one) with an
	// informational line, not an error code, so success is the word itself.
	for _, line := range r.Lines() {
		if strings.HasSuffix(strings.TrimSpace(line), ": restarted") {
			return nil
		}
	}
	return fmt.Errorf("birdc: restart %s: %s", name, strings.TrimSpace(strings.Join(r.Lines(), "; ")))
}

// SetProtocolEnabled runs "enable <name>" or "disable <name>": BIRD switches the
// running protocol now, and the change is gone once a configure loads the protocol
// again. changed is false when BIRD answered "already disabled"/"already enabled":
// it sends that without an error code, so a caller that did not read the word would
// report a change that did not happen.
func (c *Client) SetProtocolEnabled(ctx context.Context, name string, enabled bool) (changed bool, err error) {
	if err := ValidateProtocolName(name); err != nil {
		return false, err
	}
	verb, done, already := "disable", "disabled", "already disabled"
	if enabled {
		verb, done, already = "enable", "enabled", "already enabled"
	}
	send := c.Command
	if c.Mode() == Mode3 {
		send = c.oneShot
	}
	r, err := send(ctx, verb+" "+name)
	if err != nil {
		return false, err
	}
	if r.IsError() {
		return false, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	for _, line := range r.Lines() {
		trimmed := strings.TrimSpace(line)
		if strings.HasSuffix(trimmed, ": "+already) {
			return false, nil
		}
		if strings.HasSuffix(trimmed, ": "+done) {
			return true, nil
		}
	}
	detail := strings.Join(r.Lines(), "; ")
	if len(r.Blocks) == 0 {
		// A reply that carried no status block put whatever it said on the
		// terminal line; dropping it would report an empty answer.
		detail = strings.Join(r.Terminal.Lines, "; ")
	}
	return false, fmt.Errorf("birdc: %s %s: %s", verb, name, strings.TrimSpace(detail))
}

// RouteCount runs "show route count".
func (c *Client) RouteCount(ctx context.Context) ([]RouteCountEntry, error) {
	r, err := c.Command(ctx, "show route count")
	if err != nil {
		return nil, err
	}
	if r.IsError() {
		return nil, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseRouteCount(r)
}

// RoutesFor runs "show route for <prefix-or-ip>" (longest-prefix match), or
// with all=true, "show route for <prefix-or-ip> all" (includes non-best routes
// and per-route attributes).
func (c *Client) RoutesFor(ctx context.Context, prefixOrIP string, all bool) ([]RouteTable, error) {
	if err := validPrefixOrIP(prefixOrIP); err != nil {
		return nil, err
	}
	cmd := fmt.Sprintf("show route for %s", prefixOrIP)
	if all {
		cmd += " all"
	}
	return c.runRouteQuery(ctx, cmd)
}

// RoutesByProtocol runs "show route protocol <name>" — the routes learned
// (imported) from that protocol/peer.
func (c *Client) RoutesByProtocol(ctx context.Context, name string) ([]RouteTable, error) {
	if err := ValidateProtocolName(name); err != nil {
		return nil, err
	}
	return c.runRouteQuery(ctx, fmt.Sprintf("show route protocol %s", name))
}

// RoutesExport runs "show route export <name>" — the routes that pass the
// export filter toward that protocol/peer (what is actually being sent).
func (c *Client) RoutesExport(ctx context.Context, name string) ([]RouteTable, error) {
	if err := ValidateProtocolName(name); err != nil {
		return nil, err
	}
	return c.runRouteQuery(ctx, fmt.Sprintf("show route export %s", name))
}

// RoutesNoExport runs "show route noexport <name>" — routes that would be
// rejected by the export filter toward that protocol/peer.
func (c *Client) RoutesNoExport(ctx context.Context, name string) ([]RouteTable, error) {
	if err := ValidateProtocolName(name); err != nil {
		return nil, err
	}
	return c.runRouteQuery(ctx, fmt.Sprintf("show route noexport %s", name))
}

func (c *Client) runRouteQuery(ctx context.Context, cmd string) ([]RouteTable, error) {
	r, err := c.Command(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if r.IsError() {
		return nil, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseRoutesWithMode(r, c.mode)
}

// The Page variants below back paginated UI (peer route listings, looking
// glass). Each opens its own short-lived connection via streamRoutes and
// stops reading as soon as it has the requested page — a peer carrying a
// full table (millions of routes) never gets loaded into memory just to
// show page one.

// RoutesForPage is the paginated form of RoutesFor.
func (c *Client) RoutesForPage(ctx context.Context, prefixOrIP string, all bool, offset, limit int) (RoutePage, error) {
	if err := validPrefixOrIP(prefixOrIP); err != nil {
		return RoutePage{}, err
	}
	cmd := fmt.Sprintf("show route for %s", prefixOrIP)
	if all {
		cmd += " all"
	}
	return c.paginate(ctx, cmd, offset, limit)
}

// RoutesForTablePage is RoutesForPage asked of one routing table. BIRD does the
// restriction ("show route for <prefix> table <name> all"); filtering a default
// answer afterwards would page through the wrong routes.
func (c *Client) RoutesForTablePage(ctx context.Context, prefixOrIP, table string, all bool, offset, limit int) (RoutePage, error) {
	if err := validPrefixOrIP(prefixOrIP); err != nil {
		return RoutePage{}, err
	}
	if err := ValidateRoutingTableName(table); err != nil {
		return RoutePage{}, err
	}
	cmd := fmt.Sprintf("show route for %s table %s", prefixOrIP, table)
	if all {
		cmd += " all"
	}
	return c.paginate(ctx, cmd, offset, limit)
}

// RoutingTables runs "show symbols table", the one answer that lists every
// routing table the running config defines, including tables no route is in yet.
func (c *Client) RoutingTables(ctx context.Context) ([]string, error) {
	r, err := c.Command(ctx, "show symbols table")
	if err != nil {
		return nil, err
	}
	if r.IsError() {
		return nil, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseRoutingTables(r), nil
}

// RoutesByProtocolPage is the paginated form of RoutesByProtocol. With all=true
// it requests per-route attributes ("show route protocol X all"), so the caller
// can see communities and path attributes.
func (c *Client) RoutesByProtocolPage(ctx context.Context, name string, all bool, offset, limit int) (RoutePage, error) {
	if err := ValidateProtocolName(name); err != nil {
		return RoutePage{}, err
	}
	return c.paginate(ctx, routeCmd("show route protocol %s", name, all), offset, limit)
}

// RoutesExportPage is the paginated form of RoutesExport.
func (c *Client) RoutesExportPage(ctx context.Context, name string, all bool, offset, limit int) (RoutePage, error) {
	if err := ValidateProtocolName(name); err != nil {
		return RoutePage{}, err
	}
	return c.paginate(ctx, routeCmd("show route export %s", name, all), offset, limit)
}

// RoutesRPKIInvalidPage pages the routes carrying the RPKI_INVALID large
// community birdy tags in log-only mode — i.e. what a policy would drop if it
// were switched from log-only to reject. The community must match the
// RPKI_INVALID define the renderer emits, (localASN, 2, 1).
func (c *Client) RoutesRPKIInvalidPage(ctx context.Context, localASN int64, offset, limit int) (RoutePage, error) {
	if localASN < 1 || localASN > 4294967295 {
		return RoutePage{}, fmt.Errorf("birdc: invalid local ASN %d", localASN)
	}
	cmd := fmt.Sprintf("show route where (%d, 2, 1) ~ bgp_large_community", localASN)
	return c.paginate(ctx, cmd, offset, limit)
}

// RoutesRPKIInvalidCount asks BIRD how many routes carry the RPKI_INVALID tag —
// the number a policy would drop if it moved from log-only to reject, which is
// the whole point of the dry run.
//
// BIRD does the counting and answers with one line per table, so this is cheap
// even on a full-table router: nothing walks 2.6M routes across the socket. The
// paginated listing exists to show *which* routes; this says *how many*.
func (c *Client) RoutesRPKIInvalidCount(ctx context.Context, localASN int64) ([]RouteCountEntry, error) {
	if localASN < 1 || localASN > 4294967295 {
		return nil, fmt.Errorf("birdc: invalid local ASN %d", localASN)
	}
	r, err := c.Command(ctx, fmt.Sprintf("show route where (%d, 2, 1) ~ bgp_large_community count", localASN))
	if err != nil {
		return nil, err
	}
	if r.IsError() {
		return nil, fmt.Errorf("birdc: %s", r.Terminal.Lines[0])
	}
	return ParseRouteCount(r)
}

// RoutesNoExportPage is the paginated form of RoutesNoExport.
func (c *Client) RoutesNoExportPage(ctx context.Context, name string, all bool, offset, limit int) (RoutePage, error) {
	if err := ValidateProtocolName(name); err != nil {
		return RoutePage{}, err
	}
	return c.paginate(ctx, routeCmd("show route noexport %s", name, all), offset, limit)
}

// routeCmd formats a "show route ..." command, appending " all" to request the
// per-route attribute block when wanted.
func routeCmd(format, name string, all bool) string {
	cmd := fmt.Sprintf(format, name)
	if all {
		cmd += " all"
	}
	return cmd
}
