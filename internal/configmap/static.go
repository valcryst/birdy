package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// staticProjection collects one static protocol while its body is read.
type staticProjection struct {
	family      string
	table       ModelValue
	routes      []StaticRoute
	unsupported []UnsupportedConstruct
}

func (p *Projection) projectStaticProtocol(src string, node *birdcfg.Node) {
	if !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoBody))
		return
	}
	static := staticProjection{}
	for _, child := range node.Body {
		projectStaticChild(src, child, &static)
	}
	if len(static.routes) == 0 {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonEmptyStatic))
		return
	}
	protocol := protocolName(node)
	for _, route := range static.routes {
		route.Protocol = protocol
		route.Family = static.family
		route.Table = static.table
		p.StaticRoutes = append(p.StaticRoutes, route)
	}
	p.Unsupported = append(p.Unsupported, static.unsupported...)
}

func projectStaticChild(src string, node *birdcfg.Node, static *staticProjection) {
	switch headKey(node) {
	case "ipv4", "ipv6":
		projectStaticChannel(src, node, static)
	case "route":
		route, ok := projectStaticRoute(src, node)
		if !ok {
			static.unsupported = append(static.unsupported, unsupportedOption(src, node, reasonStaticRouteShape))
			return
		}
		static.routes = append(static.routes, route)
	default:
		static.unsupported = append(static.unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

func projectStaticChannel(src string, node *birdcfg.Node, static *staticProjection) {
	words := statementWords(node)
	if static.family != "" || len(words) != 1 {
		static.unsupported = append(static.unsupported, unsupportedOption(src, node, reasonStaticChannels))
		return
	}
	static.family = words[0]
	for _, child := range node.Body {
		if headKey(child) == "table" {
			table := argumentValue(src, statementTokens(child), 1)
			table.Origin = OriginUnsupported
			table.Reason = reasonChannelTable
			takeValue(&static.table, table, &static.unsupported, unsupportedOption(src, child, reasonDuplicateOption))
			continue
		}
		static.unsupported = append(static.unsupported, unsupportedOption(src, child, reasonNotModeled))
	}
}

func projectStaticRoute(src string, node *birdcfg.Node) (StaticRoute, bool) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 3 || (tokens[1].Kind != birdcfg.TokenPrefix && tokens[1].Kind != birdcfg.TokenPrefixRange) {
		return StaticRoute{}, false
	}
	route := StaticRoute{
		Prefix: ModelValue{Value: tokens[1].Text, Origin: OriginLocal, Span: tokens[1].Span},
		Span:   node.Span,
	}
	projectStaticAction(src, node, tokens, &route)
	if len(node.Body) > 0 {
		route.Unsupported = append(route.Unsupported, unsupportedConstruct(src, node, UnsupportedBlock, reasonRouteAttributes))
	}
	return route, true
}

func projectStaticAction(src string, node *birdcfg.Node, tokens []birdcfg.Token, route *StaticRoute) {
	switch action := tokens[2]; action.Text {
	case "via":
		route.Action = ModelValue{Value: action.Text, Origin: OriginLocal, Span: action.Span}
		if len(tokens) > 3 && (tokens[3].Kind == birdcfg.TokenIPv4 || tokens[3].Kind == birdcfg.TokenIPv6) {
			route.NextHop = ModelValue{Value: tokens[3].Text, Origin: OriginLocal, Span: tokens[3].Span}
		}
	case "blackhole", "unreachable", "prohibit":
		route.Action = ModelValue{Value: action.Text, Origin: OriginLocal, Span: action.Span}
	case "reject":
		route.Action = ModelValue{Value: action.Text, Origin: OriginUnsupported, Reason: reasonStaticReject, Span: action.Span}
	default:
		route.Action = ModelValue{Value: action.Text, Origin: OriginUnsupported, Reason: reasonStaticAction, Span: action.Span}
	}
	if !staticRouteShapeOK(tokens, route) {
		route.Unsupported = append(route.Unsupported, unsupportedOption(src, node, reasonStaticExtra))
	}
}

// staticRouteShapeOK reports whether the statement carries nothing beyond the
// action birdy models: a via needs an address, the other verbs stand alone.
func staticRouteShapeOK(tokens []birdcfg.Token, route *StaticRoute) bool {
	if route.Action.Value == "via" && route.Action.Origin == OriginLocal {
		return len(tokens) == 4 && route.NextHop.Origin == OriginLocal
	}
	return len(tokens) == 3
}

func protocolName(node *birdcfg.Node) string {
	tokens := statementTokens(node)
	if len(tokens) < 3 {
		return ""
	}
	return tokens[2].Text
}
