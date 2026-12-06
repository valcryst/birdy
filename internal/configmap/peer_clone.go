package configmap

import (
	"cmp"
	"slices"
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

// PeerCloneRequest names the source block and the two values a clone sets; every
// other statement comes from the source.
type PeerCloneRequest struct {
	Source   string
	Name     string
	Neighbor string
}

// ClonePeerDraft returns the create draft of one clone. The draft names the source,
// never a statement of the block and never a secret in it: the copy is cut from the
// config when the draft is applied.
func ClonePeerDraft(request PeerCloneRequest) PeerDraft {
	return PeerDraft{
		Name:        request.Name,
		Kind:        ChangeCreate,
		CloneSource: &request.Source,
		Neighbor:    &request.Neighbor,
	}
}

type cloneSource struct {
	block    blockRef
	name     birdcfg.Span
	template string
}

func (u *draftBuilder) clonePeer(draft PeerDraft) {
	object := "peer " + draft.Name
	if !u.claim("peer:"+draft.Name, object, "") {
		return
	}
	if !u.cloneFieldsWritable(draft) {
		return
	}
	source, ok := u.cloneSourceOf(*draft.CloneSource)
	if !ok {
		return
	}
	block, ok := u.cloneBlock(draft, source)
	if !ok {
		return
	}
	u.appendBlock(source.block.file, block)
}

func (u *draftBuilder) cloneFieldsWritable(draft PeerDraft) bool {
	object := "peer " + draft.Name
	if cloneCarriesCreateFields(draft) {
		u.block(object, "", reasonCloneExtraField, birdcfg.Span{})
		return false
	}
	if !u.newNameWritable(object, draft.Name) {
		return false
	}
	if draft.Neighbor == nil {
		u.block(object, "neighbor", reasonCreateNeedsNeighbor, birdcfg.Span{})
		return false
	}
	if problem := validateDraftValue(valueAddress, *draft.Neighbor); problem != "" {
		u.block(object, "neighbor", problem, birdcfg.Span{})
		return false
	}
	return true
}

// A field of its own would state an option twice or be dropped: the copy is the
// source block.
func cloneCarriesCreateFields(draft PeerDraft) bool {
	if draft.Template != "" || draft.LocalAS != nil || draft.RemoteAS != nil || len(draft.Channels) != 0 {
		return true
	}
	for _, option := range peerValueOptions(draft) {
		if option.value != nil {
			return true
		}
	}
	for _, option := range peerSwitchOptions(draft) {
		if option.value != nil {
			return true
		}
	}
	return false
}

func (u *draftBuilder) cloneSourceOf(name string) (cloneSource, bool) {
	object := "peer " + name
	ref, problem, span := cloneSourceRef(u.index, name)
	if problem != "" {
		u.block(object, "", problem, span)
		return cloneSource{}, false
	}
	if problem := headInheritanceProblem(statementWords(ref.node), false); problem != "" {
		u.block(object, "template", problem, ref.node.Span)
		return cloneSource{}, false
	}
	nameSpan, ok := cloneNameSpan(ref.node)
	if !ok {
		u.block(object, "", reasonAnonymous, ref.node.Span)
		return cloneSource{}, false
	}
	template := peerTemplate(ref)
	if template == "" {
		u.block(object, "template", reasonCloneStandalone, ref.node.Span)
		return cloneSource{}, false
	}
	if span, found := blockIncludeSpan(ref.node); found {
		u.block(object, "include", reasonCloneInclude, span)
		return cloneSource{}, false
	}
	if secret := cloneSecretStatement(ref.node); secret != nil {
		u.block(object, headKey(secret), reasonCloneKeys, secret.Span)
		return cloneSource{}, false
	}
	return cloneSource{block: ref, name: nameSpan, template: template}, true
}

func cloneSourceRef(index *configIndex, name string) (blockRef, string, birdcfg.Span) {
	peers := index.blocks(declaration{kind: declareProtocol, proto: "bgp", name: name})
	templates := index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: name})
	switch {
	case len(peers) == 1 && len(templates) == 0:
		return peers[0], "", birdcfg.Span{}
	case len(peers) == 0 && len(templates) == 1:
		return blockRef{}, reasonCloneSourceTemplate, templates[0].node.Span
	case len(peers) == 1 && len(templates) == 1:
		return blockRef{}, reasonPeerAmbiguous, templates[0].node.Span
	case len(peers) == 0 && len(templates) == 0:
		return blockRef{}, reasonPeerMissing, birdcfg.Span{}
	}
	return blockRef{}, reasonNameDuplicate, firstBlockSpan(peers, templates)
}

