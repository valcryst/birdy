package birdc

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBirdServer serves a single canned reply (after the banner) over a unix
// socket, mimicking BIRD's wire protocol. It accepts any number of
// connections (streamRoutes always dials fresh) but only serves the first
// command sent on each, and reports that command on cmds so a test can pin the
// exact query its canned reply answers.
type fakeBirdServer struct {
	path string
	ln   net.Listener
	// cmds buffers the received commands, so a client whose test never reads
	// them cannot block the server.
	cmds chan string
}

func startFakeBirdServer(t *testing.T, reply string) *fakeBirdServer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bird.ctl")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeBirdServer{path: path, ln: ln, cmds: make(chan string, 8)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.Write([]byte(fixtureBanner))
				buf := make([]byte, 4096)
				// record the command line; a client that stops reading early
				// may never send one before closing, which is fine.
				c.SetReadDeadline(time.Now().Add(2 * time.Second))
				if n, err := c.Read(buf); err == nil {
					s.cmds <- strings.TrimSpace(string(buf[:n]))
				}
				c.Write([]byte(reply))
				// give the client time to read before we close, then exit —
				// if the client stopped early, this write may partially fail
				// (broken pipe), which is expected and harmless for the test.
				time.Sleep(20 * time.Millisecond)
			}(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return s
}

// pageClient returns a client for a fake socket that is only used for its
// paginated route path; the dialect decides how per-route attributes parse.
func pageClient(path string, mode Mode) *Client {
	return &Client{path: path, mode: mode}
}

// buildRouteReply synthesizes a valid "show route protocol X" wire reply
// with n distinct unicast routes in one table, matching the real captured
// format (one leading-space continuation line per route after the opening
// "Table ...:" line), each followed by a "via"/"dev" nexthop detail line.
func buildRouteReply(n int) string {
	var b strings.Builder
	b.WriteString("1007-Table master4:\n")
	for i := range n {
		fmt.Fprintf(&b, " 10.0.%d.0/24         unicast [testproto 2026-07-08] * (100)\n", i)
		fmt.Fprintf(&b, " \tvia 192.0.2.%d on eno1\n", i%250)
	}
	b.WriteString("0000 \n")
	return b.String()
}

func TestPaginateFirstPage(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(500))
	page, err := pageClient(srv.path, Mode2).paginate(context.Background(), "show route protocol testproto", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tables) != 1 || page.Tables[0].Name != "master4" {
		t.Fatalf("tables = %+v", page.Tables)
	}
	if len(page.Tables[0].Routes) != 10 {
		t.Fatalf("got %d routes, want 10", len(page.Tables[0].Routes))
	}
	if page.Tables[0].Routes[0].Network != "10.0.0.0/24" {
		t.Fatalf("first route = %+v", page.Tables[0].Routes[0])
	}
	if page.Tables[0].Routes[9].Network != "10.0.9.0/24" {
		t.Fatalf("last route on page = %+v", page.Tables[0].Routes[9])
	}
	if page.Tables[0].Routes[0].NextHop != "via 192.0.2.0 on eno1" {
		t.Fatalf("nexthop not attached: %+v", page.Tables[0].Routes[0])
	}
	if !page.HasMore {
		t.Fatal("expected HasMore=true with 500 routes and page size 10")
	}
}

func TestPaginateMiddlePage(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(500))
	page, err := pageClient(srv.path, Mode2).paginate(context.Background(), "show route protocol testproto", 20, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tables[0].Routes) != 5 {
		t.Fatalf("got %d routes, want 5", len(page.Tables[0].Routes))
	}
	if page.Tables[0].Routes[0].Network != "10.0.20.0/24" {
		t.Fatalf("first route on page = %+v, want offset 20", page.Tables[0].Routes[0])
	}
	if !page.HasMore {
		t.Fatal("expected HasMore=true")
	}
}

