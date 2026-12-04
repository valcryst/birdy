package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

func (p *Projection) projectRPKIServer(src string, node *birdcfg.Node) {
	if !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoBody))
		return
	}
	server := RPKIServer{Name: protocolName(node), Span: node.Span}
	for _, child := range node.Body {
		projectRPKIChild(src, child, &server)
	}
	if server.Name == "" {
		server.Unsupported = append(server.Unsupported, unsupportedOption(src, node, reasonAnonymous))
	}
	p.RPKIServers = append(p.RPKIServers, server)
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
