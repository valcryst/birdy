package web

import (
	"strconv"
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdc"
	"github.com/valcryst/birdy-ng/internal/store"
)

// The widths a community's parts may take and the refusals a value outside them earns.
// Each message is one literal, so a sentence read in the UI greps back to its origin.
const (
	adaptiveBuilderStandardMax = 65535
	adaptiveBuilderLargeMax    = 4294967295

	adaptiveBuilderShapeProblem         = "A community is a tuple like (65000, 666) or a value like 65000:666."
	adaptiveBuilderStandardRangeProblem = "A standard community's parts are each 0..65535; " +
		"a 32-bit ASN needs a large community with three parts."
	adaptiveBuilderLargeRangeProblem = "A large community's parts are each 0..4294967295."
)

// adaptiveCommunityLine is one non-blank line of a community control, numbered so a
// refusal points at the line the operator wrote.
type adaptiveCommunityLine struct {
	Number int
	Text   string
}

func adaptiveCommunityLines(text string) []adaptiveCommunityLine {
	var lines []adaptiveCommunityLine
	number := 0
	for raw := range strings.Lines(text) {
		number++
		// The native textareas ignore a trailing # comment; the same entry goes
		// here, so an operator pastes one into the other unchanged.
		if cut := strings.IndexByte(raw, '#'); cut >= 0 {
			raw = raw[:cut]
		}
		if line := strings.TrimSpace(raw); line != "" {
			lines = append(lines, adaptiveCommunityLine{Number: number, Text: line})
		}
	}
	return lines
}

// adaptiveCommunityLiteral parses the tuple BIRD writes or the ASN:value form the
// native fields take. A name is not a literal and comes back as a problem, so a control
// that only takes a literal refuses it.
func adaptiveCommunityLiteral(text string) (store.Community, string) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "(") {
		return adaptiveCommunityTuple(text)
	}
	if !strings.Contains(text, ":") {
		return store.Community{}, adaptiveBuilderShapeProblem
	}
	value, set, problem := store.ParseMatchCommunity(text)
	if problem == "" && !set {
		problem = adaptiveBuilderShapeProblem
	}
	return value, problem
}

func adaptiveCommunityTuple(text string) (store.Community, string) {
	if !strings.HasSuffix(text, ")") {
		return store.Community{}, adaptiveBuilderShapeProblem
	}
	numbers, problem := adaptiveCommunityParts(strings.Split(text[1:len(text)-1], ","))
	if problem != "" {
		return store.Community{}, problem
	}
	switch len(numbers) {
	case 2:
		if !adaptiveCommunityWithin(numbers, adaptiveBuilderStandardMax) {
			return store.Community{}, adaptiveBuilderStandardRangeProblem
		}
		return store.Community{A: numbers[0], B: numbers[1]}, ""
	case 3:
		if !adaptiveCommunityWithin(numbers, adaptiveBuilderLargeMax) {
			return store.Community{}, adaptiveBuilderLargeRangeProblem
		}
		return store.Community{Large: true, A: numbers[0], B: numbers[1], C: numbers[2]}, ""
	}
	return store.Community{}, adaptiveBuilderShapeProblem
}

func adaptiveCommunityParts(parts []string) ([]int64, string) {
	numbers := make([]int64, len(parts))
	for at, part := range parts {
		number, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			return nil, "A community tuple holds whole numbers."
		}
		numbers[at] = number
	}
	return numbers, ""
}

func adaptiveCommunityWithin(numbers []int64, max int64) bool {
	for _, number := range numbers {
		if number < 0 || number > max {
			return false
		}
	}
	return true
}

// builderCommunityEntry reads one posted community. A name has to be one this request
// can resolve, because the rendered filter writes the symbol and BIRD resolves it where
// the filter stands.
func (v *adaptivePolicyBuilderView) builderCommunityEntry(text string) (*store.CommunityDef, string) {
	value, literalProblem := adaptiveCommunityLiteral(text)
	if literalProblem == "" {
		entry := store.CommunityDef{Large: value.Large, A: value.A, B: value.B, C: value.C}
		return &entry, ""
	}
	if !birdc.SymbolName(text) {
		return nil, literalProblem
	}
	definition, known := v.bindings.communities[text]
	if !known {
		return nil, "The config has no community named " + text +
			". Declare it under Definition, or enter a literal like 65000:666."
	}
	return &definition, ""
}

func (v *adaptivePolicyBuilderView) builderCommunity(field, text string) *store.CommunityDef {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	entry, problem := v.builderCommunityEntry(text)
	if problem != "" {
		v.builderProblem(field, problem)
		return nil
	}
	return entry
}

func (v *adaptivePolicyBuilderView) builderCommunityList(field, text string) []store.CommunityDef {
	var entries []store.CommunityDef
	for _, line := range adaptiveCommunityLines(text) {
		entry, problem := v.builderCommunityEntry(line.Text)
		if problem != "" {
			v.builderProblemLine(field, "Line "+strconv.Itoa(line.Number)+": "+problem)
			continue
		}
		entries = append(entries, *entry)
	}
	return entries
}
