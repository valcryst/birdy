package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

func parseChannel(src string, node *birdcfg.Node) (Channel, bool) {
	words := statementWords(node)
	if len(words) != 1 {
		return Channel{}, false
	}
	channel := Channel{Family: words[0], Span: node.Span}
	for _, child := range node.Body {
		channel.notePolicy(src, child)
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
	if filter, ok := filterFromOption(node); ok {
		if filter.Mode == FilterInline {
			channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonInlineFilter))
		}
		takeFilter(&channel.Import, filter, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return
	}
	args := statementWords(node)[1:]
	switch {
	case len(args) >= 2 && args[0] == "limit":
		if channel.ImportLimit.Origin != 0 {
			channel.ImportLimit.Origin, channel.ImportLimit.Reason = OriginUnsupported, reasonDuplicateOption
		}
		takeValue(&channel.ImportLimit, importLimitValue(src, node), &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	case len(args) >= 2 && args[0] == "keep" && args[1] == "filtered":
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonKeepFiltered))
	case len(args) >= 2 && args[0] == "table":
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonChannelTable))
	default:
		channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

// importLimitValue reads "import limit NUMBER". Any other tail (an action, off, a
// symbol) keeps its text but is unsupported: BIRD applies disable when a limit
// names no action, so a rewrite of the number alone would change the action.
func importLimitValue(src string, node *birdcfg.Node) ModelValue {
	tokens := statementTokens(node)
	value := argumentValue(src, tokens, 2)
	if len(tokens) != 3 || tokens[2].Kind != birdcfg.TokenNumber {
		value.Origin = OriginUnsupported
		value.Reason = reasonImportLimitForm
	}
	return value
}

func projectExport(src string, node *birdcfg.Node, channel *Channel) {
	if filter, ok := filterFromOption(node); ok {
		if filter.Mode == FilterInline {
			channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonInlineFilter))
		}
		takeFilter(&channel.Export, filter, &channel.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return
	}
	channel.Unsupported = append(channel.Unsupported, unsupportedOption(src, node, reasonNotModeled))
}

// filterFromOption reads the "all", "none", "filter NAME" and inline "filter
// { ... }" shapes an import or export option can take, through the classifier the
// updater uses.
func filterFromOption(node *birdcfg.Node) (ChannelFilter, bool) {
	statement := classifyDirectionStatement(node)
	if statement.form != formModeled && statement.form != formInline {
		return ChannelFilter{}, false
	}
	return statement.filter, true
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
