package web

import (
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// Blank and the shown value yield no change: saving an inherited number must not turn
// it into a local statement, and saving a local one must not drop it. A changed value
// must be decimal digits in BIRD's range.
func adaptiveMultihopDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" || typed == strings.TrimSpace(shown) {
		return nil, ""
	}
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || value < 1 || value > 255 {
		return nil, "A multihop value must be a whole number between 1 and 255."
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

func adaptiveMultihopRefusal(construct configmap.UnsupportedConstruct) string {
	if words := strings.Fields(construct.Text); len(words) != 0 && words[0] == "direct" {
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
		words := strings.Fields(construct.Text)
		if len(words) != 0 && (words[0] == "multihop" || words[0] == "direct") {
			return construct, true
		}
	}
	return configmap.UnsupportedConstruct{}, false
}

// A resolved or stale draft stages nothing an apply would write.
func adaptiveStagedMultihop(staged map[string]configmap.PeerDraft, status adaptiveDraftStatus, name string) *int64 {
	if !status.Pending || status.Stale {
		return nil
	}
	return staged[name].Multihop
}
