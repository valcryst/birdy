package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/birdversion"
	birdconf "github.com/floreabogdan/birdy/internal/render"
)

// cmdConfigCheck runs `bird -p` of BIRD 3.3.x; it opens no database or control
// socket and writes no file.
func cmdConfigCheck(args []string) error {
	flags, err := parseConfigTargetFlags("config check", args)
	if err != nil {
		return fmt.Errorf("config check: %w", err)
	}
	return runConfigCheck(context.Background(), flags, os.Stdout)
}

// runConfigCheck hands `bird -p` the include-expanded text rather than the live
// includes, so BIRD sees only what birdy would write.
func runConfigCheck(ctx context.Context, flags configTargetFlags, out io.Writer) error {
	parsed := birdcfg.ParseConfigTree(flags.Target.Root, flags.Target.Entry)
	if len(parsed.Diagnostics) != 0 {
		writeDiagnostics(out, parsed.Diagnostics)
		fmt.Fprintln(out, "parse: failed")
		fmt.Fprintln(out, "check: skipped (the config has parse diagnostics)")
		return fmt.Errorf("config check: the config has %d diagnostic%s",
			len(parsed.Diagnostics), pluralSuffix(len(parsed.Diagnostics)))
	}
	fmt.Fprintf(out, "parse: ok, %d file%s parsed\n", len(parsed.Files), pluralSuffix(len(parsed.Files)))

	fileSet, err := birdcfg.BuildFileSet(parsed, flags.Target.Root, nil)
	if err != nil {
		return fmt.Errorf("config check: %w", err)
	}
	verdict := checkConfigCandidate(ctx, flags.Binary, fileSet.Parse().Logical)
	writeCheckVerdict(out, verdict)

	switch {
	case verdict.Skipped != "":
		return fmt.Errorf("config check: skipped (%s)", verdict.Skipped)
	case verdict.Failed():
		return fmt.Errorf("config check: bird -p reported %d error%s",
			len(verdict.Errors), pluralSuffix(len(verdict.Errors)))
	}
	return nil
}

// checkVerdict is one `bird -p` gate outcome; warnings alone do not fail it.
type checkVerdict struct {
	Errors   []string
	Warnings []string
	Skipped  string

	// Withheld is why bird's output cannot be shown: without the secrets to
	// remove, any line could quote a live one.
	Withheld string
}

func (v checkVerdict) Failed() bool { return len(v.Errors) != 0 }

// silentCheckVerdict is birdy's text for a silent `bird -p`, not a line BIRD
// printed.
const silentCheckVerdict = "Configuration OK"

// newCheckVerdict tells warnings from errors by the log class inside the line,
// because BIRD writes warnings through its log. A failed exit is never reported
// as a pass.
func newCheckVerdict(result birdconf.CheckResult) checkVerdict {
	if result.Skipped != "" {
		return checkVerdict{Skipped: result.Skipped}
	}
	lines := checkOutputLines(result.Output)
	if result.OK {
		return checkVerdict{Warnings: lines}
	}
	verdict := checkVerdict{}
	for _, line := range lines {
		if isBirdWarning(line) {
			verdict.Warnings = append(verdict.Warnings, line)
		} else {
			verdict.Errors = append(verdict.Errors, line)
		}
	}
	if len(verdict.Errors) == 0 {
		verdict.Errors = append(verdict.Errors, "bird -p failed without a message")
	}
	return verdict
}

// checkOutputLines drops blank lines and render.Check's silent-success
// placeholder.
func checkOutputLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" && line != silentCheckVerdict {
			lines = append(lines, line)
		}
	}
	return lines
}

// BIRD brackets the log class on a terminal and prefixes plain "warning:"
// elsewhere.
func isBirdWarning(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "<warn>") || strings.Contains(lower, "warning:")
}

// checkConfigCandidate checks the candidate byte for byte, because a redacted
// copy would answer whether a config birdy never writes parses. Bird can quote
// the token it rejected, so its output is masked before anyone reads it.
func checkConfigCandidate(ctx context.Context, birdBinary, logical string) checkVerdict {
	if err := birdversion.CheckBinary(ctx, birdBinary); err != nil {
		return checkVerdict{Skipped: err.Error()}
	}
	result := birdconf.Check(ctx, birdBinary, logical)
	if result.Skipped != "" {
		return newCheckVerdict(result)
	}
	masker, err := birdcfg.NewSecretMasker(logical)
	if err != nil {
		return withheldVerdict(result, err)
	}
	result.Output = masker.MaskText(result.Output)
	return newCheckVerdict(result)
}

// withheldVerdict keeps only the class of a check whose words are gone; a
// rejected config stays a failure.
func withheldVerdict(result birdconf.CheckResult, reason error) checkVerdict {
	verdict := checkVerdict{Withheld: reason.Error()}
	if !result.OK {
		verdict.Errors = []string{"bird -p rejected the config"}
	}
	return verdict
}

// writeCheckVerdict labels every line so a harness can tell errors, warnings
// and the verdict apart.
func writeCheckVerdict(out io.Writer, verdict checkVerdict) {
	for _, line := range verdict.Errors {
		fmt.Fprintln(out, "error: "+line)
	}
	for _, line := range verdict.Warnings {
		fmt.Fprintln(out, "warning: "+line)
	}
	if verdict.Withheld != "" {
		fmt.Fprintf(out, "note: bird output withheld: %s\n", verdict.Withheld)
	} else if len(verdict.Errors) != 0 || len(verdict.Warnings) != 0 {
		// BIRD counts lines of the expanded text, not of the file an operator opens.
		fmt.Fprintln(out, "note: bird -p reads the include-expanded config; its positions count that text")
	}
	switch {
	case verdict.Skipped != "":
		fmt.Fprintf(out, "check: skipped (%s)\n", verdict.Skipped)
	case verdict.Failed():
		fmt.Fprintf(out, "check: failed (%d error%s)\n", len(verdict.Errors), pluralSuffix(len(verdict.Errors)))
	default:
		fmt.Fprintln(out, "check: ok")
	}
}
