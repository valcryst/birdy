package web

import (
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

const remoteASRangeProblem = "Enter a remote AS number between 1 and 4294967295."

// adaptivePeerRemoteASValue fills the edit field and reports whether it may be
// written. Only a number in the peer's own simple neighbor statement is rewritable:
// a symbol is a reference to a define, and an inherited AS lives in the template.
func adaptivePeerRemoteASValue(v *adaptivePeerFormView, value configmap.ModelValue, staged *int64, unsupported []configmap.UnsupportedConstruct) bool {
	switch {
	case value.Origin == configmap.OriginUnsupported:
		v.RemoteASOrigin = "The remote AS is one birdy cannot rewrite: " + value.Reason
		return false
	case value.Origin == configmap.OriginInherited:
		v.RemoteASOrigin = "Comes from template " + value.InheritedFrom + " (" + value.Span.String() +
			"), so it cannot be changed here."
		return false
	case value.Origin != configmap.OriginLocal:
		v.RemoteASOrigin = "The peer block states no remote AS of its own."
		return false
	}
	if i := slices.IndexFunc(unsupported, isLocalNeighborConstruct); i >= 0 {
		v.RemoteASOrigin = "The neighbor statement is one birdy cannot rewrite: " + unsupported[i].Reason
		return false
	}
	v.RemoteAS = value.Value
	v.RemoteASOrigin = "Stated in this peer block (" + value.Span.String() + "). The same number or an empty field changes nothing. " +
		"A change to or from the local AS turns the session into iBGP or eBGP, which BIRD checks when the draft is applied."
	if staged != nil {
		v.RemoteAS = strconv.FormatInt(*staged, 10)
		v.RemoteASOrigin = "Staged in the pending draft; the same number or an empty field keeps it."
	}
	return true
}

func isLocalNeighborConstruct(construct configmap.UnsupportedConstruct) bool {
	return construct.Keyword == "neighbor" && construct.Origin == configmap.OriginLocal
}

// adaptiveRemoteASDraft yields no change for an empty field or the number shown. The
// bound is BIRD's 32-bit field, as on the create page.
func adaptiveRemoteASDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, ""
	}
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || value < 1 || value > 4294967295 {
		return nil, remoteASRangeProblem
	}
	if current, err := strconv.ParseInt(shown, 10, 64); err == nil && current == value {
		return nil, ""
	}
	return &value, ""
}
