package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

func (p *Projection) projectBMPStation(src string, node *birdcfg.Node) {
	if !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoBody))
		return
	}
	station := BMPStation{Name: protocolName(node), Span: node.Span}
	for _, child := range node.Body {
		projectBMPChild(src, child, &station)
	}
	if station.Name == "" {
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonAnonymous))
	}
	p.BMPStations = append(p.BMPStations, station)
}

func projectBMPChild(src string, node *birdcfg.Node, station *BMPStation) {
	switch headKey(node) {
	case "station":
		projectBMPAddress(src, node, station)
	case "monitoring":
		projectBMPMonitoring(src, node, station)
	case "tx":
		projectBMPTxBuffer(src, node, station)
	default:
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

func projectBMPAddress(src string, node *birdcfg.Node, station *BMPStation) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	at := 2
	if len(words) < 3 || words[1] != "address" {
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	if words[at] == "ip" {
		at++
	}
	if at >= len(tokens) {
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&station.Address, ModelValue{Value: tokens[at].Text, Origin: OriginLocal, Span: tokens[at].Span}, &station.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	if at+1 == len(words) {
		return
	}
	if at+3 == len(words) && words[at+1] == "port" {
		takeValue(&station.Port, ModelValue{Value: tokens[at+2].Text, Origin: OriginLocal, Span: tokens[at+2].Span}, &station.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return
	}
	station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
}

func projectBMPMonitoring(src string, node *birdcfg.Node, station *BMPStation) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) != 4 || words[1] != "rib" || words[2] != "in" {
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	switch words[3] {
	case "pre_policy":
		takeValue(&station.PrePolicy, ModelValue{Value: tokens[3].Text, Origin: OriginLocal, Span: tokens[3].Span}, &station.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	case "post_policy":
		takeValue(&station.PostPolicy, ModelValue{Value: tokens[3].Text, Origin: OriginLocal, Span: tokens[3].Span}, &station.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	default:
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
	}
}

func projectBMPTxBuffer(src string, node *birdcfg.Node, station *BMPStation) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) != 4 || words[1] != "buffer" || words[2] != "limit" {
		station.Unsupported = append(station.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&station.TxBufferLimit, ModelValue{Value: tokens[3].Text, Origin: OriginLocal, Span: tokens[3].Span}, &station.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}
