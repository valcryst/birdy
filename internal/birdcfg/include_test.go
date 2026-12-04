package birdcfg_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func TestParseConfigTreeFollowsIncludes(t *testing.T) {
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"bird.conf":    "include \"01.conf\";\ninclude \"bgp.d/*.conf\";\n",
		"01.conf":      "include \"parts/x.conf\";\n",
		"parts/x.conf": "router id 192.0.2.1;\n",
		"bgp.d/b.conf": "router id 192.0.2.3;\n",
		"bgp.d/a.conf": "router id 192.0.2.2;\n",
	})

	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}

	// Depth-first at each include site, glob matches in name order.
	want := []string{
		"bird.conf", "01.conf", "parts/x.conf", "bgp.d/a.conf", "bgp.d/b.conf",
	}
	got := make([]string, 0, len(parsed.Files))
	for _, file := range parsed.Files {
		got = append(got, filepath.ToSlash(file.Source.Path))
	}
	if !slices.Equal(got, prefixEach(root, want)) {
		t.Errorf("files = %v, want %v", got, prefixEach(root, want))
	}
	if parsed.Root != parsed.Files[0] {
		t.Errorf("Root is not the first file (%v)", parsed.Root)
	}

	includes := parsed.Root.Nodes
	if got, want := len(includes), 2; got != want {
		t.Fatalf("bird.conf has %d statements, want %d", got, want)
	}
	if got, want := len(includes[0].Include), 1; got != want {
		t.Errorf("01.conf include resolved to %d files, want %d", got, want)
	}
	if got, want := len(includes[1].Include), 2; got != want {
		t.Errorf("glob include resolved to %d files, want %d", got, want)
	}
	if got, want := filepath.Base(includes[1].Include[0].Source.Path), "a.conf"; got != want {
		t.Errorf("first glob match is %q, want %q", got, want)
	}
}

var includeErrorCases = []struct {
	name  string
	files map[string]string
	want  string
}{
	{
		name:  "missing file",
		files: map[string]string{"bird.conf": "include \"nope.conf\";\n"},
		want:  `include error: "nope.conf" cannot be resolved`,
	},
	{
		name: "cycle",
		files: map[string]string{
			"bird.conf": "include \"a.conf\";\n",
			"a.conf":    "include \"b.conf\";\n",
			"b.conf":    "include \"a.conf\";\n",
		},
		want: `include error: include cycle: "a.conf" is already open`,
	},
	{
		name: "duplicate include",
		files: map[string]string{
			"bird.conf": "include \"a.conf\";\ninclude \"a.conf\";\n",
			"a.conf":    "router id 192.0.2.1;\n",
		},
		want: `include error: "a.conf" is included more than once`,
	},
	{
		name: "depth beyond the BIRD limit",
		files: map[string]string{
			"bird.conf": "include \"i1.conf\";\n",
			"i1.conf":   "include \"i2.conf\";\n",
			"i2.conf":   "include \"i3.conf\";\n",
			"i3.conf":   "include \"i4.conf\";\n",
			"i4.conf":   "include \"i5.conf\";\n",
			"i5.conf":   "include \"i6.conf\";\n",
			"i6.conf":   "include \"i7.conf\";\n",
			"i7.conf":   "include \"i8.conf\";\n",
			"i8.conf":   "include \"i9.conf\";\n",
			"i9.conf":   "router id 192.0.2.1;\n",
		},
		want: "include error: include depth 9 exceeds the limit of 8",
	},
	{
		name:  "path above the root",
		files: map[string]string{"bird.conf": "include \"../outside.conf\";\n"},
		want:  `include error: path "../outside.conf" is outside the config root`,
	},
	{
		name:  "empty path",
		files: map[string]string{"bird.conf": "include \"\";\n"},
		want:  "include error: empty path",
	},
}

func TestParseConfigTreeReportsIncludeErrors(t *testing.T) {
	for _, tt := range includeErrorCases {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeConfigFiles(t, root, tt.files)

			parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
			if got, want := len(parsed.Diagnostics), 1; got != want {
				t.Fatalf("diagnostics = %v, want %d", parsed.Diagnostics, want)
			}
			if got := parsed.Diagnostics[0].Message; !strings.Contains(got, tt.want) {
				t.Errorf("diagnostic = %q, want it to contain %q", got, tt.want)
			}
			if parsed.Root == nil {
				t.Error("the entry file was not parsed")
			}
		})
	}
}

