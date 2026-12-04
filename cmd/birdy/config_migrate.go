package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/birdmigrate"
	birdconf "github.com/floreabogdan/birdy/internal/render"
)

// diffContextLines is how much unchanged context a migration diff shows around
// each rewrite.
const diffContextLines = 3

// cmdConfigMigrate shows the BIRD 3.3.x syntax migration of a config. It is the
// only path that migrates: reading, checking and every other subcommand leave
// the syntax as written. No config file, database or socket is touched.
func cmdConfigMigrate(args []string) error {
	flags, err := parseConfigTargetFlags("config migrate", args)
	if err != nil {
		return fmt.Errorf("config migrate: %w", err)
	}
	return runConfigMigrate(context.Background(), flags, os.Stdout)
}

// runConfigMigrate builds the migration candidate and reports it: the rewrites
// it applied, the ones it refused, one diff per changed source file and the
// `bird -p` verdict on the candidate. The candidate counts as migrated only once
// a matching checker accepted it, so a skipped check stays an error.
func runConfigMigrate(ctx context.Context, flags configTargetFlags, out io.Writer) error {
	parsed := birdcfg.ParseConfigTree(flags.Target.Root, flags.Target.Entry)
	if len(parsed.Diagnostics) != 0 {
		writeDiagnostics(out, parsed.Diagnostics)
		return fmt.Errorf("config migrate: the config has %d diagnostic%s, nothing was migrated",
			len(parsed.Diagnostics), pluralSuffix(len(parsed.Diagnostics)))
	}
	result, err := birdmigrate.Migrate(parsed, flags.Target.Root)
	if err != nil {
		return fmt.Errorf("config migrate: %w", err)
	}
	candidate := result.FileSet.Parse()
	if len(candidate.Diagnostics) != 0 {
		writeDiagnostics(out, candidate.Diagnostics)
		return fmt.Errorf("config migrate: the candidate has %d diagnostic%s and is not a valid config",
			len(candidate.Diagnostics), pluralSuffix(len(candidate.Diagnostics)))
	}

	writeMigrationReport(out, result)
	verdict := checkConfigCandidate(ctx, flags.Binary, candidate.Logical)
	writeCheckVerdict(out, verdict)
	switch {
	case verdict.Skipped != "":
		return fmt.Errorf("config migrate: the candidate is unverified, bird -p did not run: %s", verdict.Skipped)
	case verdict.Failed():
		return fmt.Errorf("config migrate: bird -p rejected the candidate with %d error%s",
			len(verdict.Errors), pluralSuffix(len(verdict.Errors)))
	}
	return nil
}

// writeMigrationReport prints the applied and refused rewrites and one unified
// diff per changed file. Each diff is headed by the path the parser read, so a
// change is attributed to its real source file instead of one concatenated
// config. A file whose secrets cannot be located keeps its rewrites in the report
// above and loses only its diff.
func writeMigrationReport(out io.Writer, result *birdmigrate.Result) {
	fmt.Fprintf(out, "migrate: %d change%s, %d left unchanged\n",
		len(result.Report.Changes), pluralSuffix(len(result.Report.Changes)), len(result.Report.Diagnostics))
	for _, change := range result.Report.Changes {
		fmt.Fprintf(out, "change: %s: %s\n", change.Span.String(), change.Summary)
	}
	for _, diagnostic := range result.Report.Diagnostics {
		fmt.Fprintf(out, "left unchanged: %s: %s\n", diagnostic.Span.String(), diagnostic.Message)
	}
	for _, file := range result.FileSet.Files {
		if !file.Changed() {
			continue
		}
		if err := writeFileDiff(out, file); err != nil {
			fmt.Fprintf(out, "\ndiff: %s withheld: %v\n", file.SourcePath, err)
		}
	}
}

// writeFileDiff prints one changed file as a unified diff. Secrets are masked on
// both sides before the diff is built, so an unchanged secret does not show up as
// a change and no line of the candidate carries a live secret to stdout.
func writeFileDiff(out io.Writer, file birdcfg.FileSetFile) error {
	source, err := maskConfigSecrets(file.Source)
	if err != nil {
		return err
	}
	content, err := maskConfigSecrets(file.Content)
	if err != nil {
		return err
	}
	hunks := birdconf.Diff(source, content, diffContextLines)
	if len(hunks) == 0 {
		return nil
	}
	fmt.Fprintf(out, "\n--- %s\n", file.SourcePath)
	fmt.Fprintf(out, "+++ %s (migrated)\n", file.SourcePath)
	for _, hunk := range hunks {
		fmt.Fprintln(out, hunk.Header())
		for _, line := range hunk.Lines {
			fmt.Fprintf(out, "%c%s\n", line.Op, line.Text)
		}
	}
	return nil
}
