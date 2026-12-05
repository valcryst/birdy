package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// StaticProtocol is one protocol static block as the static route projection
// reads its channel. A block without a route is listed too: a draft stages new
// routes into an existing block.
type StaticProtocol struct {
	Name    string
	Family  string
	Table   ModelValue
	Problem string
}

// ProjectStaticProtocols lists every protocol static block in the parsed config
// in config order, including one that declares no route.
func ProjectStaticProtocols(parsed *birdcfg.ParsedConfig) []StaticProtocol {
	if parsed == nil {
		return nil
	}
	var protocols []StaticProtocol
	for _, file := range parsed.Files {
		if file == nil || file.Source == nil {
			continue
		}
		for _, node := range file.Nodes {
			words := statementWords(node)
			if len(words) < 2 || words[0] != "protocol" || words[1] != "static" {
				continue
			}
			protocols = append(protocols, projectStaticProtocolBlock(file.Source.Text, node))
		}
	}
	return protocols
}

func projectStaticProtocolBlock(src string, node *birdcfg.Node) StaticProtocol {
	protocol := StaticProtocol{Name: protocolName(node)}
	if !isBlock(src, node) {
		protocol.Problem = reasonNoBody
		return protocol
	}
	static := staticProjection{}
	for _, child := range node.Body {
		switch headKey(child) {
		case "ipv4", "ipv6":
			projectStaticChannel(src, child, &static)
		}
	}
	protocol.Family, protocol.Table = static.family, static.table
	for _, construct := range static.unsupported {
		if construct.Reason == reasonStaticChannels {
			protocol.Problem = construct.Reason
			break
		}
	}
	return protocol
}
