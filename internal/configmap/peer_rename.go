package configmap

import "github.com/valcryst/birdy-ng/internal/birdcfg"

// setName rewrites the name in the declaration head. A name another statement of
// the config uses is refused instead: a draft writes no references.
func (p *peerUpdate) setName(name *string) bool {
	if name == nil {
		return true
	}
	current, _, ok := bgpIdentity(p.ref.node)
	if !ok || current == "" {
		p.builder.block(p.object, "name", reasonAnonymous, p.ref.node.Span)
		return false
	}
	if *name == current {
		return true
	}
	if !p.builder.newNameWritable(p.object, *name) {
		return false
	}
	if p.builder.index.usedByAnother(current) {
		p.builder.block(p.object, "name", reasonNameInUse, p.ref.node.Span)
		return false
	}
	p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: statementTokens(p.ref.node)[2].Span, Text: *name})
	return true
}