func TestParseConfigTreeResolvesRelativeRoot(t *testing.T) {
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"bird.conf": "include \"01.conf\";\n",
		"01.conf":   "router id 192.0.2.1;\n",
	})
	t.Chdir(root)

	parsed := birdcfg.ParseConfigTree(".", "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
	if got, want := len(parsed.Files), 2; got != want {
		t.Fatalf("parsed %d files, want %d", got, want)
	}
	if got := parsed.Files[0].Source.Path; !filepath.IsAbs(got) {
		t.Errorf("file path %q is not absolute", got)
	}
}

func TestParseConfigTreeRefusesSymlinkOutOfRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs os.Symlink")
	}
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.conf")
	if err := os.WriteFile(secret, []byte("router id 192.0.2.1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(root, "linked.conf")); err != nil {
		t.Fatal(err)
	}
	writeConfigFiles(t, root, map[string]string{"bird.conf": "include \"linked.conf\";\n"})

	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if got, want := len(parsed.Diagnostics), 1; got != want {
		t.Fatalf("diagnostics = %v, want %d", parsed.Diagnostics, want)
	}
	if got := parsed.Diagnostics[0].Message; !strings.Contains(got, "outside the config root") {
		t.Errorf("diagnostic = %q, want it to refuse the symlink", got)
	}
	if got, want := len(parsed.Files), 1; got != want {
		t.Errorf("parsed %d files, want only the entry", got)
	}
}

func TestParseConfigTreeRefusesASymlinkedEntryOutOfRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs os.Symlink")
	}
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.conf")
	if err := os.WriteFile(secret, []byte("router id 192.0.2.1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(root, "bird.conf")); err != nil {
		t.Fatal(err)
	}

	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")

	if got, want := len(parsed.Diagnostics), 1; got != want {
		t.Fatalf("diagnostics = %v, want %d", parsed.Diagnostics, want)
	}
	if got := parsed.Diagnostics[0].Message; !strings.Contains(got, `"bird.conf" resolves to`) ||
		!strings.Contains(got, "outside the config root") {
		t.Errorf("diagnostic = %q, want it to refuse the entry symlink", got)
	}
	if parsed.Root != nil || len(parsed.Files) != 0 {
		t.Errorf("parsed %v, want nothing read through the entry", parsed.Files)
	}
}

func TestParseConfigTreeRefusesAWildcardSymlinkOutOfRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs os.Symlink")
	}
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.conf")
	if err := os.WriteFile(secret, []byte("router id 192.0.2.9;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"bird.conf":    "include \"bgp.d/*.conf\";\n",
		"bgp.d/a.conf": "router id 192.0.2.2;\n",
	})
	if err := os.Symlink(secret, filepath.Join(root, "bgp.d", "b.conf")); err != nil {
		t.Fatal(err)
	}

	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")

	if got, want := len(parsed.Diagnostics), 1; got != want {
		t.Fatalf("diagnostics = %v, want %d", parsed.Diagnostics, want)
	}
	if got := parsed.Diagnostics[0].Message; !strings.Contains(got, `"bgp.d/b.conf" resolves to`) ||
		!strings.Contains(got, "outside the config root") {
		t.Errorf("diagnostic = %q, want it to refuse the matched symlink", got)
	}
	got := make([]string, 0, len(parsed.Files))
	for _, file := range parsed.Files {
		got = append(got, filepath.ToSlash(file.Source.Path))
	}
	want := prefixEach(root, []string{"bird.conf", "bgp.d/a.conf"})
	if !slices.Equal(got, want) {
		t.Errorf("files = %v, want only the entry and the in-root match %v", got, want)
	}
}

func TestParseConfigTreeFollowsASymlinkInsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs os.Symlink")
	}
	root := t.TempDir()
	writeConfigFiles(t, root, map[string]string{
		"bird.conf":       "include \"parts/link.conf\";\n",
		"parts/real.conf": "router id 192.0.2.1;\n",
	})
	if err := os.Symlink("real.conf", filepath.Join(root, "parts", "link.conf")); err != nil {
		t.Fatal(err)
	}

	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")

	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
	if got, want := len(parsed.Files), 2; got != want {
		t.Fatalf("parsed %d files, want %d", got, want)
	}
	if got, want := filepath.ToSlash(parsed.Files[1].Source.Path), filepath.ToSlash(filepath.Join(root, "parts/link.conf")); got != want {
		t.Errorf("included path = %q, want %q", got, want)
	}
	if got, want := parsed.Files[1].Source.Text, "router id 192.0.2.1;\n"; got != want {
		t.Errorf("included text = %q, want %q", got, want)
	}
}

func writeConfigFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func prefixEach(root string, names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, filepath.ToSlash(filepath.Join(root, name)))
	}
	return out
}
