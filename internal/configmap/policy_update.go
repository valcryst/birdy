package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// applyPolicies writes or removes the named filters a draft changes. The body is
// code the operator entered, so it is written verbatim and only after the parser
// has read it back as exactly one filter block.
func (u *draftBuilder) applyPolicies(policies []PolicyDraft) {
	for _, draft := range policies {
		object := "filter " + draft.Name
		if !u.claim("filter:"+draft.Name, object, "") {
			continue
		}
		switch draft.Kind {
		case ChangeCreate:
			u.createFilter(draft, object)
		case ChangeUpdate:
			u.updateFilter(draft, object)
		case ChangeDelete:
			u.deleteFilter(draft, object)
		default:
			u.block(object, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

// createFilter writes a new block into the chosen file. A filter can only name what
// is read before it and can only be used by statements read after it, so the file
// and the block's kind decide where it goes: an operator's body opens the file,
// while a structured body follows the declarations it reads and stays in front of the
// BGP sessions that may name it. A placement BIRD rejects is refused by the save's
// bird -p check, not guessed at here.
func (u *draftBuilder) createFilter(draft PolicyDraft, object string) {
	if !u.newNameWritable(object, draft.Name) {
		return
	}
	body, ok := u.filterBodyFor(draft, object)
	if !ok {
		return
	}
	file, ok := u.filterTargetFile(draft.File, object)
	if !ok {
		return
	}
	if draft.Structured {
		u.writeStructuredFilter(file, draft.Name, body)
		return
	}
	u.insert(beforeFirstStatement(file), FilterBlockText(draft.Name, body)+"\n")
}

// writeStructuredFilter puts a filter in front of the file's first BGP protocol or
// template, or behind its last statement when it holds neither. The rendered body
// names the config's sets and ROA tables, so the block has to follow those
// declarations and stay in front of the sessions that name it.
func (u *draftBuilder) writeStructuredFilter(file *birdcfg.File, name, body string) {
	if anchor, ok := beforeFirstBGPSession(file); ok {
		u.insert(anchor, FilterBlockText(name, body)+"\n")
		return
	}
	u.appendBlock(file, FilterBlockText(name, body))
}

// updateFilter replaces the body of a block where it stands and leaves the head
// untouched, so an edit changes only the code the form showed. The span is that
// body verbatim, so a comment inside it was part of the edit; carriesComment
// guards a rewrite birdy generates, not text the operator saw and submitted.
func (u *draftBuilder) updateFilter(draft PolicyDraft, object string) {
	ref, ok := u.resolve(declaration{kind: declareFilter, name: draft.Name}, object, "", reasonObjectMissing)
	if !ok {
		return
	}
	body, ok := u.filterBodyFor(draft, object)
	if !ok {
		return
	}
	open, closeAt, ok := blockBodyOffsets(ref.source(), ref.node)
	if !ok {
		u.block(object, "", reasonBlockNoBody, ref.node.Span)
		return
	}
	text := ""
	if body != "" {
		text = "\n" + body + "\n"
	}
	u.edits = append(u.edits, birdcfg.Edit{Span: editSpan(ref.file.Source.Path, open+1, closeAt), Text: text})
}

// deleteFilter removes a block no other statement names. BIRD resolves a filter
// name where it stands, so a channel or a pipe that still refers to it would stop
// the config from parsing.
func (u *draftBuilder) deleteFilter(draft PolicyDraft, object string) {
	ref, ok := u.resolve(declaration{kind: declareFilter, name: draft.Name}, object, "", reasonObjectMissing)
	if !ok {
		return
	}
	if u.index.usedByAnother(draft.Name) {
		u.block(object, "", reasonFilterInUse, ref.node.Span)
		return
	}
	u.edits = append(u.edits, deleteStatement(ref))
}

// filterBodyFor reads the body a create or update writes. The body is spliced
// between the braces, so it has to parse as filter statements that stay inside
// them: a stray closing brace would otherwise write config the form never showed.
func (u *draftBuilder) filterBodyFor(draft PolicyDraft, object string) (string, bool) {
	if draft.Body == nil {
		u.block(object, "body", reasonFilterBodyMissing, birdcfg.Span{})
		return "", false
	}
	body := TrimFilterBody(*draft.Body)
	if problem := filterBodyProblem(draft.Name, body); problem != "" {
		u.block(object, "body", problem, birdcfg.Span{})
		return "", false
	}
	return body, true
}

func (u *draftBuilder) filterTargetFile(path, object string) (*birdcfg.File, bool) {
	if path == "" {
		return u.index.entry(), true
	}
	for _, file := range u.index.files {
		if file.Source != nil && file.Source.Path == path {
			return file, true
		}
	}
	u.block(object, "file", reasonFilterFile, birdcfg.Span{})
	return nil, false
}

// filterBodyProblem parses a body as the block it will become. Exactly one
// top-level node, a filter, proves the body neither breaks out of the block nor
// leaves it unbalanced; the probe is birdy's parser, so BIRD's own symbol and
// ordering checks still run at the save and at the apply.
func filterBodyProblem(name, body string) string {
	file, diagnostics := birdcfg.ParseFile("draft filter", FilterBlockText(name, body))
	if len(diagnostics) != 0 {
		return reasonFilterBodySyntax
	}
	if len(file.Nodes) != 1 || file.Nodes[0].Kind != birdcfg.NodeFilter {
		return reasonFilterBodyEscape
	}
	return ""
}
