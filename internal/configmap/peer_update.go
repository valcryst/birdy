package configmap

import (
	"strconv"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

const sourceAddressField = "source address"

// valueOption is one peer or channel option birdy writes as "key value;".
type valueOption struct {
	field string
	key   []string
	kind  valueKind
	value *string
}

// switchOption is one peer option birdy writes as "key;" and turns off by removing
// the statement.
type switchOption struct {
	kind  PeerSwitch
	value *bool
}

// switchStatement pairs one switch statement of the block with its parsed form,
// so the updater edits the node and reads the same shape the peer form does.
type switchStatement struct {
	node *birdcfg.Node
	form PeerSwitchStatement
}

// peerUpdate is one peer or template block a draft changes.
type peerUpdate struct {
	builder  *draftBuilder
	ref      blockRef
	object   string
	template string
}

func (u *draftBuilder) applyPeers(peers []PeerDraft) {
	for _, draft := range peers {
		switch draft.Kind {
		case ChangeCreate:
			u.createPeer(draft)
		case ChangeUpdate:
			u.updatePeer(draft)
		case ChangeDelete:
			u.deletePeer(draft)
		default:
			u.block("peer "+draft.Name, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

// peerRef returns the block a draft names: a protocol bgp, or a template bgp when
// the config has no peer of that name. Both carry a name a draft can address, and
// a name that means both is refused instead of guessed at.
func (u *draftBuilder) peerRef(name string) (blockRef, bool) {
	object := "peer " + name
	peers := u.index.blocks(declaration{kind: declareProtocol, proto: "bgp", name: name})
	templates := u.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: name})
	switch {
	case len(peers) == 1 && len(templates) == 0:
		return peers[0], true
	case len(peers) == 0 && len(templates) == 1:
		return templates[0], true
	case len(peers) == 1 && len(templates) == 1:
		u.block(object, "", reasonPeerAmbiguous, birdcfg.Span{})
	case len(peers) == 0 && len(templates) == 0:
		u.block(object, "", reasonPeerMissing, birdcfg.Span{})
	default:
		u.block(object, "", reasonNameDuplicate, firstBlockSpan(peers, templates))
	}
	return blockRef{}, false
}

func (u *draftBuilder) updatePeer(draft PeerDraft) {
	object := "peer " + draft.Name
	if !u.claim("peer:"+draft.Name, object, "") {
		return
	}
	if draft.Template != "" || draft.LocalAS != nil || draft.CloneSource != nil {
		u.block(object, "", reasonUpdateCreateField, birdcfg.Span{})
		return
	}
	if !peerDraftHasFields(draft) {
		u.block(object, "", reasonUpdateEmpty, birdcfg.Span{})
		return
	}
	ref, ok := u.peerRef(draft.Name)
	if !ok {
		return
	}
	peer := peerUpdate{builder: u, ref: ref, object: object, template: peerTemplate(ref)}
	peer.applyNeighbor(draft)
	peer.applyOptions(draft)
	peer.applyChannels(draft.Channels)
}

func (u *draftBuilder) deletePeer(draft PeerDraft) {
	object := "peer " + draft.Name
	if !u.claim("peer:"+draft.Name, object, "") {
		return
	}
	if peerDraftHasFields(draft) {
		u.block(object, "", reasonDeleteField, birdcfg.Span{})
		return
	}
	ref, ok := u.peerRef(draft.Name)
	if !ok {
		return
	}
	if u.index.usedByAnother(draft.Name) {
		u.block(object, "", reasonNameInUse, ref.node.Span)
		return
	}
	u.edits = append(u.edits, deleteStatement(ref))
}

// peerTemplate is the template a block declares from, empty for a peer without one
// and for a template block, which declares from none.
func peerTemplate(ref blockRef) string {
	_, template, _ := bgpIdentity(ref.node, ref.node.Kind == birdcfg.NodeTemplate)
	return template
}

// peerDraftHasFields reports a draft that states a value beside its peer's name. A
// clone source counts too: only a create writes one, so an update or a delete that
// carried it would drop it without a word.
func peerDraftHasFields(draft PeerDraft) bool {
	return draft.CloneSource != nil || draft.Neighbor != nil || draft.LocalAS != nil || draft.RemoteAS != nil ||
		draft.SourceAddress != nil || draft.Password != nil || draft.Multihop != nil ||
		draft.Passive != nil || draft.BFD != nil || draft.RRClient != nil ||
		draft.TTLSecurity != nil || len(draft.Channels) != 0
}

func (p *peerUpdate) applyOptions(draft PeerDraft) {
	if draft.Password != nil && !p.passwordWritable() {
		return
	}
	for _, option := range peerValueOptions(draft) {
		switch {
		case option.value == nil:
		case option.field == sourceAddressField:
			p.setSourceAddress(option)
		default:
			p.setValueOption(option)
		}
	}
	for _, option := range peerSwitchOptions(draft) {
		if option.value != nil {
			p.setSwitch(option)
		}
	}
}

func (p *peerUpdate) passwordWritable() bool {
	reason := p.builder.authFormRefusal(p.ref.node, p.template)
	if reason == "" {
		return true
	}
	p.builder.block(p.object, "password", reason, p.ref.node.Span)
	return false
}

// applyNeighbor rewrites the address and the AS of the one statement they share. The
// two values are edited where they stand, so the AS keeps its spelling when only the
// address changes; an AS that names a symbol is refused instead of being replaced by
// a number the config never had.
func (p *peerUpdate) applyNeighbor(draft PeerDraft) {
	if draft.Neighbor == nil && draft.RemoteAS == nil {
		return
	}
	nodes := p.localStatements([]string{"neighbor"})
	switch len(nodes) {
	case 0:
		p.builder.block(p.object, "neighbor", reasonNeighborInherited, p.ref.node.Span)
		return
	case 1:
	default:
		p.builder.block(p.object, "neighbor", reasonDuplicateOption, nodes[1].Span)
		return
	}
	tokens := statementTokens(nodes[0])
	if len(tokens) != 4 || tokens[2].Text != "as" {
		p.builder.block(p.object, "neighbor", reasonNeighborExtra, nodes[0].Span)
		return
	}
	if !p.neighborAddress(draft.Neighbor, tokens[1].Span) {
		return
	}
	p.neighborAS(draft.RemoteAS, tokens[3])
}

func (p *peerUpdate) neighborAddress(address *string, span birdcfg.Span) bool {
	if address == nil {
		return true
	}
	if problem := validateDraftValue(valueAddress, *address); problem != "" {
		p.builder.block(p.object, "neighbor", problem, birdcfg.Span{})
		return false
	}
	p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: span, Text: *address})
	return true
}

// neighborAS replaces the AS token only when it is a number: a symbolic AS is a
// reference to a define, and birdy's model carries the AS as a number.
func (p *peerUpdate) neighborAS(remoteAS *int64, token birdcfg.Token) {
	if remoteAS == nil {
		return
	}
	if token.Kind != birdcfg.TokenNumber {
		p.builder.block(p.object, "remote as", reasonRemoteAS, token.Span)
		return
	}
	text := numberText(remoteAS)
	if problem := validateDraftValue(valueNumber, *text); problem != "" {
		p.builder.block(p.object, "remote as", problem, token.Span)
		return
	}
	p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: token.Span, Text: *text})
}

