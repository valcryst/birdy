package configmap

import (
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func (u *draftBuilder) createPeer(draft PeerDraft) {
	object := "peer " + draft.Name
	if !u.claim("peer:"+draft.Name, object, "") {
		return
	}
	if problem := validateDraftValue(valueWord, draft.Name); problem != "" {
		u.block(object, "name", problem, birdcfg.Span{})
		return
	}
	if u.index.declaresName(draft.Name) {
		u.block(object, "", reasonNameTaken, birdcfg.Span{})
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
	u.appendBlock(file, renderPeerBlock(peerHeader(draft), statements, channels))
}

// newPeerStatements renders the statements of a new peer in the order a hand-written
// block keeps them, the neighbor first.
func (u *draftBuilder) newPeerStatements(draft PeerDraft) ([]string, bool) {
	neighbor, ok := u.neighborStatement(draft)
	if !ok {
		return nil, false
	}
	statements := []string{neighbor}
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
			statements = append(statements, statementFromWords(option.key...)+";")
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
	if channel.Family != "ipv4" && channel.Family != "ipv6" {
		u.block("peer "+draft.Name, "channel", reasonChannelFamily, birdcfg.Span{})
		return "", false
	}
	edit := channelEdit{peer: &peerUpdate{builder: u, object: "peer " + draft.Name}, family: channel.Family, readLimit: readLimit}
	if !edit.setFilter("import", channel.Import) {
		return "", false
	}
	if !edit.setFilter("export", channel.Export) {
		return "", false
	}
	if !edit.setLimit(channel.ImportLimit) {
		return "", false
	}
	if len(edit.added) == 0 {
		return channel.Family + ";", true
	}
	return channelBlockText(channel.Family, edit.added, "  "), true
}

func peerHeader(draft PeerDraft) string {
	if draft.Template == "" {
		return "protocol bgp " + draft.Name
	}
	return "protocol bgp " + draft.Name + " from " + draft.Template
}

// renderPeerBlock renders a new protocol bgp block at the top level of its file, in
// the two-space style the configs of the corpus use.
func renderPeerBlock(header string, statements, channels []string) string {
	var out strings.Builder
	out.WriteString(header + " {\n")
	for _, statement := range statements {
		out.WriteString("  " + statement + "\n")
	}
	for _, channel := range channels {
		out.WriteString("  " + channel + "\n")
	}
	out.WriteString("}")
	return out.String()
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
