package birdcfg_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// The reader root stands in for "/", the config directory for the subtree a write targets.
const (
	writerBirdConf = "router id 192.0.2.1;\n" +
		"include \"/etc/bird/01.conf\";\n" +
		"include \"/etc/bird/bgp.d/*.conf\";\n"
	writerFirstInclude = "include \"/etc/bird/static.conf\";"
	writerStaticConf   = "protocol static static_v4 {\n" +
		"\troute 198.51.100.0/24 reject;\n" +
		"}\n"
	writerVersatelConf = "protocol bgp v4_versatel {\n" +
		"\tneighbor 192.0.2.1 as 65001;\n" +
		"include \"/etc/bird/channels/*.conf\";\n" +
		"}\n"
	writerChannelConf = "ipv4 { import all; };\n"
	writerVerizonConf = "protocol bgp v4_verizon {\n" +
		"\tneighbor 192.0.2.9 as 65009;\n" +
		"}\n"
)

func TestBuildFileSetKeepsLogicalOrderAndConfigRelativePaths(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)

	set, err := birdcfg.BuildFileSet(parsed, configDir, nil)
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}

	wantPaths := []string{
		"bird.conf", "01.conf", "static.conf", "bgp.d/verizon.conf", "bgp.d/versatel.conf", "channels/6.conf",
	}
	var gotPaths []string
	for _, file := range set.Files {
		gotPaths = append(gotPaths, file.Path)
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Errorf("paths = %v, want %v", gotPaths, wantPaths)
	}
	if set.ConfigDir != configDir {
		t.Errorf("ConfigDir = %q, want %q", set.ConfigDir, configDir)
	}
	if got, want := set.Files[0].SourcePath, filepath.Join(configDir, "bird.conf"); got != want {
		t.Errorf("source path = %q, want %q", got, want)
	}
	if got, want := set.Files[4].Content, writerVersatelConf; got != want {
		t.Errorf("content of %s = %q, want %q", set.Files[4].Path, got, want)
	}
	if changed := changedPaths(set); changed != nil {
		t.Errorf("changed = %v, want none without edits", changed)
	}
}

func TestBuildFileSetRefusesAPathItCannotAnchor(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)
	tests := []struct {
		name      string
		configDir string
		want      string
		wantIs    error
	}{
		{name: "file above the config directory", configDir: filepath.Join(configDir, "bgp.d"), wantIs: birdcfg.ErrPathOutsideConfigDir},
		{name: "relative config directory", configDir: "etc/bird", want: `config directory "etc/bird" is not absolute`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set, err := birdcfg.BuildFileSet(parsed, tt.configDir, nil)

			if err == nil {
				t.Fatal("BuildFileSet error = nil, want a refusal")
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("BuildFileSet error = %v, want %v", err, tt.wantIs)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("BuildFileSet error = %q, want it to contain %q", err, tt.want)
			}
			if set != nil {
				t.Errorf("BuildFileSet returned %v, want no set", set.Files)
			}
		})
	}
}

func TestParseExpandsIncludesAtTheIncludeSite(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)
	neighbor := parsed.Files[3].Nodes[0].Body[0]

	set, err := birdcfg.BuildFileSet(parsed, configDir, []birdcfg.Edit{
		{Span: neighbor.Span, Text: "neighbor 192.0.2.10 as 65009;"},
	})
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}
	wantEdited := "protocol bgp v4_verizon {\n" +
		"\tneighbor 192.0.2.10 as 65009;\n" +
		"}\n"
	if got := set.Files[3].Content; got != wantEdited {
		t.Errorf("content of %s = %q, want %q", set.Files[3].Path, got, wantEdited)
	}
	if got, want := changedPaths(set), []string{"bgp.d/verizon.conf"}; !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}

	candidate := set.Parse()

	if len(candidate.Diagnostics) != 0 {
		t.Fatalf("Parse reported %v", candidate.Diagnostics)
	}
	wantLogical := "router id 192.0.2.1;\n" +
		"protocol static static_v4 {\n" +
		"\troute 198.51.100.0/24 reject;\n" +
		"}\n" +
		"\n" +
		"protocol bgp v4_verizon {\n" +
		"\tneighbor 192.0.2.10 as 65009;\n" +
		"}\n" +
		"protocol bgp v4_versatel {\n" +
		"\tneighbor 192.0.2.1 as 65001;\n" +
		"ipv4 { import all; };\n" +
		"\n" +
		"}\n" +
		"\n"
	if got := candidate.Logical; got != wantLogical {
		t.Errorf("logical config = %q, want %q", got, wantLogical)
	}
}

