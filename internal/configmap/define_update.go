package configmap

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// setKind says which set a define holds, which decides how an entry is read and
// which set a create writes.
type setKind uint8

const (
	setPrefixes setKind = iota + 1
	setASNs
)

// applySets writes the prefix sets or the AS sets of a draft. Both are defines, so
// a name can only be claimed once per draft, whichever set the draft calls it.
func (u *draftBuilder) applySets(sets []SetDraft, kind setKind) {
	for _, draft := range sets {
		object := setObject(kind, draft.Name)
		if !u.claim("define:"+draft.Name, object, "") {
			continue
		}
		switch draft.Kind {
		case ChangeUpdate:
			u.updateSet(draft, kind, object)
		case ChangeCreate:
			u.createSetDraft(draft, kind, object)
		case ChangeDelete:
			u.deleteDefine(draft.Name, object)
		default:
			u.block(object, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

func setObject(kind setKind, name string) string {
	if kind == setPrefixes {
		return "prefix set " + name
	}
	return "AS set " + name
}

func (u *draftBuilder) updateSet(draft SetDraft, kind setKind, object string) {
	ref, ok := u.defineRef(object, draft.Name)
	if !ok {
		return
	}
	_, value, ok := defineValue(ref.node)
	if !ok || !setValueKind(value, kind) {
		u.block(object, "", reasonSetKind, ref.node.Span)
		return
	}
	text, problem := setEntriesText(kind, draft.Entries)
	if problem != "" {
		u.block(object, "", problem, birdcfg.Span{})
		return
	}
	u.replaceSpan(ref, tokenSpan(value), text, object, "")
}

func (u *draftBuilder) createSetDraft(draft SetDraft, kind setKind, object string) {
	text, problem := setEntriesText(kind, draft.Entries)
	if problem != "" {
		u.block(object, "", problem, birdcfg.Span{})
		return
	}
	u.createDefine(draft.Name, object, text)
}

// setValueKind reports whether a define's value is a bracketed list of this set's
// elements. An empty list carries no element birdy could classify, so it is refused
// the same way the projection refuses it.
func setValueKind(value []birdcfg.Token, kind setKind) bool {
	entries, isList := bracketedEntries(value)
	if !isList || len(entries) == 0 {
		return false
	}
	if kind == setPrefixes {
		return allPrefixEntries(entries)
	}
	return allASNEntries(entries)
}

// setEntriesText renders an entry list the way the config spells it, after checking
// that every entry belongs to this set kind. That check is what keeps a prefix set
// from turning into an AS set.
func setEntriesText(kind setKind, entries []string) (string, string) {
	if len(entries) == 0 {
		return "", reasonEmptySet
	}
	for _, entry := range entries {
		if !setEntryKind(kind, entry) {
			return "", reasonValueSetEntry
		}
	}
	return "[ " + strings.Join(entries, ", ") + " ]", ""
}

func setEntryKind(kind setKind, entry string) bool {
	tokens, ok := setEntryTokens(entry)
	if !ok {
		return false
	}
	if kind == setPrefixes {
		return isPrefixEntry(tokens)
	}
	return isASNEntry(tokens)
}

// setEntryTokens reads one draft entry the way BIRD reads the list it lands in,
// refusing a comment or a lexer diagnostic: the entry is copied verbatim, so
// either would break the set.
func setEntryTokens(entry string) ([]birdcfg.Token, bool) {
	tokens, diagnostics := birdcfg.LexConfigText("draft value", entry)
	if len(diagnostics) != 0 {
		return nil, false
	}
	for _, token := range tokens {
		for _, trivia := range token.Leading {
			if trivia.Kind != birdcfg.TriviaWhitespace {
				return nil, false
			}
		}
	}
	if len(tokens) != 0 && tokens[len(tokens)-1].Kind == birdcfg.TokenEOF {
		tokens = tokens[:len(tokens)-1]
	}
	return tokens, true
}

func (u *draftBuilder) applyCommunities(communities []CommunityDraft) {
	for _, draft := range communities {
		object := "community " + draft.Name
		if !u.claim("define:"+draft.Name, object, "") {
			continue
		}
		switch draft.Kind {
		case ChangeUpdate:
			u.updateCommunity(draft, object)
		case ChangeCreate:
			if problem := validateDraftValue(valueCommunity, draft.Value); problem != "" {
				u.block(object, "", problem, birdcfg.Span{})
				continue
			}
			u.createDefine(draft.Name, object, draft.Value)
		case ChangeDelete:
			u.deleteDefine(draft.Name, object)
		default:
			u.block(object, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

func (u *draftBuilder) updateCommunity(draft CommunityDraft, object string) {
	ref, ok := u.defineRef(object, draft.Name)
	if !ok {
		return
	}
	_, value, ok := defineValue(ref.node)
	if !ok || !isCommunityTuple(value) {
		u.block(object, "", reasonSetDefine, ref.node.Span)
		return
	}
	if problem := validateDraftValue(valueCommunity, draft.Value); problem != "" {
		u.block(object, "", problem, birdcfg.Span{})
		return
	}
	u.replaceSpan(ref, tokenSpan(value), draft.Value, object, "")
}

func (u *draftBuilder) defineRef(object, name string) (blockRef, bool) {
	return u.resolve(declaration{kind: declareDefine, name: name}, object, "", reasonObjectMissing)
}

// createDefine writes a new define in front of the entry file's first statement,
// which is the one place a definition is guaranteed to stand before any filter or
// protocol that may use it: every include of the file follows it.
func (u *draftBuilder) createDefine(name, object, value string) {
	if name == "" || u.index.declaresName(name) {
		u.block(object, "", reasonNameTaken, birdcfg.Span{})
		return
	}
	u.insertDefinition(beforeFirstStatement(u.index.entry()), "define "+name+" = "+value+";")
}

// deleteDefine removes a define whose name no other statement uses. BIRD resolves a
// define where it stands, so a name the config still refers to would stop the config
// from parsing.
func (u *draftBuilder) deleteDefine(name, object string) {
	ref, ok := u.defineRef(object, name)
	if !ok {
		return
	}
	if u.index.usedByAnother(name) {
		u.block(object, "", reasonNameInUse, ref.node.Span)
		return
	}
	u.edits = append(u.edits, deleteStatement(ref))
}
