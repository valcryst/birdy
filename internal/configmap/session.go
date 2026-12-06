package configmap

import (
	"slices"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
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
	name, template, ok := bgpIdentity(node)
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
	session.hidePolicies()
	problem := headInheritanceProblem(statementWords(node), isTemplate)
	if isTemplate {
		session.InheritanceProblem = problem
		p.PeerTemplates = append(p.PeerTemplates, session)
		return
	}
	if problem != "" {
		reportTemplateProblem(&session, problem)
	}
	p.Peers = append(p.Peers, session)
}

// headInheritanceProblem accepts "protocol bgp NAME", "protocol bgp NAME from
// TEMPLATE" and a template head without a parent; anything else may hide values
// birdy does not see.
func headInheritanceProblem(words []string, isTemplate bool) string {
	switch {
	case len(words) == 3:
		return ""
	case isTemplate:
		return reasonTemplateParent
	case len(words) == 5 && words[3] == "from":
		return ""
	}
	return reasonTemplateHead
}

func bgpIdentity(node *birdcfg.Node) (name, template string, ok bool) {
	words := statementWords(node)
	if len(words) < 3 || words[1] != "bgp" || words[2] == "from" {
		return "", "", false
	}
	name = words[2]
	for at := 3; at+1 < len(words); at++ {
		if words[at] == "from" {
			template = words[at+1]
			break
		}
	}
	return name, template, true
}

func projectSessionOption(src string, node *birdcfg.Node, session *BGPSession) {
	if node.Kind == birdcfg.NodeInclude && session.policyHidden == nil {
		construct := unsupportedOption(src, node, reasonPolicyInclude)
		session.policyHidden = &construct
	}
	if statement, ok := classifyPeerSwitch(src, node); ok {
		session.SwitchStatements = append(session.SwitchStatements, statement)
	}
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
	if !editableNeighborAS(tokens[at+1]) {
		remote.Origin = OriginUnsupported
		remote.Reason = reasonRemoteAS
	}
	takeValue(&session.RemoteAS, remote, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
	if at != 2 || len(words) != at+2 {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reasonNeighborExtra))
	}
}

func editableNeighborAS(token birdcfg.Token) bool {
	return token.Kind == birdcfg.TokenNumber || token.Kind == birdcfg.TokenIdentifier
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
		if words[at] == "as" {
			value, ok := localASValue(tokens, at)
			if !ok {
				// Keep the field from falling back to the template's AS as if this
				// block stated none.
				session.LocalAS = ModelValue{Origin: OriginUnsupported, Reason: reasonLocalAS}
				reason = reasonLocalAS
				continue
			}
			if session.LocalAS.Origin != 0 {
				session.localASRepeated = true
			}
			takeValue(&session.LocalAS, value, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
			at++
			continue
		}
		switch word := projectLocalWord(src, node, tokens[at], session); {
		case word == reasonLocalAS:
			reason = word
		case reason == "":
			reason = word
		}
	}
	if reason != "" {
		session.Unsupported = append(session.Unsupported, unsupportedOption(src, node, reason))
	}
}

// localASValue is the AS a local statement names, when it is one plain number or
// symbol and nothing but an optional "port" follows it. Anything else stays unread,
// so the statement shows up as unsupported instead of half-read.
func localASValue(tokens []birdcfg.Token, at int) (ModelValue, bool) {
	if at+1 >= len(tokens) {
		return ModelValue{}, false
	}
	value := tokens[at+1]
	if value.Kind != birdcfg.TokenNumber && value.Kind != birdcfg.TokenIdentifier {
		return ModelValue{}, false
	}
	if at+2 < len(tokens) && tokens[at+2].Text != "port" {
		return ModelValue{}, false
	}
	return ModelValue{Value: value.Text, Origin: OriginLocal, Span: value.Span}, true
}

// projectLocalWord takes a source address and returns the reason any other word
// of a local statement is not modeled. The caller handles the "as" option itself.
func projectLocalWord(src string, node *birdcfg.Node, token birdcfg.Token, session *BGPSession) string {
	switch {
	case token.Text == "port":
		return reasonLocalPort
	case token.Kind == birdcfg.TokenIPv4 || token.Kind == birdcfg.TokenIPv6:
		takeValue(&session.SourceAddress, ModelValue{Value: token.Text, Origin: OriginLocal, Span: token.Span}, &session.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
		return ""
	}
	return reasonNotModeled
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

// hidePolicies applies a session-level include to every channel the session lists.
func (s *BGPSession) hidePolicies() {
	if s.policyHidden == nil {
		return
	}
	for at := range s.Channels {
		s.Channels[at].hidePolicy(*s.policyHidden)
	}
}

func mergePeerWithTemplate(peer, template BGPSession) BGPSession {
	merged := peer
	name := template.Name
	merged.Neighbor = inheritValue(peer.Neighbor, template.Neighbor, name)
	merged.RemoteAS = inheritValue(peer.RemoteAS, template.RemoteAS, name)
	merged.LocalAS = inheritValue(peer.LocalAS, template.LocalAS, name)
	merged.localASRepeated = peer.localASRepeated
	if peer.LocalAS.Origin == 0 {
		merged.localASRepeated = template.localASRepeated
	}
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
	merged.SwitchStatements = make([]PeerSwitchStatement, 0, len(peer.SwitchStatements)+len(template.SwitchStatements))
	merged.SwitchStatements = append(merged.SwitchStatements, peer.SwitchStatements...)
	merged.SwitchStatements = append(merged.SwitchStatements, inheritedSwitchStatements(template.SwitchStatements, name)...)
	if merged.policyHidden == nil && template.policyHidden != nil {
		inherited := *template.policyHidden
		inherited.Origin = OriginInherited
		inherited.InheritedFrom = name
		merged.policyHidden = &inherited
	}
	merged.hidePolicies()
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
	merged.ImportPolicy = inheritPolicy(local.ImportPolicy, inherited.ImportPolicy, template)
	merged.ExportPolicy = inheritPolicy(local.ExportPolicy, inherited.ExportPolicy, template)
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

// LocalASAmbiguous reports whether the block that supplies the local AS states it more
// than once, so the value in LocalAS is not the one BIRD uses.
func (s BGPSession) LocalASAmbiguous() bool {
	return s.localASRepeated
}
