package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/birdversion"
	birdconf "github.com/floreabogdan/birdy/internal/render"
)

// cmdConfigCheck checks a config against BIRD 3.3.x with `bird -p`. It opens no
// database and no control socket, and writes no file.
func cmdConfigCheck(args []string) error {
	flags, err := parseConfigTargetFlags("config check", args)
	if err != nil {
		return fmt.Errorf("config check: %w", err)
	}
	return runConfigCheck(context.Background(), flags, os.Stdout)
}

// runConfigCheck parses the config, expands its includes in memory and asks
// `bird -p` of the target version on the result. The expanded config exists in
// memory and in the checker's private temp file only: BIRD reads no live include
// and never sees anything but the candidate birdy would write.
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

// checkVerdict is the result of the `bird -p` gate split into what BIRD
// rejected, what it warned about, why the gate did not run and why its own words
// are missing. Warnings alone are not a failure.
type checkVerdict struct {
	Errors   []string
	Warnings []string
	Skipped  string

	// Withheld names the reason bird's output is not shown. Without the secrets
	// to remove, any line bird printed could quote a live one.
	Withheld string
}

// Failed reports whether BIRD rejected the config.
func (v checkVerdict) Failed() bool { return len(v.Errors) != 0 }

// silentCheckVerdict is what render.Check reports when bird -p printed nothing:
// a verdict from birdy, not a line BIRD printed.
const silentCheckVerdict = "Configuration OK"

// newCheckVerdict sorts one `bird -p` result into errors and warnings. BIRD
// writes warnings through its log, so the class inside the line is the only
// thing that tells them apart. A rejected config always comes back with at
// least one error, so a non-zero exit cannot be reported as a pass.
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

// checkOutputLines returns what BIRD printed, without blank lines and without
// the placeholder render.Check uses for a silent success.
func checkOutputLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" && line != silentCheckVerdict {
			lines = append(lines, line)
		}
	}
	return lines
}

// isBirdWarning reports whether a `bird -p` line is a warning. BIRD brackets
// the log class in terminal output and prefixes plain warnings with "warning:".
func isBirdWarning(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "<warn>") || strings.Contains(lower, "warning:")
}

// checkConfigCandidate runs `bird -p` of the required BIRD 3.3.x on the logical
// candidate byte for byte. Checking a redacted copy would answer the wrong
// question: whether a config birdy never writes parses. Bird can quote the token
// it rejected, so its output is masked before anyone reads it.
func checkConfigCandidate(ctx context.Context, birdBinary, logical string) checkVerdict {
	if err := birdversion.CheckBinary(ctx, birdBinary); err != nil {
		return checkVerdict{Skipped: err.Error()}
	}
	result := birdconf.Check(ctx, birdBinary, logical)
	if result.Skipped != "" {
		return newCheckVerdict(result)
	}
	masked, err := maskCheckOutput(logical, result.Output)
	if err != nil {
		return withheldVerdict(result, err)
	}
	result.Output = masked
	return newCheckVerdict(result)
}

// withheldVerdict reports a check whose output cannot be shown. The class of the
// result is all that is left once bird's words are gone, and a rejected config
// stays a failure.
func withheldVerdict(result birdconf.CheckResult, reason error) checkVerdict {
	verdict := checkVerdict{Withheld: reason.Error()}
	if !result.OK {
		verdict.Errors = []string{"bird -p rejected the config"}
	}
	return verdict
}

// configSecret is one session secret of a config: the literal's value and the
// byte range it occupies, quotes included.
type configSecret struct {
	Value string
	Start int
	End   int
}

// configSecrets collects the session secrets of a config. BIRD 3.3 reads one
// from `password` in a BGP session and from `secret` in a TCP-AO key. The scan
// runs on tokens, so the same words in a comment, in a description or as the
// value of another option are not secrets.
//
// An error means the text does not lex. An unterminated literal leaves the extent
// of a secret unknown, and a caller must then print nothing derived from the
// config.
func configSecrets(cfg string) ([]configSecret, error) {
	tokens, diagnostics := birdcfg.LexConfigText("bird.conf", cfg)
	if len(diagnostics) != 0 {
		return nil, fmt.Errorf("%d lexical problem%s, first at %s",
			len(diagnostics), pluralSuffix(len(diagnostics)), diagnostics[0].String())
	}
	var secrets []configSecret
	carriesSecret := false
	for _, token := range tokens {
		if token.Kind == birdcfg.TokenString {
			if carriesSecret && token.Text != `""` {
				secrets = append(secrets, configSecret{
					Value: strings.TrimSuffix(strings.TrimPrefix(token.Text, `"`), `"`),
					Start: token.Span.Start.Offset,
					End:   token.Span.End.Offset,
				})
			}
			carriesSecret = false
			continue
		}
		carriesSecret = token.Text == "password" || token.Text == "secret"
	}
	return secrets, nil
}

// maskConfigSecrets returns cfg with every session secret replaced by
// MaskedPassword. It rewrites the literals at the spans the lexer found instead
// of replacing their values as text: a short secret such as "as" would otherwise
// mangle every unrelated line of a diff.
func maskConfigSecrets(cfg string) (string, error) {
	secrets, err := configSecrets(cfg)
	if err != nil {
		return "", err
	}
	var masked strings.Builder
	masked.Grow(len(cfg))
	last := 0
	for _, secret := range secrets {
		masked.WriteString(cfg[last:secret.Start])
		masked.WriteString(`"` + birdconf.MaskedPassword + `"`)
		last = secret.End
	}
	masked.WriteString(cfg[last:])
	return masked.String(), nil
}

// maskCheckOutput removes every session secret of cfg from bird's own output.
// That text carries no token boundaries, so the values themselves are replaced.
// The longest goes first, so a secret that contains another one is removed in one
// piece instead of leaving its tail behind.
func maskCheckOutput(cfg, output string) (string, error) {
	secrets, err := configSecrets(cfg)
	if err != nil {
		return "", err
	}
	values := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		values = append(values, secret.Value)
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, value := range values {
		output = strings.ReplaceAll(output, value, birdconf.MaskedPassword)
	}
	return output, nil
}

// writeCheckVerdict prints the errors, the warnings and the verdict, each on its
// own labelled line so a harness can tell the three apart.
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
		// BIRD read the include-expanded text, so its positions name lines of that
		// text, not lines of the file an operator opens.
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
