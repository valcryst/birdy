package web

import (
	"net/netip"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptivePeerSourceAddressValue fills the edit field and reports whether it may be
// written. "source address" and "local IP" set one BIRD field; the updater edits the
// statement that exists, so both spellings are shown the same way.
func adaptivePeerSourceAddressValue(v *adaptivePeerFormView, value configmap.ModelValue, staged *string) bool {
	switch value.Origin {
	case configmap.OriginUnsupported:
		v.SourceAddressOrigin = "The source address is one birdy cannot rewrite: " + value.Reason
		return false
	case configmap.OriginLocal:
		v.SourceAddress = value.Value
		v.SourceAddressOrigin = "Stated in this peer block (" + value.Span.String() + "). An empty field keeps it."
	case configmap.OriginInherited:
		v.SourceAddress = value.Value
		v.SourceAddressOrigin = "Comes from template " + value.InheritedFrom + " (" + value.Span.String() +
			"); an address typed here overrides it, an empty field keeps the inherited value."
	default:
		v.SourceAddressOrigin = "The block states no source address of its own; an address typed here adds one."
	}
	if staged != nil {
		v.SourceAddress = *staged
		v.SourceAddressOrigin = "Staged in the pending draft; the same address or an empty field keeps it."
	}
	return true
}

// adaptiveSourceAddressDraft compares parsed addresses, so a different spelling of
// the address in the file is no override.
func adaptiveSourceAddressDraft(shown, typed string) (*string, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, ""
	}
	address, err := netip.ParseAddr(typed)
	if err != nil {
		return nil, "A source address must be a single IPv4 or IPv6 address."
	}
	if current, err := netip.ParseAddr(shown); err == nil && current == address {
		return nil, ""
	}
	return &typed, ""
}
