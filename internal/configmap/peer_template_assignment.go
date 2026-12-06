package configmap

import (
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

func (p *peerUpdate) setTemplate(name *string) bool {
	if name == nil || *name == p.template {
		return true
	}
	tokens := statementTokens(p.ref.node)
	if p.ref.node.Kind != birdcfg.NodeProtocol || headInheritanceProblem(tokenTexts(tokens), false) != "" {
		p.builder.block(p.object, "template", reasonTemplateHead, p.ref.node.Span)
		return false
	}
	if *name != "" {
		if !p.templateAvailable(*name) {
			return false
		}
	}
	path := p.ref.file.Source.Path
	switch {
	case len(tokens) == 3:
		end := tokens[2].Span.End.Offset
		p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: editSpan(path, end, end), Text: " from " + *name})
	case *name == "":
		p.detachTemplate(tokens[2:])
	default:
		p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: tokens[4].Span, Text: *name})
	}
	p.template = *name
	return true
}

func (p *peerUpdate) detachTemplate(tokens []birdcfg.Token) {
	path := p.ref.file.Source.Path
	previousEnd := tokens[0].Span.End.Offset
	for _, token := range tokens[1:] {
		start := token.Span.Start.Offset
		if gap := p.ref.source()[previousEnd:start]; strings.Trim(gap, " \t") == "" {
			start = previousEnd
		}
		end := token.Span.End.Offset
		p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: editSpan(path, start, end)})
		previousEnd = end
	}
}

func (p *peerUpdate) templateAvailable(name string) bool {
	ref, ok := p.builder.resolve(declaration{kind: declareTemplate, proto: "bgp", name: name}, p.object, "template", reasonTemplateMissing)
	if !ok {
		return false
	}
	if !p.builder.index.readsBefore(ref.node, p.builder.index.statementLimit(p.ref.node)) {
		p.builder.block(p.object, "template", "BIRD must read the template before this peer", ref.node.Span)
		return false
	}
	return true
}
