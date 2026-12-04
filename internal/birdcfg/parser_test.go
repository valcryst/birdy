package birdcfg_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func TestParseFileBuildsStatementsAndBlocks(t *testing.T) {
	src := "log stderr all;\n" +
		"protocol bgp PEER from tmpl {\n" +
		"\tlocal as 65000;\n" +
		"\tipv4 { import all; };\n" +
		"}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}

	if got, want := nodeKinds(file.Nodes), []birdcfg.NodeKind{birdcfg.NodeLog, birdcfg.NodeProtocol}; !slices.Equal(got, want) {
		t.Errorf("top-level kinds = %v, want %v", got, want)
	}
	if got, want := headText(file.Nodes[0]), "log stderr all"; got != want {
		t.Errorf("log head = %q, want %q", got, want)
	}
	if got, want := headText(file.Nodes[1]), "protocol bgp PEER from tmpl"; got != want {
		t.Errorf("protocol head = %q, want %q", got, want)
	}

	protocol := file.Nodes[1]
	if got, want := len(protocol.Body), 2; got != want {
		t.Fatalf("protocol body has %d statements, want %d", got, want)
	}
	channel := protocol.Body[1]
	if channel.Kind != birdcfg.NodeBlock {
		t.Errorf("channel kind = %v, want NodeBlock", channel.Kind)
	}
	// The ';' after a block belongs to that block's statement, not to the
	// protocol around it.
	if got, want := sliceSource(file.Source.Text, channel.Span), "ipv4 { import all; };"; got != want {
		t.Errorf("channel slice = %q, want %q", got, want)
	}
	wantProtocol := "protocol bgp PEER from tmpl {\n\tlocal as 65000;\n\tipv4 { import all; };\n}"
	if got := sliceSource(file.Source.Text, protocol.Span); got != wantProtocol {
		t.Errorf("protocol slice = %q, want %q", got, wantProtocol)
	}
}

func TestParseFileBindsElseToIf(t *testing.T) {
	t.Run("across the semicolon", func(t *testing.T) {
		src := "if a then reject;\nelse accept;\n"
		file, diags := birdcfg.ParseFile("bird.conf", src)
		if len(diags) != 0 {
			t.Fatalf("ParseFile reported %v", diags)
		}
		if got, want := len(file.Nodes), 1; got != want {
			t.Fatalf("statements = %d, want %d (the else belongs to the if)", got, want)
		}
		if got, want := sliceSource(src, file.Nodes[0].Span), strings.TrimSuffix(src, "\n"); got != want {
			t.Errorf("if statement slice = %q, want %q", got, want)
		}
	})

	t.Run("without a preceding if", func(t *testing.T) {
		src := "reject;\nelse accept;\n"
		file, diags := birdcfg.ParseFile("bird.conf", src)
		if len(diags) != 0 {
			t.Fatalf("ParseFile reported %v", diags)
		}
		if got, want := len(file.Nodes), 2; got != want {
			t.Fatalf("statements = %d, want %d", got, want)
		}
		if got, want := headText(file.Nodes[1]), "else accept"; got != want {
			t.Errorf("second head = %q, want %q", got, want)
		}
	})
}

func TestParseFileReadsCommaListBlock(t *testing.T) {
	src := "log syslog { warning, error, auth };\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}
	if got, want := len(file.Nodes), 1; got != want {
		t.Fatalf("statements = %d, want %d", got, want)
	}
	log := file.Nodes[0]
	if log.Kind != birdcfg.NodeLog {
		t.Errorf("kind = %v, want NodeLog", log.Kind)
	}
	if got, want := len(log.Body), 1; got != want {
		t.Fatalf("log body has %d statements, want %d", got, want)
	}
	if got, want := headText(log.Body[0]), "warning , error , auth"; got != want {
		t.Errorf("log classes = %q, want %q", got, want)
	}
}

func TestParseFileReportsBrokenStructure(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "unclosed block",
			src:  "protocol x {\n\tscan time 10;\n",
			want: []string{`bird.conf:1:12: syntax error: unclosed block: expected "}", found end of file`},
		},
		{
			name: "closing brace without a block",
			src:  "}\n",
			want: []string{`bird.conf:1:1: syntax error: unexpected "}"`},
		},
		{
			name: "missing semicolon",
			src:  "scan time 10",
			want: []string{`bird.conf:1:13: syntax error: expected ";", found end of file`},
		},
		{
			name: "include without a quoted path",
			src:  "include foo;\n",
			want: []string{`bird.conf:1:1: syntax error: include expects a quoted path`},
		},
		{
			name: "empty statement inside a block",
			src:  "protocol x { ; }\n",
			want: []string{`bird.conf:1:14: syntax error: unexpected ";"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := birdcfg.ParseFile("bird.conf", tt.src)
			got := make([]string, 0, len(diags))
			for _, diag := range diags {
				got = append(got, diag.String())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ParseFile(%q) diagnostics = %v, want %v", tt.src, got, tt.want)
			}
		})
	}
}

func nodeKinds(nodes []*birdcfg.Node) []birdcfg.NodeKind {
	kinds := make([]birdcfg.NodeKind, 0, len(nodes))
	for _, node := range nodes {
		kinds = append(kinds, node.Kind)
	}
	return kinds
}

func headText(node *birdcfg.Node) string {
	texts := make([]string, 0, len(node.Head))
	for _, token := range node.Head {
		texts = append(texts, token.Text)
	}
	return strings.Join(texts, " ")
}

func sliceSource(src string, span birdcfg.Span) string {
	return src[span.Start.Offset:span.End.Offset]
}
