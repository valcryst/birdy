package configmap

import (
	"slices"
	"strconv"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

func (u *draftBuilder) createPeer(draft PeerDraft) {
	if draft.SetTemplate != nil {
		u.block("peer "+draft.Name, "template", "use Template when creating a peer", birdcfg.Span{})
		return
	}
	if draft.SetName != nil {
		u.block("peer "+draft.Name, "name", "a create has no name to change", birdcfg.Span{})
		return
	}
	if draft.CloneSource != nil {
		u.clonePeer(draft)
		return
	}
	object := "peer " + draft.Name
	if !u.claim("peer:"+draft.Name, object, "") {
		return
	}
	if !u.newNameWritable(object, draft.Name) {
		return
	}
	file, ok := u.peerTargetFile(draft)
	if !ok {
		return
	}
	if draft.Password != nil {
		if reason := u.authFormRefusal(nil, draft.Template); reason != "" {
			u.block(object, "password", reason, birdcfg.Span{})
			return
		}
	}
	statements, ok := u.newPeerStatements(draft)
	if !ok {
		return
	}
	channels, ok := u.newPeerChannels(draft, u.index.endOfFileLimit(file))
	if !ok {
		return
	}
	u.appendBlock(file, renderConfigBlock(peerHeader(draft), slices.Concat(statements, channels)))
}

// newPeerStatements renders the statements of a new peer in the order a hand-written
// block keeps them, the neighbor first.
func (u *draftBuilder) newPeerStatements(draft PeerDraft) ([]string, bool) {
	neighbor, ok := u.neighborStatement(draft)
	if !ok {
		return nil, false
	}
	statements := []string{neighbor}
	if draft.LocalAS != nil {
		statements = append(statements, "local as "+strconv.FormatInt(*draft.LocalAS, 10)+";")
	}
	for _, option := range peerValueOptions(draft) {
		if option.value == nil {
			continue
		}
		text, problem := option.optionText()
		if problem != "" {
			u.block("peer "+draft.Name, option.field, problem, birdcfg.Span{})
			return nil, false
		}
		statements = append(statements, text)
	}
	for _, option := range peerSwitchOptions(draft) {
		if option.value != nil && *option.value {
			statements = append(statements, statementFromWords(option.kind.Key()...)+";")
		}
	}
	return statements, true
}

// neighborStatement renders the one statement a neighbor address and its AS share.
// Both are required: a new peer without a neighbor address has no session.
func (u *draftBuilder) neighborStatement(draft PeerDraft) (string, bool) {
	object := "peer " + draft.Name
	if draft.Neighbor == nil {
		u.block(object, "neighbor", reasonCreateNeedsNeighbor, birdcfg.Span{})
		return "", false
	}
	if problem := validateDraftValue(valueAddress, *draft.Neighbor); problem != "" {
		u.block(object, "neighbor", problem, birdcfg.Span{})
		return "", false
	}
	if draft.RemoteAS == nil {
		u.block(object, "remote as", reasonCreateNeedsRemoteAS, birdcfg.Span{})
		return "", false
	}
	as := strconv.FormatInt(*draft.RemoteAS, 10)
	if problem := validateDraftValue(valueNumber, as); problem != "" {
		u.block(object, "remote as", problem, birdcfg.Span{})
		return "", false
	}
	return "neighbor " + *draft.Neighbor + " as " + as + ";", true
}

func (u *draftBuilder) newPeerChannels(draft PeerDraft, readLimit int) ([]string, bool) {
	channels := make([]string, 0, len(draft.Channels))
	for _, channel := range draft.Channels {
		text, ok := u.newPeerChannel(draft, channel, readLimit)
		if !ok {
			return nil, false
		}
		channels = append(channels, text)
	}
	return channels, true
}

// newPeerChannel renders one channel of a new peer. A channel without options stays
// the bare "ipv4;" declaration, which is how the config states a session that takes
// every default.
func (u *draftBuilder) newPeerChannel(draft PeerDraft, channel ChannelDraft, readLimit int) (string, bool) {
	if !channelFamily(channel.Family) {
		u.block("peer "+draft.Name, "channel", reasonChannelFamily, birdcfg.Span{})
		return "", false
	}
	object := "peer " + draft.Name
	if !u.claim("channel:"+object+"/"+channel.Family, object, "channel "+channel.Family) {
		return "", false
	}
	if !u.newPeerPolicyWritable(draft, channel) {
		return "", false
	}
	if channel.ImportLimit != nil && draft.Template != "" {
		template, ok := u.templateForPeer(draft)
		if !ok {
			return "", false
		}
		if !u.limitWritable(object, template.node, channel.Family) {
			return "", false
		}
	}
	edit := channelEdit{peer: &peerUpdate{builder: u, object: object}, family: channel.Family, readLimit: readLimit}
	if !edit.setFilter("import", channel.Import) {
		return "", false
	}
	if !edit.setFilter("export", channel.Export) {
		return "", false
	}
	if !edit.setLimit(channel.ImportLimit) {
		return "", false
	}
	if channel.ImportKeepFiltered {
		edit.added = append(edit.added, "import keep filtered on;")
	}
	if len(edit.added) == 0 {
		return channel.Family + ";", true
	}
	return channelBlockText(channel.Family, edit.added, "  "), true
}

// newPeerPolicyWritable checks a new channel against the template, whose own
// statements BIRD applies or merges with the new ones. A block without a template
// inherits nothing and is left to the check BIRD runs on the candidate.
func (u *draftBuilder) newPeerPolicyWritable(draft PeerDraft, channel ChannelDraft) bool {
	if draft.Template == "" {
		return true
	}
	template, ok := u.templateForPeer(draft)
	if !ok {
		return false
	}
	object := "peer " + draft.Name
	if !u.directionsWritable(object, template.node, channel.Family, channel) {
		return false
	}
	return draft.LocalAS != nil || u.ebgpPolicyStated(draft, template.node, channel)
}

// ebgpPolicyStated refuses a channel BIRD would reject: on an eBGP session every
// channel needs an import and an export policy, from the draft or the template, and
// there is no default to fall back on. It speaks only when the template is read in
// full and the session is provably eBGP; an include, a chain or a local AS that is
// not a plain number leave the answer to the check BIRD runs on the candidate.
func (u *draftBuilder) ebgpPolicyStated(draft PeerDraft, template *birdcfg.Node, channel ChannelDraft) bool {
	session, ok := u.projectedSession(template)
	if !ok || session.InheritanceProblem != "" || session.policyHidden != nil || draft.RemoteAS == nil {
		return true
	}
	if !providesEBGP(*draft.RemoteAS, template) {
		return true
	}
	object := "peer " + draft.Name
	stated := true
	for _, side := range []struct {
		direction string
		draft     *ChannelFilterRef
	}{{"import", channel.Import}, {"export", channel.Export}} {
		policy := session.channelPolicy(channel.Family, side.direction)
		if side.draft == nil && policy.Issue == PolicyIssueNone && !policy.stated {
			u.block(object, channel.Family+" "+side.direction, reasonEBGPPolicyMissing, birdcfg.Span{})
			stated = false
		}
	}
	return stated
}

// providesEBGP reports whether the local AS the blocks state is a plain number that
// differs from the remote one. The first block that states a local AS decides, so
// the peer goes before its template. A confederation member is interior to BIRD
// whatever the numbers say, so it counts as unknown, like any block whose local AS
// is not one plain number.
func providesEBGP(remoteAS int64, blocks ...*birdcfg.Node) bool {
	local, found := int64(0), false
	for _, block := range blocks {
		if block == nil {
			continue
		}
		number, stated, known := plainLocalAS(block)
		if !known {
			return false
		}
		if stated && !found {
			local, found = number, true
		}
	}
	return found && local != remoteAS
}

// plainLocalAS returns the AS of the block's "local ... as N" statement. known is
// false for a confederation, a second local statement or an AS that is not a plain
// number.
func plainLocalAS(block *birdcfg.Node) (as int64, stated, known bool) {
	for _, child := range block.Body {
		tokens := statementTokens(child)
		words := tokenTexts(tokens)
		switch {
		case len(words) > 0 && words[0] == "confederation":
			return 0, false, false
		case len(words) == 0 || words[0] != "local":
			continue
		}
		at := slices.Index(words, "as")
		if at < 0 {
			continue
		}
		if stated || at+1 >= len(words) || tokens[at+1].Kind != birdcfg.TokenNumber {
			return 0, false, false
		}
		if at+2 < len(words) && words[at+2] != "port" {
			return 0, false, false
		}
		number, err := strconv.ParseInt(words[at+1], 10, 64)
		if err != nil {
			return 0, false, false
		}
		as, stated = number, true
	}
	return as, stated, true
}

func peerHeader(draft PeerDraft) string {
	if draft.Template == "" {
		return "protocol bgp " + draft.Name
	}
	return "protocol bgp " + draft.Name + " from " + draft.Template
}

// peerTargetFile is the file a new peer is appended to: the file that holds the
// template it declares from, or the entry file. Appending to the entry file puts the
// block behind every include, so templates and filters it may name are defined.
func (u *draftBuilder) peerTargetFile(draft PeerDraft) (*birdcfg.File, bool) {
	if draft.Template == "" {
		return u.index.entry(), true
	}
	ref, ok := u.templateForPeer(draft)
	if !ok {
		return nil, false
	}
	return ref.file, true
}

// templateForPeer returns the template bgp block a new peer declares from. A name
// that belongs to a peer instead is refused, because "from" only takes a template.
func (u *draftBuilder) templateForPeer(draft PeerDraft) (blockRef, bool) {
	object := "peer " + draft.Name
	templates := u.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: draft.Template})
	switch len(templates) {
	case 1:
		return templates[0], true
	case 0:
		if len(u.index.blocks(declaration{kind: declareProtocol, proto: "bgp", name: draft.Template})) != 0 {
			u.block(object, "template", reasonTemplateNotBGP, birdcfg.Span{})
			return blockRef{}, false
		}
		u.block(object, "template", reasonTemplateMissing, birdcfg.Span{})
	default:
		u.block(object, "template", reasonNameDuplicate, templates[0].node.Span)
	}
	return blockRef{}, false
}