// A derived session can inherit authentication from its template.
func (u *draftBuilder) authFormRefusal(block *birdcfg.Node, template string) string {
	if reason := authStatementsRefusal(block); reason != "" {
		return reason
	}
	if template == "" {
		return ""
	}
	refs := u.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: template})
	if len(refs) != 1 {
		return ""
	}
	return authStatementsRefusal(refs[0].node)
}

// BIRD pairs a plain password with MD5, not a TCP-AO key block.
func authStatementsRefusal(node *birdcfg.Node) string {
	if node == nil {
		return ""
	}
	for _, child := range node.Body {
		words := statementWords(child)
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "keys":
			return reasonAuthKeys
		case "authentication":
			if len(words) != 2 || words[1] != "md5" {
				return reasonAuthType
			}
		}
	}
	return ""
}

// peerValueOptions lists the peer options birdy writes as one value statement, in
// the order a created block writes them.
func peerValueOptions(draft PeerDraft) []valueOption {
	return []valueOption{
		{field: sourceAddressField, key: []string{"source", "address"}, kind: valueAddress, value: draft.SourceAddress},
		{field: "password", key: []string{"password"}, kind: valueQuoted, value: draft.Password},
		{field: "multihop", key: []string{"multihop"}, kind: valueNumber, value: numberText(draft.Multihop)},
	}
}

