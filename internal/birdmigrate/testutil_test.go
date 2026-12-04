package birdmigrate_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/birdmigrate"
)

func parseConfigTree(t *testing.T, files map[string]string) (string, *birdcfg.ParsedConfig) {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create directory for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	parsed := birdcfg.ParseConfigTree(root, "/bird.conf")
	if len(parsed.Diagnostics) != 0 {
		t.Fatalf("ParseConfigTree reported %v", parsed.Diagnostics)
	}
	return root, parsed
}

func migrateSource(t *testing.T, source string) (*birdmigrate.Result, string) {
	t.Helper()
	root, parsed := parseConfigTree(t, map[string]string{"bird.conf": source})
	result, err := birdmigrate.Migrate(parsed, root)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return result, result.FileSet.Files[0].Content
}

// assertMigration migrates src and requires the exact output, the exact rule list
// and, for wantDiag, one matching diagnostic; "" for want means unchanged and ""
// for wantDiag means no diagnostics at all.
func assertMigration(t *testing.T, src, want string, wantRules []birdmigrate.Rule, wantDiag string) {
	t.Helper()
	result, got := migrateSource(t, src)
	if want == "" {
		want = src
	}
	if got != want {
		t.Errorf("migrated config = %q, want %q", got, want)
	}
	if rules := changeRules(result.Report); !slices.Equal(rules, wantRules) {
		t.Errorf("rules = %v, want %v", rules, wantRules)
	}
	if wantDiag != "" {
		assertDiagnosticContains(t, result.Report, wantDiag)
	} else if len(result.Report.Diagnostics) != 0 {
		t.Errorf("diagnostics = %v, want none", diagnosticMessages(result.Report))
	}
	if candidate := result.FileSet.Parse(); len(candidate.Diagnostics) != 0 {
		t.Errorf("migrated candidate reported %v", candidate.Diagnostics)
	}
}

func changeRules(report birdmigrate.Report) []birdmigrate.Rule {
	rules := make([]birdmigrate.Rule, 0, len(report.Changes))
	for _, change := range report.Changes {
		rules = append(rules, change.Rule)
	}
	return rules
}

func diagnosticMessages(report birdmigrate.Report) []string {
	messages := make([]string, 0, len(report.Diagnostics))
	for _, diagnostic := range report.Diagnostics {
		messages = append(messages, diagnostic.Message)
	}
	return messages
}

func assertDiagnosticContains(t *testing.T, report birdmigrate.Report, fragment string) {
	t.Helper()
	for _, message := range diagnosticMessages(report) {
		if strings.Contains(message, fragment) {
			return
		}
	}
	t.Fatalf("diagnostics = %v, want one containing %q", diagnosticMessages(report), fragment)
}
