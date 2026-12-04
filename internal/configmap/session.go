package configmap

import (
	"slices"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// sessionOptions dispatches the protocol-level options birdy models. A key
// missing here is not modeled and is reported as unsupported.
var sessionOptions = map[string]func(string, *birdcfg.Node, *BGPSession){
	"neighbor":    projectNeighbor,
	"source":      projectSourceAddress,
	"local":       projectLocal,
	"interface":   projectInterface,
	"description": projectDescription,
	"disabled":    projectDisabled,
	"multihop":    projectMultihop,
	"passive":     projectPassive,
	"password":    projectPassword,
	"graceful":    projectGracefulRestart,
	"bfd":         projectBFD,
	"ttl":         projectTTLSecurity,
	"rr":          projectRRClient,
}

func (p *Projection) projectBGPSession(src string, node *birdcfg.Node, isTemplate bool) {
	name, template, ok := bgpIdentity(node, isTemplate)
	if !ok {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonAnonymous))
		return
	}
	if !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoBody))
		return
	}
	session := BGPSession{
		Name:     name,
		Template: template,
		Span:     node.Span,
		head:     statementText(src, node),
	}
	for _, child := range node.Body {
		projectSessionOption(src, child, &session)
	}
	if isTemplate {
		p.PeerTemplates = append(p.PeerTemplates, session)
		return
	}
	p.Peers = append(p.Peers, session)
}

func bgpIdentity(node *birdcfg.Node, isTemplate bool) (name, template string, ok bool) {
	words := statementWords(node)
	if len(words) < 3 || words[1] != "bgp" || words[2] == "from" {
		return "", "", false
	}
	name = words[2]
	if isTemplate {
		return name, "", true
	}
	for at := 3; at+1 < len(words); at++ {
		if words[at] == "from" {
			template = words[at+1]
			break
		}
	}
	return name, template, true
}

func projectSessionOption(src string, node *birdcfg.Node, session *BGPSession) {
	key := headKey(node)
	if key == "ipv4" || key == "ipv6" {
		projectPeerChannel(src, node, session)
		return
	}
	if handler, ok := sessionOptions[key]; ok {
		handler(src, node, session)
		return
	}
	session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
}

func projectPeerChannel(src string, node *birdcfg.Node, session *BGPSession) {
	channel, ok := parseChannel(src, node)
	if !ok {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	for _, existing := range session.Channels {
		if existing.Family == channel.Family {
			session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
			return
		}
	}
	session.Channels = append(session.Channels, channel)
}

func projectNeighbor(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 2 || (tokens[1].Kind != birdcfg.TokenIPv4 && tokens[1].Kind != birdcfg.TokenIPv6) {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.Neighbor, ModelValue{Value: tokens[1].Text, Origin: OriginLocal, Span: tokens[1].Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))

	at := slices.Index(words, "as")
	if at < 0 || at+1 >= len(words) {
		if len(words) > 2 {
			session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNeighborExtra))
		}
		return
	}
	remote := ModelValue{Value: tokens[at+1].Text, Origin: OriginLocal, Span: tokens[at+1].Span}
	if tokens[at+1].Kind != birdcfg.TokenNumber {
		remote.Origin = OriginUnsupported
		remote.Reason = reasonRemoteAS
	}
	takeValue(&session.RemoteAS, remote, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	if at != 2 || len(words) != at+2 {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNeighborExtra))
	}
}

func projectSourceAddress(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) != 3 || words[1] != "address" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.SourceAddress, ModelValue{Value: tokens[2].Text, Origin: OriginLocal, Span: tokens[2].Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectLocal(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 2 || words[1] == "role" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	reason := ""
	for at := 1; at < len(words); at++ {
		switch {
		case words[at] == "as":
			reason = reasonLocalAS
		case words[at] == "port":
			if reason == "" {
				reason = reasonLocalPort
			}
		case tokens[at].Kind == birdcfg.TokenIPv4 || tokens[at].Kind == birdcfg.TokenIPv6:
			takeValue(&session.SourceAddress, ModelValue{Value: tokens[at].Text, Origin: OriginLocal, Span: tokens[at].Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		default:
			if reason == "" {
				reason = reasonNotModeled
			}
		}
	}
	if reason != "" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reason))
	}
}

func projectInterface(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionArgument(src, node, &session.Interface, &session.Unsupported)
}

func projectDescription(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionArgument(src, node, &session.Description, &session.Unsupported)
}

func projectPassword(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionArgument(src, node, &session.Password, &session.Unsupported)
}

