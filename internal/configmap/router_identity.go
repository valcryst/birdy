package configmap

import (
	"net/netip"
	"strconv"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// RouterIdentity is the router-wide identity a config proves: the one router id
// and the one local AS its BGP sessions use. A zero field with a Reason means
// the config names no single value, so a caller shows the reason instead of a
// guess.
type RouterIdentity struct {
	RouterID       string
	RouterIDReason string
	LocalASN       int64
	LocalASNReason string
}

// Reasons are one literal each so the hint a page shows greps back to its origin.
const (
	reasonIdentityNoConfig          = "the config has no parsed files"
	reasonIdentityRouterIDMissing   = "the config states no router id"
	reasonIdentityRouterIDMultiple  = "the config states more than one router id"
	reasonIdentityRouterIDInvalid   = "the config's router id is not one IPv4 address or 32-bit number"
	reasonIdentityLocalASMissing    = "no BGP session uses a local AS"
	reasonIdentityLocalASMultiple   = "the BGP sessions use more than one local AS"
	reasonIdentityLocalASUnresolved = "a BGP session's local AS is not a plain number or a define with one"
)

const (
	minIdentityLocalASN = 1
	maxIdentityLocalASN = 1<<32 - 1
)

// ReadRouterIdentity returns the identity the config states. The local AS is
// read from the `local as` statements the BGP sessions use, resolved through a
// define only when its value is a plain number; a symbol's name carries no
// meaning. No value is returned when the statements disagree or any session's
// local AS stays unresolved.
func ReadRouterIdentity(parsed *birdcfg.ParsedConfig) RouterIdentity {
	if parsed == nil || len(parsed.Files) == 0 {
		return RouterIdentity{
			RouterIDReason: reasonIdentityNoConfig,
			LocalASNReason: reasonIdentityNoConfig,
		}
	}
	identity := RouterIdentity{}
	identity.RouterID, identity.RouterIDReason = readIdentityRouterID(parsed)
	identity.LocalASN, identity.LocalASNReason = readIdentityLocalASN(parsed)
	return identity
}

func readIdentityRouterID(parsed *birdcfg.ParsedConfig) (string, string) {
	count := 0
	value := ""
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeRouterID {
				continue
			}
			count++
			tokens := statementTokens(node)
			if len(tokens) == 3 {
				value = tokens[2].Text
			}
		}
	}
	switch {
	case count == 0:
		return "", reasonIdentityRouterIDMissing
	case count > 1:
		return "", reasonIdentityRouterIDMultiple
	}
	if !validIdentityRouterID(value) {
		return "", reasonIdentityRouterIDInvalid
	}
	return value, ""
}

// validIdentityRouterID covers both forms BIRD's idval accepts as a literal.
func validIdentityRouterID(value string) bool {
	if addr, err := netip.ParseAddr(value); err == nil && addr.Is4() {
		return true
	}
	_, err := strconv.ParseUint(value, 10, 32)
	return err == nil
}

func readIdentityLocalASN(parsed *birdcfg.ParsedConfig) (int64, string) {
	defines := collectIdentityDefines(parsed)
	templates := collectIdentityTemplates(parsed)
	values := make(map[int64]struct{}, 1)
	sessions := 0
	unresolved := false
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			if !isIdentityBGPProtocol(node) {
				continue
			}
			sessions++
			as, ok := effectiveIdentityLocalAS(node, templates, defines)
			if !ok {
				unresolved = true
				continue
			}
			values[as] = struct{}{}
		}
	}
	switch {
	case sessions == 0:
		return 0, reasonIdentityLocalASMissing
	case unresolved:
		return 0, reasonIdentityLocalASUnresolved
	case len(values) > 1:
		return 0, reasonIdentityLocalASMultiple
	}
	for as := range values {
		return as, ""
	}
	return 0, reasonIdentityLocalASMissing
}

func isIdentityBGPProtocol(node *birdcfg.Node) bool {
	if node == nil || node.Kind != birdcfg.NodeProtocol {
		return false
	}
	words := statementWords(node)
	return len(words) >= 2 && words[1] == "bgp"
}

// identityDefine is a define's value when it is one AS number. usable is false
// for a malformed, duplicated or non-numeric definition, which a `local as`
// symbol must not resolve through.
type identityDefine struct {
	number int64
	usable bool
}

