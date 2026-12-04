package birdcfg_test

import (
	"slices"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// TestParseProtocolOptionsSplitKeyAndValue pins where the key of an option ends:
// a later stage replaces a value, so it has to find the value without the key.
func TestParseProtocolOptionsSplitKeyAndValue(t *testing.T) {
	src := "protocol bgp AS702_SR3_V4 {\n" +
		"  local as OWNAS;\n" +
		"  neighbor 198.51.100.1 as 702;\n" +
		"  graceful restart;\n" +
		"  deterministic med on;\n" +
		"  ipv4 {\n" +
		"    table T_VERIZON;\n" +
		"    import keep filtered on;\n" +
		"    next hop self;\n" +
		"    export filter transit_export;\n" +
		"  };\n" +
		"}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}

	protocol := file.Nodes[0]
	wantProtocol := []struct{ head, values string }{
		{"local as", "OWNAS"},
		{"neighbor", "198.51.100.1 as 702"},
		{"graceful restart", ""},
		{"deterministic med", "on"},
		{"ipv4", ""},
	}
	if got := len(protocol.Body); got != len(wantProtocol) {
		t.Fatalf("protocol has %d statements, want %d", got, len(wantProtocol))
	}
	for i, want := range wantProtocol {
		statement := protocol.Body[i]
		if got := headText(statement); got != want.head {
			t.Errorf("statement %d head = %q, want %q", i, got, want.head)
		}
		if got := tokenText(statement.Values); got != want.values {
			t.Errorf("statement %d values = %q, want %q", i, got, want.values)
		}
	}

	channel := protocol.Body[4]
	if !channel.Braced {
		t.Error("the ipv4 block is not marked as braced")
	}
	wantChannel := []struct{ head, values string }{
		{"table", "T_VERIZON"},
		{"import keep filtered", "on"},
		{"next hop self", ""},
		{"export filter", "transit_export"},
	}
	if got := len(channel.Body); got != len(wantChannel) {
		t.Fatalf("channel has %d statements, want %d", got, len(wantChannel))
	}
	for i, want := range wantChannel {
		statement := channel.Body[i]
		if got := headText(statement); got != want.head {
			t.Errorf("channel statement %d head = %q, want %q", i, got, want.head)
		}
		if got := tokenText(statement.Values); got != want.values {
			t.Errorf("channel statement %d values = %q, want %q", i, got, want.values)
		}
	}
}

// TestParseProtocolOptionsReportUnknownKeys covers the diagnostic a missing key
// produces: it is reported once and the statement is still kept as tokens.
func TestParseProtocolOptionsReportUnknownKeys(t *testing.T) {
	src := "protocol bgp PEER {\n" +
		"  local as 65000;\n" +
		"  connect delay 5;\n" +
		"  scan time 10;\n" +
		"}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	want := []string{
		`bird.conf:3:3: option error: "connect" is not known for protocol bgp`,
		`bird.conf:4:3: option error: "scan" is not known for protocol bgp`,
	}
	if got := diagnosticText(diags); !slices.Equal(got, want) {
		t.Fatalf("diagnostics = %v, want %v", got, want)
	}
	if got, want := len(file.Nodes[0].Body), 3; got != want {
		t.Fatalf("protocol has %d statements, want %d", got, want)
	}
	unknown := file.Nodes[0].Body[1]
	if got := headText(unknown); got != "connect delay 5" {
		t.Errorf("unknown key head = %q, want the whole statement", got)
	}
	if got := len(unknown.Values); got != 0 {
		t.Errorf("unknown key kept %d value tokens, want 0", got)
	}
}

// TestParseProtocolOptionsAcceptAnUnknownProtocol keeps the parser from rejecting a
// protocol type it does not model: without a list there is nothing to check.
func TestParseProtocolOptionsAcceptAnUnknownProtocol(t *testing.T) {
	file, diags := birdcfg.ParseFile("bird.conf", "protocol wireguard TUNNEL {\n  scan time 10;\n}\n")
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}
	if got, want := headText(file.Nodes[0].Body[0]), "scan time 10"; got != want {
		t.Errorf("statement head = %q, want the whole statement %q", got, want)
	}
}

// TestParseCLIBlockAcceptsTheBIRD2Form covers the one place a command stands without
// its terminator: BIRD 2 accepted "cli \"...\" { restrict };" and BIRD 3 requires
// "restrict;".
func TestParseCLIBlockAcceptsTheBIRD2Form(t *testing.T) {
	src := "cli \"/run/birdy/bird.ctl\" { restrict };\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}
	cli := file.Nodes[0]
	if got, want := cli.Kind, birdcfg.NodeCLI; got != want {
		t.Fatalf("kind = %v, want %v", got, want)
	}
	if got, want := len(cli.Body), 1; got != want {
		t.Fatalf("cli block has %d statements, want %d", got, want)
	}
	if got, want := headText(cli.Body[0]), "restrict"; got != want {
		t.Errorf("cli command = %q, want %q", got, want)
	}
}