// takeSessionArgument projects an option of the form "key value".
func takeSessionArgument(src string, node *birdcfg.Node, target *ModelValue, unsupported *[]UnsupportedConstruct) {
	tokens := statementTokens(node)
	if len(tokens) != 2 {
		*unsupported = append(*unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(target, ModelValue{Value: tokens[1].Text, Origin: OriginLocal, Span: tokens[1].Span}, unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectDisabled(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionSwitch(src, node, &session.Disabled, &session.Unsupported)
}

func projectPassive(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionSwitch(src, node, &session.Passive, &session.Unsupported)
}

func projectBFD(src string, node *birdcfg.Node, session *BGPSession) {
	takeSessionSwitch(src, node, &session.BFD, &session.Unsupported)
}

// takeSessionSwitch projects a statement that stands alone, e.g. "passive;".
func takeSessionSwitch(src string, node *birdcfg.Node, target *ModelValue, unsupported *[]UnsupportedConstruct) {
	if len(statementTokens(node)) != 1 || isBlock(src, node) {
		reason := reasonNotModeled
		if headKey(node) == "bfd" {
			reason = reasonBFDBlock
		}
		*unsupported = append(*unsupported, unsupportedOption(src, node, reason))
		return
	}
	takeValue(target, ModelValue{Origin: OriginLocal, Span: node.Span}, unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectMultihop(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	if len(tokens) != 2 || tokens[1].Kind != birdcfg.TokenNumber {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.Multihop, ModelValue{Value: tokens[1].Text, Origin: OriginLocal, Span: tokens[1].Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectGracefulRestart(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 2 || words[1] != "restart" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.GracefulRestart, argumentValue(src, tokens, 2), &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectTTLSecurity(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) < 2 || words[1] != "security" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.GTSM, argumentValue(src, tokens, 2), &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func projectRRClient(src string, node *birdcfg.Node, session *BGPSession) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) != 2 || words[1] != "client" || isBlock(src, node) {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNotModeled))
		return
	}
	takeValue(&session.RRClient, ModelValue{Origin: OriginLocal, Span: node.Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func mergePeerWithTemplate(peer, template BGPSession) BGPSession {
	merged := peer
	name := template.Name
	merged.Neighbor = inheritValue(peer.Neighbor, template.Neighbor, name)
	merged.RemoteAS = inheritValue(peer.RemoteAS, template.RemoteAS, name)
	merged.SourceAddress = inheritValue(peer.SourceAddress, template.SourceAddress, name)
	merged.Interface = inheritValue(peer.Interface, template.Interface, name)
	merged.Description = inheritValue(peer.Description, template.Description, name)
	merged.Disabled = inheritValue(peer.Disabled, template.Disabled, name)
	merged.Multihop = inheritValue(peer.Multihop, template.Multihop, name)
	merged.Passive = inheritValue(peer.Passive, template.Passive, name)
	merged.Password = inheritValue(peer.Password, template.Password, name)
	merged.GracefulRestart = inheritValue(peer.GracefulRestart, template.GracefulRestart, name)
	merged.BFD = inheritValue(peer.BFD, template.BFD, name)
	merged.GTSM = inheritValue(peer.GTSM, template.GTSM, name)
	merged.RRClient = inheritValue(peer.RRClient, template.RRClient, name)
	merged.Channels = mergeChannels(peer.Channels, template.Channels, name)
	merged.Unsupported = make([]UnsupportedConstruct, 0, len(peer.Unsupported)+len(template.Unsupported))
	merged.Unsupported = append(merged.Unsupported, peer.Unsupported...)
	merged.Unsupported = append(merged.Unsupported, inheritedConstructs(template.Unsupported, name)...)
	return merged
}

func inheritValue(local, inherited ModelValue, template string) ModelValue {
	if local.Origin != 0 {
		return local
	}
	if inherited.Origin == 0 {
		return local
	}
	out := inherited
	out.InheritedFrom = template
	if out.Origin != OriginUnsupported {
		out.Origin = OriginInherited
	}
	return out
}

func mergeChannels(local, inherited []Channel, template string) []Channel {
	merged := make([]Channel, 0, len(local)+len(inherited))
	byFamily := make(map[string]int, len(local)+len(inherited))
	for _, channel := range inherited {
		byFamily[channel.Family] = len(merged)
		merged = append(merged, mergeChannel(Channel{}, channel, template))
	}
	for _, channel := range local {
		if at, ok := byFamily[channel.Family]; ok {
			merged[at] = mergeChannel(channel, merged[at], template)
			continue
		}
		byFamily[channel.Family] = len(merged)
		merged = append(merged, channel)
	}
	return merged
}

func mergeChannel(local, inherited Channel, template string) Channel {
	merged := local
	if merged.Family == "" {
		merged.Family = inherited.Family
	}
	if merged.Span.File == "" {
		merged.Span = inherited.Span
	}
	merged.Table = inheritValue(local.Table, inherited.Table, template)
	merged.Import = inheritFilter(local.Import, inherited.Import, template)
	merged.Export = inheritFilter(local.Export, inherited.Export, template)
	merged.NextHop = inheritValue(local.NextHop, inherited.NextHop, template)
	merged.ImportLimit = inheritValue(local.ImportLimit, inherited.ImportLimit, template)
	merged.Unsupported = make([]UnsupportedConstruct, 0, len(local.Unsupported)+len(inherited.Unsupported))
	merged.Unsupported = append(merged.Unsupported, local.Unsupported...)
	merged.Unsupported = append(merged.Unsupported, inheritedConstructs(inherited.Unsupported, template)...)
	return merged
}

func inheritFilter(local, inherited ChannelFilter, template string) ChannelFilter {
	if local.Mode != FilterUnset {
		return local
	}
	if inherited.Mode == FilterUnset {
		return local
	}
	out := inherited
	out.InheritedFrom = template
	if out.Origin != OriginUnsupported {
		out.Origin = OriginInherited
	}
	return out
}
