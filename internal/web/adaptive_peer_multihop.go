package web

import (
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const multihopRangeProblem = "A multihop value must be a whole number between 1 and 255."

// Blank and the displayed text yield no change on edit: a hex hop count shown as 0x2
// must survive an untouched save.
func adaptiveMultihopDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed != "" && typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	return adaptiveMultihopOverride(shown, typed)
}

// adaptiveMultihopOverride validates before it compares: the typed text must be
// decimal digits in BIRD's range even when it spells the shown value, and a value
// equal to the shown one changes nothing, so an inherited number never becomes a
// local statement.
func adaptiveMultihopOverride(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, ""
	}
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || value < 1 || value > 255 {
		return nil, multihopRangeProblem
	}
	if current, ok := parseHopCount(shown); ok && current == value {
		return nil, ""
	}
	return &value, ""
}

// The model keeps the source text, so a hex hop count is compared by value rather
// than by spelling.
func parseHopCount(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if value, err := strconv.ParseInt(text, 10, 64); err == nil {
		return value, true
	}
	if len(text) > 2 && text[0] == '0' && (text[1] == 'x' || text[1] == 'X') {
		if value, err := strconv.ParseInt(text[2:], 16, 64); err == nil {
			return value, true
		}
	}
	return 0, false
}

// Birdy rewrites only the numeric statement. Direct and the other unsupported shapes
// set the same hop count field, so the input stays read-only even when the model
// projects no number; a staged value must not suggest otherwise.
func adaptivePeerMultihopValue(v *adaptivePeerFormView, value configmap.ModelValue, staged *int64, unsupported []configmap.UnsupportedConstruct) bool {
	if construct, found := adaptiveUnsupportedMultihop(unsupported, value.Origin == configmap.OriginLocal); found {
		v.MultihopOrigin = adaptiveMultihopRefusal(construct)
		return false
	}
	if staged != nil {
		v.Multihop = strconv.FormatInt(*staged, 10)
		v.MultihopOrigin = "Staged in the pending draft; the same number or an empty field changes nothing."
		return true
	}
	switch value.Origin {
	case configmap.OriginLocal:
		v.Multihop = value.Value
		v.MultihopOrigin = "Stated in this peer block (" + value.Span.String() + "). An empty field keeps it."
	case configmap.OriginInherited:
		v.Multihop = value.Value
		v.MultihopOrigin = "Comes from template " + value.InheritedFrom + " (" + value.Span.String() +
			"); a number typed here overrides it, an empty field keeps the inherited value."
	default:
		v.MultihopOrigin = "The block states no multihop of its own; a number typed here adds one."
	}
	return true
}

// adaptiveNewPeerMultihop stages a hop count for a new block only where the template
// leaves its statement unambiguous. Anything else would sit beside a statement birdy
// cannot read, and BIRD folds direct and multihop into one field. An empty field never
// overrides.
func adaptiveNewPeerMultihop(v *adaptivePeerNewView) *int64 {
	if v.Multihop == "" {
		return nil
	}
	// ParseInt takes a sign, but a new block should spell the number plainly.
	if strings.HasPrefix(v.Multihop, "+") {
		v.Errs["multihop"] = multihopRangeProblem
		return nil
	}
	matches := adaptiveNewPeerTemplates(v)
	if len(matches) == 0 {
		return nil
	}
	// The writer refuses a duplicated template; no single projection is picked here,
	// so only the number itself is checked.
	if len(matches) > 1 {
		value, problem := adaptiveMultihopOverride("", v.Multihop)
		if problem != "" {
			v.Errs["multihop"] = problem
		}
		return value
	}
	template := matches[0]
	if template.InheritanceProblem != "" {
		v.Errs["multihop"] = "The template's inheritance is not resolved (" + template.InheritanceProblem +
			"), so birdy cannot tell what a hop count here would override."
		return nil
	}
	if construct, found := adaptiveUnsupportedMultihop(template.Unsupported, false); found {
		v.Errs["multihop"] = adaptiveMultihopRefusal(construct)
		return nil
	}
	// BIRD accepts an include inside the block, and the included file may state direct
	// or multihop after the statements birdy read.
	if slices.ContainsFunc(template.Unsupported, isIncludeConstruct) {
		v.Errs["multihop"] = "The template includes another file, which may state direct or multihop, so birdy cannot tell what a hop count here would override."
		return nil
	}
	value, problem := adaptiveMultihopOverride(template.Multihop.Value, v.Multihop)
	if problem != "" {
		v.Errs["multihop"] = problem
	}
	return value
}

// adaptiveNewPeerTemplates are the projected template blocks of the selected name;
// more than one means the writer refuses the draft and no projection is picked here.
func adaptiveNewPeerTemplates(v *adaptivePeerNewView) []configmap.BGPSession {
	var matches []configmap.BGPSession
	for _, template := range v.templateSessions {
		if template.Name == v.Template {
			matches = append(matches, template)
		}
	}
	return matches
}

func isIncludeConstruct(construct configmap.UnsupportedConstruct) bool {
	return construct.Keyword == "include"
}

func adaptiveMultihopRefusal(construct configmap.UnsupportedConstruct) string {
	if construct.Keyword == "direct" {
		return "The session is direct; birdy does not rewrite that statement, so the hop count stays read-only."
	}
	return "The multihop statement is one birdy cannot rewrite: " + construct.Reason
}

// BIRD folds direct and multihop into one hop count field. A template's statement
// stops mattering once the peer states its own value.
func adaptiveUnsupportedMultihop(constructs []configmap.UnsupportedConstruct, valueIsLocal bool) (configmap.UnsupportedConstruct, bool) {
	for _, construct := range constructs {
		if valueIsLocal && construct.Origin != configmap.OriginLocal {
			continue
		}
		if construct.Keyword == "multihop" || construct.Keyword == "direct" {
			return construct, true
		}
	}
	return configmap.UnsupportedConstruct{}, false
}
