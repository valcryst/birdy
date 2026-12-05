package render

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/store"
)

// The single-rule lines a policy body is built from. Both renderers use them: a
// Native policy names the symbols birdy generates (BOGONS_V4, rpki4, BOGON_ASNS),
// a structured one names the symbols the operator's own config declares. The rule
// text lives here once, so the two cannot drift apart in wording or semantics.

func writeBogonPrefixVeto(b *strings.Builder, set string) {
	fmt.Fprintf(b, "\tif net ~ %s then reject \"bogon prefix\";\n", set)
}

func writeROARejectVeto(b *strings.Builder, fam family) {
	fmt.Fprintf(b, "\tif roa_check(%s, net, bgp_path.last) = ROA_INVALID then reject \"RPKI invalid\";\n", fam.roaTable)
}

// writeROALogTag writes the log-only form of route-origin validation: an invalid
// route keeps flowing, carrying a community its operator can count before
// deciding to drop it. It stamps without removing the copy a route already
// carries, so a caller that must not accept a peer's copy deletes it first.
func writeROALogTag(b *strings.Builder, fam family, attr, expr string) {
	b.WriteString("\t# log only: invalid routes are tagged, not dropped\n")
	fmt.Fprintf(b, "\tif roa_check(%s, net, bgp_path.last) = ROA_INVALID then %s.add(%s);\n", fam.roaTable, attr, expr)
}

func writeOwnASNVeto(b *strings.Builder, localASN int64) {
	fmt.Fprintf(b, "\tif bgp_path ~ [%d] then reject \"our own ASN in AS path\";\n", localASN)
}

// writeDefaultRouteCheck writes the import rule for the default route. An empty
// mode leaves the route to the other policies in the chain.
func writeDefaultRouteCheck(b *strings.Builder, fam family, mode string) {
	switch mode {
	case store.DefaultReject:
		fmt.Fprintf(b, "\tif net = %s then reject \"default route not accepted\";\n", fam.anyRoute)
	case store.DefaultOnly:
		fmt.Fprintf(b, "\tif net != %s then reject;\t# only the default route is accepted\n", fam.anyRoute)
	case store.DefaultAccept:
		fmt.Fprintf(b, "\t# the default route is accepted like any other prefix\n")
	}
}

// writePrefixLengthBounds writes the import rule for a prefix-length window. The
// default route is shorter than any minimum, so a policy that accepts it must
// not then reject it on length; a policy that accepts only the default ignores
// the window entirely. A blackhole request is exempt.
func writePrefixLengthBounds(b *strings.Builder, fam family, mode string, minLen, maxLen int, blackhole bool) {
	if mode == store.DefaultOnly || (minLen <= 0 && maxLen <= 0) {
		return
	}
	if blackhole {
		b.WriteString("\t# a blackhole request is exempt from the prefix-length bounds\n")
		return
	}
	cond := prefixLengthCondition(minLen, maxLen)
	if mode == store.DefaultAccept {
		fmt.Fprintf(b, "\tif net != %s && (%s) then reject \"prefix length out of bounds\";\n", fam.anyRoute, cond)
		return
	}
	fmt.Fprintf(b, "\tif %s then reject \"prefix length out of bounds\";\n", cond)
}

func prefixLengthCondition(minLen, maxLen int) string {
	var conds []string
	if minLen > 0 {
		conds = append(conds, fmt.Sprintf("net.len < %d", minLen))
	}
	if maxLen > 0 {
		conds = append(conds, fmt.Sprintf("net.len > %d", maxLen))
	}
	return strings.Join(conds, " || ")
}

// writeOriginASVeto keeps a route only when its origin belongs to the expanded
// IRR AS-SET.
func writeOriginASVeto(b *strings.Builder, set string) {
	fmt.Fprintf(b, "\tif ! (bgp_path.last ~ %s) then reject;\t# origin AS not in %s\n", set, set)
}

func writeASPathLenVeto(b *strings.Builder, maxLen int) {
	fmt.Fprintf(b, "\tif bgp_path.len > %d then reject \"AS path too long\";\n", maxLen)
}

func writeLocalPref(b *strings.Builder, pref int64) {
	fmt.Fprintf(b, "\tbgp_local_pref = %d;\n", pref)
}

// writeReservedASVeto rejects a path any of whose AS numbers is a member of set,
// which is how a reserved or bogon AS range is kept out of the table.
func writeReservedASVeto(b *strings.Builder, set string) {
	fmt.Fprintf(b, "\tif bgp_path ~ %s then reject \"bogon ASN in AS path\";\n", set)
}
