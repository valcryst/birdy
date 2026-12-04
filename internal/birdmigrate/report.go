package birdmigrate

import (
	"cmp"
	"slices"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// Rule names one syntax rewrite a migration can apply, so a caller groups changes
// without reading their summaries.
type Rule string

const (
	RuleFunctionResult  Rule = "function-bool-result"
	RuleCaseBraces      Rule = "case-arm-braces"
	RuleAuthentication  Rule = "authentication-md5"
	RuleAttributeRename Rule = "bgp-otc"
	RuleChannelSplit    Rule = "address-family-split"
)

type Change struct {
	Rule    Rule
	Span    birdcfg.Span
	Summary string
}

// A migration diagnostic is not a parse diagnostic: the config parsed fine, the
// rewrite was refused.
type Diagnostic struct {
	Span    birdcfg.Span
	Message string
}

func (d Diagnostic) String() string {
	return d.Span.String() + ": " + d.Message
}

// Report lists what a migration changed and what it deliberately did not. Both
// lists are ordered by file and offset, so two runs on the same config report the
// same order.
type Report struct {
	Changes     []Change
	Diagnostics []Diagnostic
}

func (r *Report) addChange(rule Rule, span birdcfg.Span, summary string) {
	r.Changes = append(r.Changes, Change{Rule: rule, Span: span, Summary: summary})
}

func (r *Report) addDiagnostic(span birdcfg.Span, message string) {
	r.Diagnostics = append(r.Diagnostics, Diagnostic{Span: span, Message: message})
}

func (r Report) sorted() Report {
	changes := slices.Clone(r.Changes)
	slices.SortStableFunc(changes, func(a, b Change) int {
		return compareSpans(a.Span, b.Span)
	})
	diagnostics := slices.Clone(r.Diagnostics)
	slices.SortStableFunc(diagnostics, func(a, b Diagnostic) int {
		return compareSpans(a.Span, b.Span)
	})
	return Report{Changes: changes, Diagnostics: diagnostics}
}

func compareSpans(a, b birdcfg.Span) int {
	if got := cmp.Compare(a.File, b.File); got != 0 {
		return got
	}
	if got := cmp.Compare(a.Start.Offset, b.Start.Offset); got != 0 {
		return got
	}
	return cmp.Compare(a.End.Offset, b.End.Offset)
}
