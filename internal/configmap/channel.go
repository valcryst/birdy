package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

func parseChannel(src string, node *birdcfg.Node) (Channel, bool) {
	words := statementWords(node)
	if len(words) != 1 {
		return Channel{}, false
	}
	channel := Channel{Family: words[0], Span: node.Span}
	for _, child := range node.Body {
		projectChannelOption(src, child, &channel)
	}
	return channel, true
}

func projectChannelOption(src string, node *birdcfg.Node, channel *Channel) {
	switch key := headKey(node); key {
	case "table":
		projectChannelTable(src, node, channel)
	case "import":
		projectImport(src, node, channel)
	case "export":
		projectExport(src, node, channel)
	case "next":
		projectNextHop(src, node, channel)
	default:
		reason := reasonNotModeled
		if key == "rpki" {
			reason = reasonRPKIReload
		}
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reason))
	}
}

func projectChannelTable(src string, node *birdcfg.Node, channel *Channel) {
	if len(statementTokens(node)) != 2 {
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	table := argumentValue(src, statementTokens(node), 1)
	table.Origin = OriginUnsupported
	table.Reason = reasonChannelTable
	takeValue(&channel.Table, table, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectImport(src string, node *birdcfg.Node, channel *Channel) {
	if filter, ok := filterFromOption(src, node); ok {
		if filter.Mode == FilterInline {
			channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonInlineFilter))
		}
		takeFilter(&channel.Import, filter, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return
	}
	args := statementWords(node)[1:]
	switch {
	case len(args) >= 2 && args[0] == "limit":
		takeValue(&channel.ImportLimit, argumentValue(src, statementTokens(node), 2), &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	case len(args) >= 2 && args[0] == "keep" && args[1] == "filtered":
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonKeepFiltered))
	case len(args) >= 2 && args[0] == "table":
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonChannelTable))
	default:
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

func projectExport(src string, node *birdcfg.Node, channel *Channel) {
	if filter, ok := filterFromOption(src, node); ok {
		if filter.Mode == FilterInline {
			channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonInlineFilter))
		}
		takeFilter(&channel.Export, filter, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return
	}
	channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
}

// filterFromOption reads the "all", "none", "filter NAME" and inline "filter
// { ... }" shapes an import or export option can take.
func filterFromOption(src string, node *birdcfg.Node) (ChannelFilter, bool) {
	args := statementWords(node)[1:]
	switch {
	case len(args) == 1 && args[0] == "all":
		return ChannelFilter{Mode: FilterAll, Origin: OriginLocal, Span: node.Span}, true
	case len(args) == 1 && args[0] == "none":
		return ChannelFilter{Mode: FilterNone, Origin: OriginLocal, Span: node.Span}, true
	case len(args) == 1 && args[0] == "filter" && isBlock(src, node):
		return ChannelFilter{Mode: FilterInline, Origin: OriginUnsupported, Reason: reasonInlineFilter, Span: node.Span}, true
	case len(args) == 2 && args[0] == "filter":
		return ChannelFilter{Mode: FilterNamed, Name: args[1], Origin: OriginLocal, Span: node.Span}, true
	}
	return ChannelFilter{}, false
}

func projectNextHop(src string, node *birdcfg.Node, channel *Channel) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 3 || words[1] != "hop" {
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	value := argumentValue(src, tokens, 2)
	if !(words[2] == "self" && len(words) == 3) {
		value.Origin = OriginUnsupported
		value.Reason = reasonNextHopAddress
	}
	takeValue(&channel.NextHop, value, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func takeFilter(dst *ChannelFilter, value ChannelFilter, duplicates *[]UnsupportedConstruct, entry UnsupportedConstruct) {
	if dst.Mode != FilterUnset {
		*duplicates = append(*duplicates, entry)
		return
	}
	*dst = value
}