// The head is protocol bgp NAME [from TEMPLATE], so the name is the third token.
func cloneNameSpan(node *birdcfg.Node) (birdcfg.Span, bool) {
	tokens := statementTokens(node)
	if len(tokens) < 3 {
		return birdcfg.Span{}, false
	}
	return tokens[2].Span, true
}

// A TCP-AO key nests: keys { key { secret ... } }.
func cloneSecretStatement(node *birdcfg.Node) *birdcfg.Node {
	for _, child := range node.Body {
		switch headKey(child) {
		case "keys", "secret":
			return child
		}
		if found := cloneSecretStatement(child); found != nil {
			return found
		}
	}
	return nil
}

// BIRD splices an included file in where the include stands, so a copy neither
// rewrites statements it brings nor cuts their secrets out.
func blockIncludeSpan(node *birdcfg.Node) (birdcfg.Span, bool) {
	for _, child := range node.Body {
		if child.Kind == birdcfg.NodeInclude {
			return child.Span, true
		}
		if span, found := blockIncludeSpan(child); found {
			return span, true
		}
	}
	return birdcfg.Span{}, false
}

// Only a block's own statements can state an authentication method or a password, an
// include nested inside a channel cannot.
func protocolIncludeSpan(node *birdcfg.Node) (birdcfg.Span, bool) {
	for _, child := range node.Body {
		if child.Kind == birdcfg.NodeInclude {
			return child.Span, true
		}
	}
	return birdcfg.Span{}, false
}

func (u *draftBuilder) cloneBlock(draft PeerDraft, source cloneSource) (string, bool) {
	object := "peer " + draft.Name
	edits, ok := u.cloneBodyEdits(draft, source, object)
	if !ok {
		return "", false
	}
	edits = append(edits, birdcfg.Edit{Span: source.name, Text: draft.Name})
	block, ok := splicedCopy(source.block.source(), source.block.node.Span, edits)
	if !ok {
		u.block(object, "", reasonCloneCopySpan, source.block.node.Span)
		return "", false
	}
	return block, true
}

// Every other byte of the block is copied as written, so comments and options birdy
// has no field for survive the copy.
func (u *draftBuilder) cloneBodyEdits(draft PeerDraft, source cloneSource, object string) ([]birdcfg.Edit, bool) {
	var edits []birdcfg.Edit
	neighbors, passwords := 0, 0
	ok := true
	for _, child := range source.block.node.Body {
		switch headKey(child) {
		case "neighbor":
			neighbors++
			edit, writable := u.cloneNeighborEdit(child, *draft.Neighbor, object)
			if !writable {
				ok = false
				continue
			}
			edits = append(edits, edit)
		case "password":
			passwords++
			if !statementHasQuotedValue(child) {
				u.block(object, "password", reasonCloneSecretForm, child.Span)
				ok = false
				continue
			}
			start, end := deleteSpan(source.block.source(), child.Span)
			edits = append(edits, birdcfg.Edit{Span: editSpan(source.block.file.Source.Path, start, end)})
		}
	}
	neighborOK := u.cloneNeighborFound(neighbors, source, object)
	passwordOK := u.clonePasswordDroppable(passwords, source, object)
	return edits, ok && neighborOK && passwordOK
}

// Only the address token is replaced, so the AS and a port or dynamic flag after it
// survive the copy.
func (u *draftBuilder) cloneNeighborEdit(node *birdcfg.Node, address, object string) (birdcfg.Edit, bool) {
	tokens := statementTokens(node)
	plain := len(tokens) >= 2 &&
		(tokens[1].Kind == birdcfg.TokenIPv4 || tokens[1].Kind == birdcfg.TokenIPv6)
	zoned := len(tokens) > 2 && tokens[2].Text == "%"
	if !plain || zoned {
		u.block(object, "neighbor", reasonCloneNeighborShape, node.Span)
		return birdcfg.Edit{}, false
	}
	return birdcfg.Edit{Span: tokens[1].Span, Text: address}, true
}

