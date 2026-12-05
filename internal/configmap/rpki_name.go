package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

const reasonRPKINameNamed = "birdy adds a name only to a block that states none; a named protocol keeps its name"

// nameRPKIServer writes the protocol name a draft adds to an unnamed protocol
// rpki block. BIRD's generated name is not this updater's to guess: only an
// explicit name the draft carries is inserted.
func (u *draftBuilder) nameRPKIServer(draft RPKIServerDraft, ref blockRef, object string) bool {
	if draft.NewName == nil {
		return true
	}
	if draft.Name != "" || rpkiServerName(ref.node) != "" {
		u.block(object, "name", reasonRPKINameNamed, ref.node.Span)
		return false
	}
	if !u.newNameWritable(object, *draft.NewName) {
		return false
	}
	typeToken := ref.node.Head[1]
	span := birdcfg.Span{File: typeToken.Span.File, Start: typeToken.Span.End, End: typeToken.Span.End}
	return u.replaceSpan(ref, span, " "+*draft.NewName, object, "name")
}
