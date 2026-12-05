package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// ProjectConfig builds the model projection of one parsed config tree. It is a
// pure read: no file, database or daemon is touched, and the parsed config is
// not modified. A nil config projects to an empty Projection.
func ProjectConfig(parsed *birdcfg.ParsedConfig) *Projection {
	projection := &Projection{}
	if parsed == nil {
		return projection
	}
	for _, file := range parsed.Files {
		projection.projectFile(file)
	}
	projection.resolvePeerTemplates()
	return projection
}

func (p *Projection) projectFile(file *birdcfg.File) {
	if file == nil || file.Source == nil {
		return
	}
	for _, node := range file.Nodes {
		p.projectTopLevel(file.Source.Text, node)
	}
}

// projectTopLevel sends every top-level statement to its rubric. An include is
// structure, not a model object: its files are already in ParsedConfig.Files,
// so it is not repeated as unsupported.
func (p *Projection) projectTopLevel(src string, node *birdcfg.Node) {
	switch key := headKey(node); key {
	case "include":
		return
	case "router":
		p.projectRouterID(src, node)
	case "define", "protocol", "template", "filter":
		p.projectDeclaration(src, node)
	case "log", "cli", "function":
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, topLevelReason(key)))
	case "table", "ipv4", "ipv6", "roa4", "roa6":
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoTableModel))
	default:
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNotModeled))
	}
}

func topLevelReason(key string) string {
	switch key {
	case "log":
		return reasonNoLogModel
	case "cli":
		return reasonNoCLIModel
	}
	return reasonFilterCode
}

func (p *Projection) projectDeclaration(src string, node *birdcfg.Node) {
	switch headKey(node) {
	case "define":
		p.projectDefine(src, node)
	case "protocol":
		p.projectProtocol(src, node)
	case "template":
		p.projectTemplate(src, node)
	case "filter":
		p.projectPolicy(src, node)
	}
}

func (p *Projection) projectProtocol(src string, node *birdcfg.Node) {
	words := statementWords(node)
	if len(words) < 2 {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoProtocolModel))
		return
	}
	switch words[1] {
	case "bgp":
		p.projectBGPSession(src, node, false)
	case "static":
		p.projectStaticProtocol(src, node)
	case "rpki":
		p.projectRPKIServer(src, node)
	case "bmp":
		p.projectBMPStation(src, node)
	default:
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoProtocolModel))
	}
}

func (p *Projection) projectTemplate(src string, node *birdcfg.Node) {
	words := statementWords(node)
	if len(words) >= 2 && words[1] == "bgp" {
		p.projectBGPSession(src, node, true)
		return
	}
	p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNoProtocolModel))
}

func (p *Projection) projectRouterID(src string, node *birdcfg.Node) {
	tokens := statementTokens(node)
	words := tokenTexts(tokens)
	if len(words) != 3 || words[1] != "id" {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNotModeled))
		return
	}
	value := ModelValue{Value: tokens[2].Text, Origin: OriginLocal, Span: tokens[2].Span}
	takeValue(&p.Settings.RouterID, value, &p.Unsupported, unsupportedOption(src, node, reasonDuplicateOption))
}

func (p *Projection) projectPolicy(src string, node *birdcfg.Node) {
	words := statementWords(node)
	if len(words) != 2 || !isBlock(src, node) {
		p.Unsupported = append(p.Unsupported, unsupportedWhole(src, node, reasonNotModeled))
		return
	}
	p.Policies = append(p.Policies, Policy{
		Name: words[1],
		Span: node.Span,
		Body: unsupportedConstruct(src, node, UnsupportedBlock, reasonFilterCode),
		Text: filterBodyText(src, node),
	})
}

func (p *Projection) resolvePeerTemplates() {
	byName := make(map[string][]int, len(p.PeerTemplates))
	for at := range p.PeerTemplates {
		name := p.PeerTemplates[at].Name
		byName[name] = append(byName[name], at)
	}
	for at := range p.Peers {
		peer := &p.Peers[at]
		if peer.Template == "" {
			continue
		}
		matches := byName[peer.Template]
		switch len(matches) {
		case 0:
			reportTemplateProblem(peer, reasonTemplateMissing)
		case 1:
			template := p.PeerTemplates[matches[0]]
			*peer = mergePeerWithTemplate(*peer, template)
			if template.InheritanceProblem != "" {
				reportTemplateProblem(peer, reasonTemplateChain)
			}
		default:
			reportTemplateProblem(peer, reasonTemplateDuplicate)
		}
	}
}

// reportTemplateProblem keeps the first reason in InheritanceProblem, the one
// closest to the peer's own head, and lists every reason as unsupported.
func reportTemplateProblem(peer *BGPSession, reason string) {
	if peer.InheritanceProblem == "" {
		peer.InheritanceProblem = reason
	}
	peer.Unsupported = append(peer.Unsupported, UnsupportedConstruct{
		Kind:   UnsupportedStatement,
		Text:   peer.head,
		Reason: reason,
		Origin: OriginLocal,
		Span:   peer.Span,
	})
}