func (u *draftBuilder) cloneNeighborFound(neighbors int, source cloneSource, object string) bool {
	switch neighbors {
	case 0:
		u.block(object, "neighbor", reasonCloneNoNeighbor, source.block.node.Span)
		return false
	case 1:
		return true
	}
	u.block(object, "neighbor", reasonDuplicateOption, source.block.node.Span)
	return false
}

// BIRD pairs MD5 with a password in one session, so a copy that leaves the password
// out under MD5 is a config error.
func (u *draftBuilder) clonePasswordDroppable(passwords int, source cloneSource, object string) bool {
	if passwords == 0 {
		return true
	}
	if span, found := authStatementSpan(source.block.node, "md5"); found {
		u.block(object, "password", reasonCloneMD5Password, span)
		return false
	}
	template, ok := u.cloneAuthTemplate(source.template)
	if !ok {
		u.block(object, "password", reasonCloneAuthUnknown, source.block.node.Span)
		return false
	}
	if span, found := authStatementSpan(template, "md5"); found {
		u.block(object, "password", reasonCloneMD5Password, span)
		return false
	}
	return true
}

// cloneAuthTemplate returns the one template the copy inherits authentication from.
// Anything birdy cannot read in full may hide MD5: a template that is missing, one
// that is declared twice, one derived from another template, or one with an include.
func (u *draftBuilder) cloneAuthTemplate(name string) (*birdcfg.Node, bool) {
	refs := u.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: name})
	if len(refs) != 1 {
		return nil, false
	}
	if headInheritanceProblem(statementWords(refs[0].node), true) != "" {
		return nil, false
	}
	if _, found := protocolIncludeSpan(refs[0].node); found {
		return nil, false
	}
	return refs[0].node, true
}

func authStatementSpan(node *birdcfg.Node, method string) (birdcfg.Span, bool) {
	for _, child := range node.Body {
		words := statementWords(child)
		if len(words) == 2 && words[0] == "authentication" && words[1] == method {
			return child.Span, true
		}
	}
	return birdcfg.Span{}, false
}

// Only a lone quoted literal can be cut without taking the rest of the statement with
// it.
func statementHasQuotedValue(node *birdcfg.Node) bool {
	tokens := statementTokens(node)
	return len(tokens) == 2 && tokens[1].Kind == birdcfg.TokenString
}

// An edit outside the span or one overlapping its predecessor is refused instead of
// silently dropping the bytes between the edits.
func splicedCopy(src string, span birdcfg.Span, edits []birdcfg.Edit) (string, bool) {
	slices.SortStableFunc(edits, func(a, b birdcfg.Edit) int {
		return cmp.Compare(a.Span.Start.Offset, b.Span.Start.Offset)
	})
	var out strings.Builder
	cursor := span.Start.Offset
	for _, edit := range edits {
		if edit.Span.Start.Offset < cursor || edit.Span.End.Offset > span.End.Offset {
			return "", false
		}
		out.WriteString(src[cursor:edit.Span.Start.Offset])
		out.WriteString(edit.Text)
		cursor = edit.Span.End.Offset
	}
	out.WriteString(src[cursor:span.End.Offset])
	return out.String(), true
}

// Each is one literal so a message read in the UI greps back to its origin.
const (
	reasonCloneSourceTemplate = "the name belongs to a template bgp block; birdy clones protocol bgp blocks"
	reasonCloneStandalone     = "the block declares from no template bgp block; birdy clones only blocks that follow a template"
	reasonCloneInclude        = "the block contains an include, whose statements BIRD splices in where it stands; a copy neither rewrites them nor cuts their secrets out"
	reasonCloneKeys           = "the block carries TCP-AO key material, whose secret a copy would share"
	reasonCloneMD5Password    = "the block or its template authenticates with MD5, which BIRD pairs with the password the copy leaves out"
	reasonCloneAuthUnknown    = "birdy cannot read the authentication of the block or its template in full, so a copy cannot tell whether leaving the password out breaks MD5"
	reasonCloneNoNeighbor     = "the block states no neighbor statement of its own, so the copy has no address to rewrite"
	reasonCloneNeighborShape  = "the neighbor statement names its address in a form the copy cannot rewrite"
	reasonCloneSecretForm     = "the password statement is not one quoted literal, so the copy cannot leave the secret out"
	reasonCloneExtraField     = "a clone carries only its source, its name and its neighbor address; every other field would be written twice"
	reasonCloneCopySpan       = "the copied block cannot be cut from the config exactly, so nothing is written"
)