func collectIdentityDefines(parsed *birdcfg.ParsedConfig) map[string]identityDefine {
	defines := make(map[string]identityDefine)
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeDefine {
				continue
			}
			name, value, ok := defineValue(node)
			if !ok {
				continue
			}
			if _, seen := defines[name]; seen {
				defines[name] = identityDefine{}
				continue
			}
			number, usable := identityDefineNumber(value)
			defines[name] = identityDefine{number: number, usable: usable}
		}
	}
	return defines
}

func identityDefineNumber(tokens []birdcfg.Token) (int64, bool) {
	if len(tokens) != 1 || tokens[0].Kind != birdcfg.TokenNumber {
		return 0, false
	}
	return parseIdentityLocalASN(tokens[0].Text)
}

func collectIdentityTemplates(parsed *birdcfg.ParsedConfig) map[string][]*birdcfg.Node {
	templates := make(map[string][]*birdcfg.Node)
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			if node.Kind != birdcfg.NodeTemplate {
				continue
			}
			name, _, ok := bgpIdentity(node, true)
			if !ok {
				continue
			}
			templates[name] = append(templates[name], node)
		}
	}
	return templates
}

// effectiveIdentityLocalAS is the AS one protocol bgp uses: its own statement,
// else the one template it declares from. The template lookup follows the same
// simple inheritance the projection supports; a chain, a missing or duplicated
// template, an include or a confederation leaves the value unproven.
func effectiveIdentityLocalAS(block *birdcfg.Node, templates map[string][]*birdcfg.Node, defines map[string]identityDefine) (int64, bool) {
	if block == nil || !block.Braced || headInheritanceProblem(statementWords(block), false) != "" {
		return 0, false
	}
	as, stated, known := blockIdentityLocalAS(block, defines)
	if !known {
		return 0, false
	}
	if stated {
		return as, true
	}
	_, template, ok := bgpIdentity(block, false)
	if !ok || template == "" {
		return 0, false
	}
	refs := templates[template]
	if len(refs) != 1 || headInheritanceProblem(statementWords(refs[0]), true) != "" {
		return 0, false
	}
	as, stated, known = blockIdentityLocalAS(refs[0], defines)
	return as, stated && known
}

func blockIdentityLocalAS(block *birdcfg.Node, defines map[string]identityDefine) (int64, bool, bool) {
	as, stated, count := int64(0), false, 0
	for _, child := range block.Body {
		switch {
		case child.Kind == birdcfg.NodeInclude:
			return 0, false, false
		case headKey(child) == "confederation":
			return 0, false, false
		case headKey(child) != "local":
			continue
		}
		number, hasAS, known := localASStatement(child, defines)
		if !known {
			return 0, false, false
		}
		if !hasAS {
			continue
		}
		count++
		if count > 1 {
			return 0, false, false
		}
		as, stated = number, true
	}
	return as, stated, true
}

func localASStatement(node *birdcfg.Node, defines map[string]identityDefine) (int64, bool, bool) {
	tokens := statementTokens(node)
	at := statementWordIndex(tokens, "as", 0)
	if at < 0 {
		return 0, false, true
	}
	if at+1 >= len(tokens) || statementWordIndex(tokens, "as", at+1) >= 0 {
		return 0, false, false
	}
	if at+2 < len(tokens) && tokens[at+2].Text != "port" {
		return 0, false, false
	}
	number, ok := localASNumber(tokens[at+1], defines)
	return number, true, ok
}

func statementWordIndex(tokens []birdcfg.Token, word string, from int) int {
	for at := from; at < len(tokens); at++ {
		if tokens[at].Text == word {
			return at
		}
	}
	return -1
}

func localASNumber(token birdcfg.Token, defines map[string]identityDefine) (int64, bool) {
	switch token.Kind {
	case birdcfg.TokenNumber:
		return parseIdentityLocalASN(token.Text)
	case birdcfg.TokenIdentifier:
		define, ok := defines[token.Text]
		return define.number, ok && define.usable
	}
	return 0, false
}

func parseIdentityLocalASN(text string) (int64, bool) {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || number < minIdentityLocalASN || number > maxIdentityLocalASN {
		return 0, false
	}
	return number, true
}