// A candidate that fails to parse or resolve must report the diagnostic and no
// logical text, so nothing downstream validates a half-read config.
func TestParseReportsAFailingCandidate(t *testing.T) {
	tests := []struct {
		name string
		edit func(parsed *birdcfg.ParsedConfig) birdcfg.Edit
		want string
	}{
		{
			name: "syntax error",
			edit: func(parsed *birdcfg.ParsedConfig) birdcfg.Edit {
				verizon := parsed.Files[3]
				end := birdcfg.Position{Offset: len(verizon.Source.Text)}
				return birdcfg.Edit{Span: birdcfg.Span{File: verizon.Source.Path, Start: end, End: end}, Text: "}"}
			},
			want: "bgp.d/verizon.conf:4:1: syntax error: unexpected \"}\"",
		},
		{
			name: "unresolvable include",
			edit: func(parsed *birdcfg.ParsedConfig) birdcfg.Edit {
				return birdcfg.Edit{Span: parsed.Root.Nodes[1].Span, Text: `include "/etc/bird/other.conf";`}
			},
			want: "bird.conf:2:1: include error: no candidate file for \"/etc/bird/other.conf\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir, parsed := newWriterCorpus(t)
			set, err := birdcfg.BuildFileSet(parsed, configDir, []birdcfg.Edit{tt.edit(parsed)})
			if err != nil {
				t.Fatalf("BuildFileSet: %v", err)
			}

			candidate := set.Parse()

			want := []string{configDir + "/" + tt.want}
			if got := diagnosticStrings(candidate); !slices.Equal(got, want) {
				t.Errorf("diagnostics = %v, want %v", got, want)
			}
			if candidate.Logical != "" {
				t.Errorf("logical config = %q, want none", candidate.Logical)
			}
		})
	}
}

func TestParseStopsAnIncludeCycle(t *testing.T) {
	configDir := t.TempDir()
	entry := &birdcfg.File{Source: &birdcfg.SourceFile{
		Path: filepath.Join(configDir, "a.conf"),
		Text: "include \"b.conf\";\n",
	}}
	second := &birdcfg.File{Source: &birdcfg.SourceFile{
		Path: filepath.Join(configDir, "b.conf"),
		Text: "include \"a.conf\";\n",
	}}
	entry.Nodes = []*birdcfg.Node{includeNodeOf("b.conf", second)}
	second.Nodes = []*birdcfg.Node{includeNodeOf("a.conf", entry)}
	parsed := &birdcfg.ParsedConfig{Files: []*birdcfg.File{entry, second}, Root: entry}

	set, err := birdcfg.BuildFileSet(parsed, configDir, nil)
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}

	candidate := set.Parse()

	want := []string{
		filepath.Join(configDir, "a.conf") + `: include error: include cycle: "a.conf" is already open`,
	}
	if got := diagnosticStrings(candidate); !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
}

func newWriterCorpus(t *testing.T) (string, *birdcfg.ParsedConfig) {
	t.Helper()
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"etc/bird/bird.conf":           writerBirdConf,
		"etc/bird/01.conf":             writerFirstInclude,
		"etc/bird/static.conf":         writerStaticConf,
		"etc/bird/bgp.d/versatel.conf": writerVersatelConf,
		"etc/bird/bgp.d/verizon.conf":  writerVerizonConf,
		"etc/bird/channels/6.conf":     writerChannelConf,
	})
	parsed := birdcfg.ParseConfigTree(root, "/etc/bird/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
	return filepath.Join(root, "etc/bird"), parsed
}

func includeNodeOf(pattern string, includes ...*birdcfg.File) *birdcfg.Node {
	return &birdcfg.Node{
		Kind:    birdcfg.NodeInclude,
		Head:    []birdcfg.Token{{Text: "include"}, {Text: strconv.Quote(pattern)}},
		Include: includes,
	}
}

func changedPaths(set *birdcfg.FileSet) []string {
	var paths []string
	for _, file := range set.Files {
		if file.Changed() {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

func diagnosticStrings(candidate *birdcfg.Candidate) []string {
	var out []string
	for _, diag := range candidate.Diagnostics {
		out = append(out, diag.String())
	}
	return out
}
