package birdc

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestRoutingTablesListsOnlyRoutingTableSymbols(t *testing.T) {
	srv := startFakeBirdServer(t, "1010-vrf_b  \trouting table\n"+
		"1010-master4\trouting table\n"+
		"1010-all\trouting table\n"+
		"1010-edge_in\tfilter\n"+
		"1010-master6\trouting table\n"+
		"0000 \n")
	c, err := Dial(srv.path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	got, err := c.RoutingTables(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"master4", "master6", "vrf_b"}; !slices.Equal(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
	if cmd, want := <-srv.cmds, "show symbols table"; cmd != want {
		t.Errorf("sent %q, want %q", cmd, want)
	}
}

func TestRoutesForTablePageSendsTheTableToBird(t *testing.T) {
	srv := startFakeBirdServer(t, buildRouteReply(1))
	if _, err := pageClient(srv.path, Mode2).RoutesForTablePage(context.Background(), "10.0.0.0/24", "master4", true, 0, 10); err != nil {
		t.Fatal(err)
	}
	if cmd, want := <-srv.cmds, "show route for 10.0.0.0/24 table master4 all"; cmd != want {
		t.Errorf("sent %q, want %q", cmd, want)
	}

	if _, err := pageClient(srv.path, Mode2).RoutesForTablePage(context.Background(), "10.0.0.0/24", "master4 protocol x", true, 0, 10); err == nil {
		t.Error("a table name with a space reached the command line")
	}
	if _, err := pageClient(srv.path, Mode2).RoutesForTablePage(context.Background(), "10.0.0.0/24", "all", true, 0, 10); err == nil {
		t.Error("the keyword all reached the command line as a table name")
	}
	if err := ValidateRoutingTableName("ALL"); err != nil {
		t.Errorf("ALL is an ordinary table name: %v", err)
	}
}
