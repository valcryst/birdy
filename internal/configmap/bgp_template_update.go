package configmap

import (
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

func (u *draftBuilder) applyBGPTemplates(drafts []BGPTemplateDraft) {
	for _, draft := range drafts {
		object := "template " + draft.Name
		if !u.claim(object, object, "") {
			continue
		}
		if draft.Kind == ChangeCreate {
			u.createBGPTemplate(draft, object)
			continue
		}
		decl := declaration{kind: declareTemplate, proto: "bgp", name: draft.Name}
		if ref, ok := u.resolve(decl, object, "", reasonTemplateMissing); ok {
			u.changeBGPTemplate(draft, object, ref)
		}
	}
}

func (u *draftBuilder) createBGPTemplate(draft BGPTemplateDraft, object string) {
	if !u.newNameWritable(object, draft.Name) || !u.bgpTemplateBodyValid(draft, object) {
		return
	}
	if _, err := birdcfg.RestoreConfigSecretMasks("", draft.Body); err != nil {
		u.block(object, "body", "enter a new value for any masked secret", birdcfg.Span{})
		return
	}
	file, ok := u.filterTargetFile(draft.File, object)
	if !ok {
		return
	}
	block := bgpTemplateText(draft)
	if draft.Parent == "" {
		if anchor, ok := beforeFirstBGPSession(file); ok {
			u.insert(anchor, block+"\n")
			return
		}
	}
	u.appendBlock(file, block)
}

func (u *draftBuilder) changeBGPTemplate(draft BGPTemplateDraft, object string, ref blockRef) {
	switch draft.Kind {
	case ChangeDelete:
		if u.index.usedByAnother(draft.Name) {
			u.block(object, "", reasonNameInUse, ref.node.Span)
			return
		}
		u.edits = append(u.edits, deleteStatement(ref))
	case ChangeUpdate:
		open, closeAt, ok := blockBodyOffsets(ref.source(), ref.node)
		if !ok {
			u.block(object, "", reasonBlockNoBody, ref.node.Span)
			return
		}
		if !u.bgpTemplateBodyValid(draft, object) {
			return
		}
		body, err := birdcfg.RestoreConfigSecretMasks(ref.source()[open+1:closeAt], draft.Body)
		if err != nil {
			u.block(object, "body", err.Error(), ref.node.Span)
			return
		}
		u.edits = append(u.edits, birdcfg.Edit{Span: editSpan(ref.file.Source.Path, open+1, closeAt), Text: "\n" + body + "\n"})
	default:
		u.block(object, "", reasonKindUnknown, ref.node.Span)
	}
}

func (u *draftBuilder) bgpTemplateBodyValid(draft BGPTemplateDraft, object string) bool {
	if draft.Parent != "" && validateDraftValue(valueWord, draft.Parent) != "" {
		u.block(object, "template", reasonTemplateHead, birdcfg.Span{})
		return false
	}
	file, diagnostics := birdcfg.ParseFile("draft template", bgpTemplateText(draft))
	if len(diagnostics) == 0 && len(file.Nodes) == 1 && file.Nodes[0].Kind == birdcfg.NodeTemplate && isBlock(file.Source.Text, file.Nodes[0]) {
		return true
	}
	u.block(object, "body", "enter the options of one BGP template", birdcfg.Span{})
	return false
}

func bgpTemplateText(draft BGPTemplateDraft) string {
	head := "template bgp " + draft.Name
	if draft.Parent != "" {
		head += " from " + draft.Parent
	}
	return head + " {\n" + draft.Body + "\n}"
}

// BGPTemplateCloneBody omits authentication because a copy should not share credentials.
func BGPTemplateCloneBody(body string) string {
	file, diagnostics := birdcfg.ParseFile("clone template", body)
	if len(diagnostics) != 0 {
		return ""
	}
	var out strings.Builder
	last := 0
	for _, node := range file.Nodes {
		switch headKey(node) {
		case "password", "authentication", "keys":
			out.WriteString(body[last:node.Span.Start.Offset])
			last = node.Span.End.Offset
		}
	}
	out.WriteString(body[last:])
	masked, err := birdcfg.MaskConfigSecrets(out.String())
	if err != nil {
		return ""
	}
	return masked
}

// BGPTemplateBody excludes the head so edits keep a template's parent and name.
func BGPTemplateBody(src string, node *birdcfg.Node) (string, bool) {
	open, closeAt, ok := blockBodyOffsets(src, node)
	if !ok {
		return "", false
	}
	return strings.Trim(src[open+1:closeAt], "\r\n"), true
}

// BGPTemplateHead reads the declaration line BGPTemplateBody leaves out, so an
// editor can show the whole block around a body it edits on its own.
func BGPTemplateHead(src string, node *birdcfg.Node) (string, bool) {
	open, _, ok := blockBodyOffsets(src, node)
	if !ok {
		return "", false
	}
	return strings.Join(strings.Fields(src[node.Span.Start.Offset:open+1]), " "), true
}
