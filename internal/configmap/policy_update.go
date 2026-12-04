package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// applyPolicies removes filter blocks a draft names. A policy has no other change:
// its body is filter code, and the updater never rewrites filter code. A filter a
// channel or a pipe still names cannot go, because BIRD resolves the name where it
// stands.
func (u *draftBuilder) applyPolicies(policies []PolicyDraft) {
	for _, draft := range policies {
		object := "policy " + draft.Name
		if !u.claim("filter:"+draft.Name, object, "") {
			continue
		}
		if draft.Kind != ChangeDelete {
			u.block(object, "", reasonPolicyKind, birdcfg.Span{})
			continue
		}
		ref, ok := u.resolve(declaration{kind: declareFilter, name: draft.Name}, object, "", reasonObjectMissing)
		if !ok {
			continue
		}
		if u.index.usedByAnother(draft.Name) {
			u.block(object, "", reasonFilterInUse, ref.node.Span)
			continue
		}
		u.edits = append(u.edits, deleteStatement(ref))
	}
}
