package web

import (
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// structureCategories is the inventory of what birdy's model cannot carry, one
// entry per rubric and kind.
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
	// Rubric is the page the kind belongs to; one construct kind can span
	// rubrics, so a protocol kind is split per rubric.
	Rubric   string
	Label    string
	Subtypes []structureSubtype
	Findings []unmodeledStructure
}

type structureSubtype struct {
	Label string
	Count int
}

func (s unmodeledStructure) Label() string {
	if s.Name == "" {
		return s.Type
	}
	return s.Type + " " + s.Name
}

type rubricKey struct{ rubric, label string }

// groupStructures keeps rubrics in their fixed order; within one the biggest
// kind leads and equal sizes fall back to the label, so the inventory does not
// reshuffle between renders.
func groupStructures(findings []unmodeledStructure) structureCategories {
	byKey := make(map[rubricKey]int, len(findings))
	categories := make(structureCategories, 0, len(findings))
	for _, finding := range findings {
		rubric := finding.Rubric
		if rubric == "" {
			rubric = structureRubric(finding)
		}
		key := rubricKey{rubric: rubric, label: finding.Category}
		at, ok := byKey[key]
		if !ok {
			at = len(categories)
			byKey[key] = at
			categories = append(categories, structureCategory{Rubric: key.rubric, Label: key.label})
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
		if order := slices.Index(structureRubricOrder, a.Rubric) - slices.Index(structureRubricOrder, b.Rubric); order != 0 {
			return order
		}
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
