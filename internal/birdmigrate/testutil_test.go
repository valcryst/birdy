package birdmigrate_test

import (
	"os"
	"path/filepath"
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

func assertCandidateParses(t *testing.T, result *birdmigrate.Result) {
	t.Helper()
	candidate := result.FileSet.Parse()
	if len(candidate.Diagnostics) != 0 {
		t.Fatalf("migrated candidate reported %v", candidate.Diagnostics)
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