// peerSwitchOptions lists the peer switches birdy writes as a bare statement. Each
// is off by default in BIRD, so removing the statement turns it off.
func peerSwitchOptions(draft PeerDraft) []switchOption {
	return []switchOption{
		{kind: PeerSwitchPassive, value: draft.Passive},
		{kind: PeerSwitchBFD, value: draft.BFD},
		{kind: PeerSwitchRRClient, value: draft.RRClient},
		{kind: PeerSwitchTTLSecurity, value: draft.TTLSecurity},
	}
}

// numberText spells a draft number as the config spells it, and nil when the draft
// leaves the option alone.
func numberText(value *int64) *string {
	if value == nil {
		return nil
	}
	text := strconv.FormatInt(*value, 10)
	return &text
}

// optionText renders one value option as a statement, or names why the draft value
// cannot stand in the config.
func (o valueOption) optionText() (string, string) {
	if problem := validateDraftValue(o.kind, *o.value); problem != "" {
		return "", problem
	}
	return statementFromWords(o.key...) + " " + renderedValue(o.kind, *o.value) + ";", ""
}

func statementFromWords(words ...string) string {
	text := ""
	for at, word := range words {
		if at != 0 {
			text += " "
		}
		text += word
	}
	return text
}

func (p *peerUpdate) setValueOption(option valueOption) {
	statement, problem := option.optionText()
	if problem != "" {
		p.builder.block(p.object, option.field, problem, birdcfg.Span{})
		return
	}
	statements := p.localStatements(option.key)
	switch len(statements) {
	case 0:
		p.builder.insertStatement(p.ref, statement, p.object, option.field)
	case 1:
		if !statementHasShape(statements[0], len(option.key)+1) {
			p.builder.block(p.object, option.field, reasonOptionShape, statements[0].Span)
			return
		}
		p.rewrite(statements[0], statement, option.field)
	default:
		p.builder.block(p.object, option.field, reasonDuplicateOption, statements[1].Span)
	}
}

// setSourceAddress edits the address of a "local IP ..." statement in place, because
// BIRD stores it in the same field as "source address" and a second statement would
// leave two spellings of one setting. Only the address token changes, so an AS or port
// on that statement survives.
func (p *peerUpdate) setSourceAddress(option valueOption) {
	var addresses []birdcfg.Token
	for _, node := range p.localStatements([]string{"local"}) {
		for _, token := range statementTokens(node)[1:] {
			if token.Kind == birdcfg.TokenIPv4 || token.Kind == birdcfg.TokenIPv6 {
				addresses = append(addresses, token)
			}
		}
	}
	if len(addresses) == 0 {
		p.setValueOption(option)
		return
	}
	if len(addresses) > 1 || len(p.localStatements(option.key)) != 0 {
		p.builder.block(p.object, option.field, reasonDuplicateOption, addresses[0].Span)
		return
	}
	if problem := validateDraftValue(option.kind, *option.value); problem != "" {
		p.builder.block(p.object, option.field, problem, addresses[0].Span)
		return
	}
	p.builder.edits = append(p.builder.edits, birdcfg.Edit{Span: addresses[0].Span, Text: *option.value})
}

