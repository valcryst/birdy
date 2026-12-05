package configmap

import (
	"slices"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// rpkiInheritedValues is the reason a block that declares from a parent hides its
// effective values: BIRD copies the parent's config over the block's own, so a
// statement this block does not carry may still be set.
const rpkiInheritedValues = "the block declares from a template or another protocol, so BIRD applies values this block does not state"

func (p *Projection) projectRPKIServer(src string, node *birdcfg.Node) {
	if !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoBody))
		return
	}
	server := RPKIServer{Name: rpkiServerName(node), Span: node.Span}
	for _, child := range node.Body {
		projectRPKIChild(src, child, &server)
	}
	if server.Name == "" {
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonAnonymous))
	}
	if rpkiHeadInherits(node) {
		server.Unsupported = append(server.Unsupported, unsupportedWhole(src, node, rpkiInheritedValues))
	}
	p.RPKIServers = append(p.RPKIServers, server)
}

// rpkiServerName reads the protocol's own name. BIRD accepts a nameless block that
// declares from a parent, where the token after the type is the keyword itself.
func rpkiServerName(node *birdcfg.Node) string {
	name := protocolName(node)
	if name == "from" {
		return ""
	}
	return name
}

// rpkiHeadInherits reports whether the head declares a parent. The projection reads
// only this block's body, so an inherited timer is neither the value the block
// states nor BIRD's default.
func rpkiHeadInherits(node *birdcfg.Node) bool {
	words := statementWords(node)
	return len(words) > 2 && slices.Contains(words[2:], "from")
}

func projectRPKIChild(src string, node *birdcfg.Node, server *RPKIServer) {
	switch key := headKey(node); key {
	case "remote":
		projectRPKIRemote(src, node, server)
	case "retry":
		projectRPKITimer(src, node, &server.Retry, &server.Unsupported)
	case "refresh":
		projectRPKITimer(src, node, &server.Refresh, &server.Unsupported)
	case "expire":
		projectRPKITimer(src, node, &server.Expire, &server.Unsupported)
	case "roa4", "roa6":
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonRoATable))
	default:
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

func projectRPKIRemote(src string, node *birdcfg.Node, server *RPKIServer) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 2 {
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&server.Host, ModelValue{Value: tokens[1].Text, Origin: OriginLocal, Span: tokens[1].Span}, &server.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	if len(words) == 2 {
		return
	}
	if len(words) != 4 || words[2] != "port" {
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&server.Port, ModelValue{Value: tokens[3].Text, Origin: OriginLocal, Span: tokens[3].Span}, &server.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectRPKITimer(src string, node *birdcfg.Node, target *ModelValue, unsupported *[]UnsupportedConstruct) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	at := 1
	if len(words) > 1 && words[1] == "keep" {
		at = 2
	}
	if at >= len(tokens) || len(tokens) != at+1 || tokens[at].Kind != birdcfg.TokenNumber {
		*unsupported = append(*unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(target, ModelValue{Value: tokens[at].Text, Origin: OriginLocal, Span: tokens[at].Span}, unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}
