package birdc

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
)

// RoutePage is one page of a route listing. Tables preserves BIRD's table
// grouping across whatever entries landed on this page. HasMore is true when
// at least one more matching entry exists beyond this page.
type RoutePage struct {
	Tables  []RouteTable
	HasMore bool
}

// streamRoutes runs cmd on a fresh, disposable connection (never the shared
// long-lived Client connection) and calls fn for each fully-parsed route
// entry in order, parsing attribute lines in the client's dialect. As soon as
// fn returns false, streamRoutes stops reading and closes the connection
// immediately, so it does not drain the rest of BIRD's reply. This is what keeps
// pagination bounded in memory: querying page 1 of a peer carrying a full
// table never requires holding, or even receiving, the other 2 million entries.
// pageQueryTimeout bounds the socket too: a deep page may need BIRD to walk a lot
// of lines before reaching it.
func (c *Client) streamRoutes(ctx context.Context, cmd string, fn func(table string, entry RouteEntry) bool) error {
	if strings.ContainsAny(cmd, "\r\n") {
		return fmt.Errorf("birdc: command must not contain newlines")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.path)
	if err != nil {
		return ctxErr(ctx, fmt.Errorf("birdc: connect %s: %w", c.path, err))
	}
	defer conn.Close()
	// Cancelling ctx closes the socket, unblocking the read below on a deep page.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(deadlineFor(ctx, pageQueryTimeout)); err != nil {
		return err
	}
	r := bufio.NewReader(conn)

	if _, err := readFrame(r); err != nil { // banner
		return fmt.Errorf("birdc: reading banner: %w", err)
	}
	if _, err := fmt.Fprintf(conn, "%s\n", cmd); err != nil {
		return fmt.Errorf("birdc: write: %w", err)
	}

	table := ""
	lastNetwork := ""
	var pending *RouteEntry
	pendingTable := ""
	details := routeDetailFolder{mode: c.mode}

	// flush emits the buffered entry (if any) to fn. One-entry lookahead is
	// needed because a route's "via"/"dev"/attr detail lines arrive AFTER
	// the entry's own line, so an entry isn't complete until the next
	// boundary (a new entry, a new table, or end of reply) is seen.
	flush := func() bool {
		if pending == nil {
			return true
		}
		ok := fn(pendingTable, *pending)
		pending = nil
		details.start(nil)
		return ok
	}

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("birdc: read: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")

		code, sep, text, coded := parseCodedLine(line)
		var content string
		if coded {
			if sep == '+' {
				continue
			}
			content = text
		} else {
			content = strings.TrimPrefix(line, " ")
		}

		if coded && sep == ' ' {
			if code >= 8000 && code < 10000 {
				return fmt.Errorf("birdc: %s", content)
			}
			flush()
			return nil
		}

		trimmed := strings.TrimRight(content, " ")
		switch {
		case strings.TrimSpace(trimmed) == "":
			// blank continuation line
		case strings.HasPrefix(trimmed, "Table ") && strings.HasSuffix(strings.TrimSpace(trimmed), ":"):
			if !flush() {
				return nil
			}
			table = strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(trimmed, "Table ")), ":")
			lastNetwork = ""
		case strings.HasPrefix(trimmed, "\t"):
			details.attach(trimmed)
		default:
			if entry, network, ok := parseRouteLine(trimmed, lastNetwork); ok {
				if !flush() {
					return nil
				}
				pending = &entry
				pendingTable = table
				lastNetwork = network
				details.start(pending)
			} else {
				details.attach(trimmed)
			}
		}
	}
}

// paginate collects one page of results from streamRoutes, skipping the first
// offset matching entries (still parsed, since BIRD's CLI has no server-side
// offset, but never accumulated) and gathering up to limit after that. It
// reads exactly one entry past the page to learn HasMore, then stops.
func (c *Client) paginate(ctx context.Context, cmd string, offset, limit int) (RoutePage, error) {
	if limit <= 0 {
		limit = 50
	}
	var page RoutePage
	tables := map[string]*RouteTable{}
	var order []string
	seen := 0

	err := c.streamRoutes(ctx, cmd, func(table string, entry RouteEntry) bool {
		seen++
		if seen <= offset {
			return true
		}
		if seen > offset+limit {
			page.HasMore = true
			return false
		}
		t, ok := tables[table]
		if !ok {
			t = &RouteTable{Name: table}
			tables[table] = t
			order = append(order, table)
		}
		t.Routes = append(t.Routes, entry)
		return true
	})
	if err != nil {
		return RoutePage{}, err
	}
	for _, name := range order {
		page.Tables = append(page.Tables, *tables[name])
	}
	return page, nil
}