// rewrite replaces one statement of the block with the text the draft asks for. The
// statement's indentation and a comment on its line stay where they are, because
// neither is part of its span.
func (p *peerUpdate) rewrite(node *birdcfg.Node, statement, field string) {
	ref := blockRef{file: p.ref.file, node: node}
	p.builder.replaceSpan(ref, node.Span, statement, p.object, field)
}

func (p *peerUpdate) setSwitch(option switchOption) {
	field := option.kind.Field()
	statements := p.switchStatements(option.kind)
	if len(statements) > 1 {
		p.builder.block(p.object, field, reasonDuplicateOption, statements[1].form.Span)
		return
	}
	if *option.value {
		p.enableSwitch(field, option.kind, statements)
		return
	}
	p.disableSwitch(field, option.kind, statements)
}

// switchStatements returns the block's own statements that set one switch, in
// source order. The classification is the one the form reads, so the statement a
// page shows as the switch is the one the draft edits.
func (p *peerUpdate) switchStatements(kind PeerSwitch) []switchStatement {
	var statements []switchStatement
	for _, child := range p.ref.node.Body {
		form, ok := classifyPeerSwitch(p.ref.source(), child)
		if ok && form.Switch == kind {
			statements = append(statements, switchStatement{node: child, form: form})
		}
	}
	return statements
}

// enableSwitch adds the bare statement unless the block already carries the
// switch in a shape that turns it on: the bare form or a block such as
// "bfd { ... }".
func (p *peerUpdate) enableSwitch(field string, kind PeerSwitch, statements []switchStatement) {
	if len(statements) == 0 {
		p.builder.insertStatement(p.ref, statementFromWords(kind.Key()...)+";", p.object, field)
		return
	}
	if statements[0].form.Shape != PeerSwitchValued {
		return
	}
	p.builder.block(p.object, field, reasonSwitchValue, statements[0].form.Span)
}

// disableSwitch removes the statement that turns the switch on. A switch the
// template sets cannot be turned off from the peer: removing the local statement
// would inherit the template's value instead of disabling the option.
func (p *peerUpdate) disableSwitch(field string, kind PeerSwitch, statements []switchStatement) {
	sets, found := p.templateSwitch(kind)
	if !found {
		p.builder.block(p.object, field, reasonTemplateMissing, birdcfg.Span{})
		return
	}
	if sets {
		p.builder.block(p.object, field, reasonTemplateSetsOption, p.ref.node.Span)
		return
	}
	if len(statements) == 0 {
		return
	}
	ref := blockRef{file: p.ref.file, node: statements[0].node}
	p.builder.edits = append(p.builder.edits, deleteStatement(ref))
}

// templateSwitch reports whether the template the block declares from states one
// of these switches in any shape, and whether the template is in the config at
// all. A declared but missing template leaves the inherited value unknown, so a
// change that depends on it is refused instead of guessed.
func (p *peerUpdate) templateSwitch(kind PeerSwitch) (sets, found bool) {
	if p.template == "" {
		return false, true
	}
	refs := p.builder.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: p.template})
	if len(refs) != 1 {
		return false, false
	}
	for _, child := range refs[0].node.Body {
		if form, ok := classifyPeerSwitch(refs[0].source(), child); ok && form.Switch == kind {
			return true, true
		}
	}
	return false, true
}

// localStatements returns the block's own statements that set one option, in source
// order. A statement whose words begin with the key belongs to it, so "import
// limit" and "import filter" are found by the word they share.
func (p *peerUpdate) localStatements(key []string) []*birdcfg.Node {
	var statements []*birdcfg.Node
	for _, child := range p.ref.node.Body {
		if wordsStartWith(statementWords(child), key) {
			statements = append(statements, child)
		}
	}
	return statements
}

func firstBlockSpan(refs ...[]blockRef) birdcfg.Span {
	for _, set := range refs {
		if len(set) != 0 {
			return set[0].node.Span
		}
	}
	return birdcfg.Span{}
}
