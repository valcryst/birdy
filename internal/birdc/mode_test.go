package birdc

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestDialWithMode pins the dialect at the connection boundary: the mode is a
// per-client decision, the unset zero value keeps the BIRD 2.x path, and an
// unsupported mode is refused instead of silently parsed as BIRD 2.
func TestDialWithMode(t *testing.T) {
	path, _ := scriptedBird(t, map[string]string{})
	for _, tc := range []struct {
		name    string
		mode    Mode
		viaDial bool
		want    Mode
		wantErr string
	}{
		{name: "bird 2", mode: Mode2, want: Mode2},
		{name: "bird 3", mode: Mode3, want: Mode3},
		{name: "unset means bird 2", want: Mode2},
		{name: "Dial keeps bird 2", viaDial: true, want: Mode2},
		{name: "unsupported mode", mode: Mode(4), wantErr: "unsupported BIRD mode 4"},
		{name: "negative mode", mode: Mode(-1), wantErr: "unsupported BIRD mode -1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				c   *Client
				err error
			)
			if tc.viaDial {
				c, err = Dial(path, 5*time.Second)
			} else {
				c, err = DialWithMode(path, tc.mode, 5*time.Second)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if got := c.Mode(); got != tc.want {
				t.Errorf("Mode() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestRoutesForAllBird3 proves the unpaginated query path parses attributes in
// the client's dialect: it reuses the shared connection, so it must not fall
// back to the BIRD 2 attribute spelling the parser is backwards compatible
// with. Only an " all" query carries attributes, and the stub answers nothing
// but the exact command, so the command and the captured reply cannot drift
// apart.
func TestRoutesForAllBird3(t *testing.T) {
	path, sent := scriptedBird(t, map[string]string{
		"show route for 203.0.113.0/24 all": fixtureBird3ShowRouteForAll,
	})
	c, err := DialWithMode(path, Mode3, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	tables, err := c.RoutesFor(context.Background(), "203.0.113.0/24", true)
	if err != nil {
		t.Fatal(err)
	}
	if cmd, want := <-sent, "show route for 203.0.113.0/24 all"; cmd != want {
		t.Errorf("sent %q, want %q", cmd, want)
	}
	if len(tables) != 1 || len(tables[0].Routes) != 1 {
		t.Fatalf("tables = %+v, want one route", tables)
	}
	want := []Community{
		{A: 65535, B: 700},
		{Large: true, A: 65551, B: 2, C: 1},
	}
	if got := tables[0].Routes[0].Communities; !slices.Equal(got, want) {
		t.Errorf("communities = %v, want %v", got, want)
	}
}
