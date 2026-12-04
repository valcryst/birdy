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
	gotPaths := make([]string, 0, len(set.Files))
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
	wantChanged := []bool{false, false, false, false, false, false}
	gotChanged := make([]bool, len(set.Files))
	for i, file := range set.Files {
		gotChanged[i] = file.Changed()
	}
	if !slices.Equal(gotChanged, wantChanged) {
		t.Errorf("changed = %v, want %v", gotChanged, wantChanged)
	}
}

func TestBuildFileSetRefusesAPathItCannotAnchor(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)

	t.Run("file above the config directory", func(t *testing.T) {
		set, err := birdcfg.BuildFileSet(parsed, filepath.Join(configDir, "bgp.d"), nil)

		if !errors.Is(err, birdcfg.ErrPathOutsideConfigDir) {
			t.Fatalf("BuildFileSet error = %v, want ErrPathOutsideConfigDir", err)
		}
		if set != nil {
			t.Errorf("BuildFileSet returned %v, want no set", set.Files)
		}
	})

	t.Run("relative config directory", func(t *testing.T) {
		set, err := birdcfg.BuildFileSet(parsed, "etc/bird", nil)

		if err == nil {
			t.Fatal("BuildFileSet with a relative config directory error = nil, want a refusal")
		}
		if got, want := err.Error(), `config directory "etc/bird" is not absolute`; !strings.Contains(got, want) {
			t.Errorf("BuildFileSet error = %q, want it to contain %q", got, want)
		}
		if set != nil {
			t.Errorf("BuildFileSet returned %v, want no set", set.Files)
		}
	})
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
	wantChanged := []bool{false, false, false, true, false, false}
	gotChanged := make([]bool, len(set.Files))
	for i, file := range set.Files {
		gotChanged[i] = file.Changed()
	}
	if !slices.Equal(gotChanged, wantChanged) {
		t.Errorf("changed = %v, want %v", gotChanged, wantChanged)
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

func TestParseReportsACandidateThatNoLongerParses(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)
	verizon := parsed.Files[3]
	end := birdcfg.Position{Offset: len(verizon.Source.Text)}

	set, err := birdcfg.BuildFileSet(parsed, configDir, []birdcfg.Edit{
		{Span: birdcfg.Span{File: verizon.Source.Path, Start: end, End: end}, Text: "}"},
	})
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}

	candidate := set.Parse()

	want := []string{
		filepath.Join(configDir, "bgp.d/verizon.conf") + `:4:1: syntax error: unexpected "}"`,
	}
	got := make([]string, 0, len(candidate.Diagnostics))
	for _, diag := range candidate.Diagnostics {
		got = append(got, diag.String())
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
	if candidate.Logical != "" {
		t.Errorf("logical config = %q, want none for a candidate with a syntax error", candidate.Logical)
	}
}

func TestParseReportsAnIncludeTheCandidateCannotResolve(t *testing.T) {
	configDir, parsed := newWriterCorpus(t)
	include := parsed.Root.Nodes[1]

	set, err := birdcfg.BuildFileSet(parsed, configDir, []birdcfg.Edit{
		{Span: include.Span, Text: `include "/etc/bird/other.conf";`},
	})
	if err != nil {
		t.Fatalf("BuildFileSet: %v", err)
	}

	candidate := set.Parse()

	want := []string{
		filepath.Join(configDir, "bird.conf") + `:2:1: include error: no candidate file for "/etc/bird/other.conf"`,
	}
	got := make([]string, 0, len(candidate.Diagnostics))
	for _, diag := range candidate.Diagnostics {
		got = append(got, diag.String())
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics = %v, want %v", got, want)
	}
	if candidate.Logical != "" {
		t.Errorf("logical config = %q, want none while %q is unresolved", candidate.Logical, `include "/etc/bird/other.conf";`)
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
	got := make([]string, 0, len(candidate.Diagnostics))
	for _, diag := range candidate.Diagnostics {
		got = append(got, diag.String())
	}
	if !slices.Equal(got, want) {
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
