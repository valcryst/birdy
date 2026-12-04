package birdcfg_test

import (
	"errors"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func TestApplyEditsPreservesTheBytesOutsideTheSpans(t *testing.T) {
	src := "# sr3 peers\n" +
		"protocol bgp v4_versatel {\n" +
		"\t# transit\n" +
		"\tneighbor 192.0.2.1 as 65001;\n" +
		"\tlocal as 65000;\n" +
		"}\n" +
		"\n" +
		"/* keep me */\n" +
		"protocol bgp v4_verizon {\n" +
		"\tneighbor 192.0.2.9 as 65009;\n" +
		"}\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}
	transit := file.Nodes[0].Body[0]

	// The edits are passed in reverse order and the second one is empty, which
	// inserts at the end of the neighbor statement instead of replacing bytes.
	got, err := birdcfg.ApplyEdits(file, []birdcfg.Edit{
		{Span: file.Nodes[1].Body[0].Span, Text: "neighbor 192.0.2.10 as 65009;"},
		{Span: birdcfg.Span{File: "bird.conf", Start: transit.Span.End, End: transit.Span.End}, Text: "\n\timport keep filtered;"},
	})
	if err != nil {
		t.Fatalf("ApplyEdits: %v", err)
	}

	want := "# sr3 peers\n" +
		"protocol bgp v4_versatel {\n" +
		"\t# transit\n" +
		"\tneighbor 192.0.2.1 as 65001;\n" +
		"\timport keep filtered;\n" +
		"\tlocal as 65000;\n" +
		"}\n" +
		"\n" +
		"/* keep me */\n" +
		"protocol bgp v4_verizon {\n" +
		"\tneighbor 192.0.2.10 as 65009;\n" +
		"}\n"
	if got != want {
		t.Errorf("ApplyEdits = %q, want %q", got, want)
	}
	if file.Source.Text != src {
		t.Error("ApplyEdits changed the parsed source, want the file left as it was read")
	}
}

func TestApplyEditsRejectsUnusableEdits(t *testing.T) {
	const src = "router id 192.0.2.1;\n"
	file, diags := birdcfg.ParseFile("bird.conf", src)
	if len(diags) != 0 {
		t.Fatalf("ParseFile reported %v", diags)
	}

	tests := []struct {
		name  string
		edits []birdcfg.Edit
		want  error
	}{
		{
			name: "overlapping spans",
			edits: []birdcfg.Edit{
				{Span: editSpan(0, 6), Text: ""},
				{Span: editSpan(3, 8), Text: ""},
			},
			want: birdcfg.ErrEditOverlap,
		},
		{
			name:  "span beyond the file",
			edits: []birdcfg.Edit{{Span: editSpan(5, len(src)+1), Text: ""}},
			want:  birdcfg.ErrEditOutsideFile,
		},
		{
			name:  "span of another file",
			edits: []birdcfg.Edit{{Span: birdcfg.Span{File: "other.conf"}, Text: ""}},
			want:  birdcfg.ErrEditFileMismatch,
		},
		{
			name:  "boundary inside a token",
			edits: []birdcfg.Edit{{Span: editSpan(1, 3), Text: ""}},
			want:  birdcfg.ErrEditSplitsToken,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := birdcfg.ApplyEdits(file, tt.edits)

			if !errors.Is(err, tt.want) {
				t.Fatalf("ApplyEdits error = %v, want %v", err, tt.want)
			}
			if got != "" {
				t.Errorf("ApplyEdits = %q, want no text for a refused edit", got)
			}
		})
	}
}

func editSpan(from, to int) birdcfg.Span {
	return birdcfg.Span{
		File:  "bird.conf",
		Start: birdcfg.Position{Offset: from},
		End:   birdcfg.Position{Offset: to},
	}
}
