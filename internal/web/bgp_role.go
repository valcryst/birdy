package web

import (
	"strconv"
	"strings"
)

// bgpSessionRoleLabel returns the iBGP/eBGP role BIRD reported for a live BGP
// session. It prefers BIRD's explicit Session line over the local/remote AS pair,
// and returns no label when neither source is complete. A peer's name never
// contributes.
func bgpSessionRoleLabel(sessionType, neighborAS, localAS string) (label, note string) {
	switch explicitBGPRole(sessionType) {
	case "internal":
		return "iBGP", "BIRD reports this session as internal."
	case "external":
		return "eBGP", "BIRD reports this session as external."
	}
	neighbor, neighborValid := parseObservedASN(neighborAS)
	local, localValid := parseObservedASN(localAS)
	if !neighborValid || !localValid {
		return "", "BIRD reported no session type and no complete local/remote AS pair for this session."
	}
	if neighbor == local {
		return "iBGP", "BIRD reports the same local and remote AS number; the session is internal."
	}
	return "eBGP", "BIRD reports different local and remote AS numbers; the session is external."
}

// explicitBGPRole reads BIRD's Session line, whose first word is internal or
// external followed by optional flags such as multihop and AS4.
func explicitBGPRole(sessionType string) string {
	fields := strings.Fields(strings.ToLower(sessionType))
	if len(fields) == 0 {
		return ""
	}
	if fields[0] == "internal" || fields[0] == "external" {
		return fields[0]
	}
	return ""
}

// parseObservedASN accepts the decimal 32-bit AS number BIRD prints. Zero is not
// a usable peer AS, and anything else (a name, a dotted form) is no observation.
func parseObservedASN(raw string) (uint32, bool) {
	asn, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if err != nil || asn == 0 {
		return 0, false
	}
	return uint32(asn), true
}
