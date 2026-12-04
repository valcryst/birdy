package web

import (
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// structureCategories is the inventory of what birdy's model cannot carry, one
// entry per construct kind. Grouping keeps the card to a line per kind while the
// modal still names every construct.
type structureCategories []structureCategory

// Total is the number of constructs, not of kinds.
func (c structureCategories) Total() int {
	total := 0
	for _, category := range c {
		total += len(category.Findings)
	}
	return total
}

type structureCategory struct {
	// Label is the kind the row names: protocol, function, scan time.
	Label string
	// Subtypes counts the kind's own spellings, so a protocol row reads
	// "3 kernel, 1 device" instead of listing every protocol.
	Subtypes []structureSubtype
	// Findings are the constructs the modal unfolds, each with its own code.
	Findings []unmodeledStructure
}

type structureSubtype struct {
	Label string
	Count int
}

// Label names one finding the way the modal lists it, for example
// `function is_v4_rpki_invalid`.
func (s unmodeledStructure) Label() string {
	if s.Name == "" {
		return s.Type
	}
	return s.Type + " " + s.Name
}

// groupStructures collects findings by kind. The biggest kind leads, so the
// largest gap in the model is the first row; equal sizes fall back to the label
// because the inventory must not reshuffle between renders.
func groupStructures(findings []unmodeledStructure) structureCategories {
	byLabel := make(map[string]int, len(findings))
	categories := make(structureCategories, 0, len(findings))
	for _, finding := range findings {
		at, ok := byLabel[finding.Category]
		if !ok {
			at = len(categories)
			byLabel[finding.Category] = at
			categories = append(categories, structureCategory{Label: finding.Category})
		}
		category := &categories[at]
		category.Findings = append(category.Findings, finding)
		if finding.Subtype != "" {
			category.addSubtype(finding.Subtype)
		}
	}
	for i := range categories {
		categories[i].sortSubtypes()
	}
	slices.SortStableFunc(categories, func(a, b structureCategory) int {
		if len(a.Findings) != len(b.Findings) {
			return len(b.Findings) - len(a.Findings)
		}
		return strings.Compare(a.Label, b.Label)
	})
	return categories
}

func (c *structureCategory) addSubtype(label string) {
	for i := range c.Subtypes {
		if c.Subtypes[i].Label == label {
			c.Subtypes[i].Count++
			return
		}
	}
	c.Subtypes = append(c.Subtypes, structureSubtype{Label: label, Count: 1})
}

func (c *structureCategory) sortSubtypes() {
	slices.SortFunc(c.Subtypes, func(a, b structureSubtype) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Label, b.Label)
	})
}

// maskedStructureCode returns the construct exactly as the source file carries
// it, with the session secrets replaced, because the modal quotes it. A construct
// that cannot be masked keeps no code: the extent of a secret is unknown then, so
// no byte of it may reach the page.
func maskedStructureCode(source string, span birdcfg.Span) string {
	if span.Start.Offset < 0 || span.End.Offset > len(source) || span.End.Offset < span.Start.Offset {
		return ""
	}
	code, err := birdcfg.MaskConfigSecrets(source[span.Start.Offset:span.End.Offset])
	if err != nil {
		return ""
	}
	return code
}