func TestPaginateLastPageNoMore(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(15))
	page, err := pageClient(srv.path, Mode2).paginate(context.Background(), "show route protocol testproto", 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tables[0].Routes) != 5 {
		t.Fatalf("got %d routes, want 5 (only 15 exist, offset 10)", len(page.Tables[0].Routes))
	}
	if page.HasMore {
		t.Fatal("expected HasMore=false at the true end")
	}
}

func TestPaginateOffsetPastEnd(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(5))
	page, err := pageClient(srv.path, Mode2).paginate(context.Background(), "show route protocol testproto", 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tables) != 0 {
		t.Fatalf("expected no tables when offset is past the end, got %+v", page.Tables)
	}
	if page.HasMore {
		t.Fatal("expected HasMore=false")
	}
}

// TestStreamRoutesStopsEarly is the key bounded-memory guarantee: a huge
// reply (simulating a full-table peer) must not be fully read into memory
// just to serve a small early page. We assert this indirectly by using a
// reply large enough that a full parse would be slow/heavy, combined with a
// tight overall timeout — if streamRoutes were reading everything, this
// would either time out or take much longer than a bounded read should.
func TestStreamRoutesStopsEarly(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(200000))
	start := time.Now()
	page, err := pageClient(srv.path, Mode2).paginate(context.Background(), "show route protocol testproto", 0, 3)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tables[0].Routes) != 3 {
		t.Fatalf("got %d routes, want 3", len(page.Tables[0].Routes))
	}
	if elapsed > 3*time.Second {
		t.Fatalf("paginate took %s for a 3-route page out of 200000 — looks like it read the whole reply", elapsed)
	}
}

func TestPaginateValidation(t *testing.T) {
	dir := t.TempDir()
	c := pageClient(filepath.Join(dir, "no-such.sock"), Mode2)
	if _, err := c.RoutesByProtocolPage(context.Background(), "not a valid ident", false, 0, 10); err == nil {
		t.Fatal("expected identifier validation error")
	}
	if _, err := c.RoutesForPage(context.Background(), "not-a-prefix", false, 0, 10); err == nil {
		t.Fatal("expected prefix validation error")
	}
}

// TestRoutesByProtocolPageBird3 proves the paginated path parses attributes in
// the client's dialect. Pagination opens its own disposable connection, so this
// fails if the mode is only threaded through the shared Client connection. The
// stub reports the command it was sent: the reply is the real capture of
// "show route protocol static4 all", so a query that forgot " all" would not
// have produced the attributes it asserts on.
func TestRoutesByProtocolPageBird3(t *testing.T) {
	srv := startFakeBirdServer(t, fixtureBird3ShowRouteProtocolAllWrapped)
	page, err := pageClient(srv.path, Mode3).RoutesByProtocolPage(context.Background(), "static4", true, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if cmd, want := <-srv.cmds, "show route protocol static4 all"; cmd != want {
		t.Errorf("sent %q, want %q", cmd, want)
	}
	if len(page.Tables) != 1 || page.Tables[0].Name != "master4" || len(page.Tables[0].Routes) != 4 {
		t.Fatalf("page = %+v, want master4 with 4 routes", page.Tables)
	}

	wrapped := page.Tables[0].Routes[0]
	if got := len(wrapped.Communities); got != 75 {
		t.Fatalf("wrapped route communities = %d, want 75", got)
	}
	if got, want := wrapped.Communities[44], (Community{A: 65000, B: 45}); got != want {
		t.Errorf("last standard community = %v, want %v from the wrapped line", got, want)
	}
	if got, want := wrapped.Communities[74], (Community{Large: true, A: 64496, B: 4, C: 30}); got != want {
		t.Errorf("last large community = %v, want %v from the wrapped line", got, want)
	}

	next := page.Tables[0].Routes[1]
	if len(next.Communities) != 0 {
		t.Errorf("route after the wrapped one carries communities %v, want none", next.Communities)
	}
	for _, a := range next.Attrs {
		if strings.HasPrefix(a, "(") {
			t.Errorf("continuation line leaked into the following route's Attrs: %q", a)
		}
	}
	if page.HasMore {
		t.Error("HasMore = true for a page covering every route")
	}
}
