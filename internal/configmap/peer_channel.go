package configmap

import (
	"strconv"
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdcfg"
)

// channelEdit is one channel a draft changes: the peer's own block for that family
// when it has one, and the statements the draft adds to it. An added statement is
// either written into the peer's own channel block or, when the peer inherits the
// channel from a template, into a block that overrides only what the draft changes.
type channelEdit struct {
	peer     *peerUpdate
	family   string
	block    blockRef
	hasBlock bool
	added    []string

	// readLimit is the reading position every statement of the channel is
	// written at, see configIndex.statementLimit.
	readLimit int
}

func (p *peerUpdate) applyChannels(drafts []ChannelDraft) {
	for _, draft := range drafts {
		if !channelFamily(draft.Family) {
			p.builder.block(p.object, "channel", reasonChannelFamily, birdcfg.Span{})
			continue
		}
		if !p.builder.claim("channel:"+p.object+"/"+draft.Family, p.object, "channel "+draft.Family) {
			continue
		}
		p.applyChannel(draft)
	}
}

func (p *peerUpdate) applyChannel(draft ChannelDraft) {
	if draft.ImportKeepFiltered {
		p.builder.block(p.object, "channel "+draft.Family, reasonUpdateCreateField, birdcfg.Span{})
		return
	}
	channel := channelEdit{peer: p, family: draft.Family, readLimit: p.builder.index.statementLimit(p.ref.node)}
	if draft.conflictsWithRemoval() {
		p.builder.block(p.object, "channel "+draft.Family, reasonRemoveAndSet, birdcfg.Span{})
		return
	}
	blocks := p.localChannels(draft.Family)
	if len(blocks) > 1 {
		p.builder.block(p.object, "channel "+draft.Family, reasonDuplicateOption, blocks[1].node.Span)
		return
	}
	if len(blocks) == 1 {
		channel.block, channel.hasBlock = blocks[0], true
	}
	if draft.Present != nil && !*draft.Present {
		p.removeChannel(channel)
		return
	}
	if !p.builder.directionsWritable(p.object, p.ref.node, draft.Family, draft) {
		return
	}
	if (draft.ImportLimit != nil || draft.RemoveImportLimit) && !p.builder.limitWritable(p.object, p.ref.node, draft.Family) {
		return
	}
	if !channel.setFilter("import", draft.Import) || !channel.setFilter("export", draft.Export) ||
		!channel.setLimit(draft.ImportLimit) || !channel.removeOptions(draft) {
		return
	}
	if draft.Present != nil && *draft.Present && !channel.hasBlock && len(channel.added) == 0 {
		p.builder.insertStatement(p.ref, draft.Family+";", p.object, "channel "+draft.Family)
		return
	}
	channel.write()
}

func (p *peerUpdate) removeChannel(channel channelEdit) {
	if p.inheritsChannel(channel.family) {
		p.builder.block(p.object, "channel "+channel.family, "remove the channel from its template to disable it", p.ref.node.Span)
		return
	}
	if channel.hasBlock {
		p.builder.edits = append(p.builder.edits, deleteStatement(channel.block))
	}
}

func (p *peerUpdate) inheritsChannel(family string) bool {
	for _, template := range p.builder.projection.PeerTemplates {
		if template.Name != p.template {
			continue
		}
		for _, channel := range template.Channels {
			if channel.Family == family {
				return true
			}
		}
	}
	return false
}

func (d ChannelDraft) conflictsWithRemoval() bool {
	return (d.RemoveImport && d.Import != nil) || (d.RemoveExport && d.Export != nil) ||
		(d.RemoveImportLimit && d.ImportLimit != nil)
}

// removeOptions deletes the statements the draft takes out of the channel's own
// block. Setting and removing an option are mutually exclusive, so the edits never
// touch the same statement.
func (c *channelEdit) removeOptions(draft ChannelDraft) bool {
	if draft.RemoveImport && !c.removeFilter("import") {
		return false
	}
	if draft.RemoveExport && !c.removeFilter("export") {
		return false
	}
	return !draft.RemoveImportLimit || c.removeLimit()
}

// localChannels returns the peer's blocks for a family. Only a head that is the
// family word alone counts: "ipv4 multicast" and the other variants are channels
// of their own that a unicast draft must never edit.
func (p *peerUpdate) localChannels(family string) []blockRef {
	var blocks []blockRef
	for _, child := range p.ref.node.Body {
		if words := statementWords(child); len(words) == 1 && words[0] == family {
			blocks = append(blocks, blockRef{file: p.ref.file, node: child})
		}
	}
	return blocks
}

// write schedules the statements the draft adds. A peer's own channel block takes
// them one by one; a channel the peer has not written itself becomes a block of its
// own, which overrides the template's options and keeps the rest inherited. A bare
// "ipv4;" channel becomes the block that carries them.
func (c *channelEdit) write() {
	if len(c.added) == 0 {
		return
	}
	indent := bodyIndent(c.peer.ref)
	if !c.hasBlock {
		c.peer.builder.insertStatement(c.peer.ref, channelBlockText(c.family, c.added, indent), c.peer.object, "channel "+c.family)
		return
	}
	if !isBlock(c.block.source(), c.block.node) {
		c.peer.rewrite(c.block.node, channelBlockText(c.family, c.added, indent), "channel "+c.family)
		return
	}
	for _, statement := range c.added {
		c.peer.builder.insertStatement(c.block, statement, c.peer.object, "channel "+c.family)
	}
}

// channelBlockText renders a channel block whose first line the caller indents. The
// statement lines and the closing brace carry the channel's own indentation
// themselves, which keeps a caller that only indents the first line correct.
func channelBlockText(family string, statements []string, indent string) string {
	var out strings.Builder
	out.WriteString(family + " {\n")
	for _, statement := range statements {
		out.WriteString(indent + "  " + statement + "\n")
	}
	out.WriteString(indent + "};")
	return out.String()
}

// setFilter writes one direction of a channel: the option that names a filter, not
// the "import limit" or "import keep filtered" statement beside it.
func (c *channelEdit) setFilter(direction string, ref *ChannelFilterRef) bool {
	if ref == nil {
		return true
	}
	field := c.family + " " + direction
	text, problem := filterOptionText(*ref)
	if problem != "" {
		c.peer.builder.block(c.peer.object, field, problem, birdcfg.Span{})
		return false
	}
	if ref.Mode == FilterNamed && !c.peer.builder.resolveFilter(filterBinding{
		object: c.peer.object, field: field, name: ref.Name, family: c.family, direction: direction, limit: c.readLimit,
	}) {
		return false
	}
	statement := direction + " " + text + ";"
	if nodes := c.policyStatements(direction); len(nodes) != 0 {
		c.peer.rewrite(nodes[0], statement, field)
		return true
	}
	c.added = append(c.added, statement)
	return true
}

// directionsWritable checks the directions a draft changes, and only those: the
// peer's template chain has to resolve, and the statement BIRD applies, the
// channel's own or the template's, has to be a plain all, none or filter NAME.
// An override written on a guess could contradict what the config says elsewhere.
// A create passes the template's node, whose statement BIRD applies or merges with
// the new one.
func (u *draftBuilder) directionsWritable(object string, node *birdcfg.Node, family string, draft ChannelDraft) bool {
	writable := true
	if draft.Import != nil || draft.RemoveImport {
		writable = u.policyWritable(object, node, family, "import") && writable
	}
	if draft.Export != nil || draft.RemoveExport {
		writable = u.policyWritable(object, node, family, "export") && writable
	}
	return writable
}

// policyWritable applies the one rule an edit and a create share: the policy BIRD
// ends up with for a direction, read from the projection of the block that supplies
// it, has to be a plain all, none or filter NAME.
func (u *draftBuilder) policyWritable(object string, node *birdcfg.Node, family, direction string) bool {
	field := family + " " + direction
	session, ok := u.projectedSession(node)
	if !ok {
		u.block(object, field, reasonBlockNoBody, node.Span)
		return false
	}
	if session.InheritanceProblem != "" {
		u.block(object, field, session.InheritanceProblem, session.Span)
		return false
	}
	if verdict := session.channelPolicy(family, direction); verdict.Issue != PolicyIssueNone {
		u.block(object, field, verdict.Construct.Reason, verdict.Construct.Span)
		return false
	}
	return true
}

// limitWritable refuses an import limit write over a limit birdy can see and would
// have to shorten, see BGPSession.ImportLimitProblem.
func (u *draftBuilder) limitWritable(object string, node *birdcfg.Node, family string) bool {
	session, ok := u.projectedSession(node)
	if !ok {
		u.block(object, family+" import limit", reasonBlockNoBody, node.Span)
		return false
	}
	if reason, span := session.ImportLimitProblem(family); reason != "" {
		u.block(object, family+" import limit", reason, span)
		return false
	}
	return true
}

// policyStatements returns the statements of the channel's own block that set the
// direction's policy; policyWritable has already ruled out every form but one
// plain statement.
func (c *channelEdit) policyStatements(direction string) []*birdcfg.Node {
	if !c.hasBlock {
		return nil
	}
	var nodes []*birdcfg.Node
	for _, child := range c.block.node.Body {
		if statement := classifyDirectionStatement(child); statement.direction == direction && statement.form != formNotPolicy {
			nodes = append(nodes, child)
		}
	}
	return nodes
}

// filterOptionText returns the option text of a filter reference, or names why
// the reference cannot be written.
func filterOptionText(ref ChannelFilterRef) (string, string) {
	switch ref.Mode {
	case FilterNamed:
		if problem := validateDraftValue(valueWord, ref.Name); problem != "" {
			return "", problem
		}
	case FilterAll, FilterNone:
		if ref.Name != "" {
			return "", reasonChannelFilterRef
		}
	default:
		return "", reasonChannelFilterRef
	}
	return ref.CanonicalText(), ""
}

// setLimit writes the channel's import limit. The option takes an action behind the
// number, which birdy does not model, so a statement that carries one is refused
// instead of shortened.
func (c *channelEdit) setLimit(limit *int64) bool {
	if limit == nil {
		return true
	}
	field := c.family + " import limit"
	text := strconv.FormatInt(*limit, 10)
	if problem := validateDraftValue(valueNumber, text); problem != "" {
		c.peer.builder.block(c.peer.object, field, problem, birdcfg.Span{})
		return false
	}
	statement := "import limit " + text + ";"
	switch nodes := c.limitStatements(); len(nodes) {
	case 0:
		c.added = append(c.added, statement)
	case 1:
		if len(statementTokens(nodes[0])) != 3 {
			c.peer.builder.block(c.peer.object, field, reasonOptionShape, nodes[0].Span)
			return false
		}
		c.peer.rewrite(nodes[0], statement, field)
	default:
		c.peer.builder.block(c.peer.object, field, reasonDuplicateOption, nodes[1].Span)
		return false
	}
	return true
}

func (c *channelEdit) limitStatements() []*birdcfg.Node {
	if !c.hasBlock {
		return nil
	}
	var nodes []*birdcfg.Node
	for _, child := range c.block.node.Body {
		if words := statementWords(child); len(words) >= 2 && words[0] == "import" && words[1] == "limit" {
			nodes = append(nodes, child)
		}
	}
	return nodes
}

// removeFilter deletes the channel's own import or export statement. policyWritable
// has already ruled out every form but one plain statement, so no filter code is
// ever deleted.
func (c *channelEdit) removeFilter(direction string) bool {
	field := c.family + " " + direction
	nodes := c.policyStatements(direction)
	if len(nodes) == 0 {
		c.peer.builder.block(c.peer.object, field, reasonRemoveNothing, birdcfg.Span{})
		return false
	}
	if !c.ebgpPolicyRemains(direction) {
		return false
	}
	return c.removeStatement(nodes[0], field)
}

func (c *channelEdit) removeLimit() bool {
	nodes := c.limitStatements()
	if len(nodes) == 0 {
		c.peer.builder.block(c.peer.object, c.family+" import limit", reasonRemoveNothing, birdcfg.Span{})
		return false
	}
	return c.removeStatement(nodes[0], c.family+" import limit")
}

func (c *channelEdit) removeStatement(node *birdcfg.Node, field string) bool {
	ref := blockRef{file: c.peer.ref.file, node: node}
	if carriesComment(ref.source(), node.Span) {
		c.peer.builder.block(c.peer.object, field, reasonCommentInSpan, node.Span)
		return false
	}
	c.peer.builder.edits = append(c.peer.builder.edits, deleteStatement(ref))
	return true
}

// ebgpPolicyRemains refuses to delete a policy statement when the session is
// provably eBGP and no template statement takes its place: BIRD 3 rejects an eBGP
// channel without an explicit policy and has no default to fall back on. Like
// ebgpPolicyStated it speaks only for a session it reads in full; a symbolic AS, an
// include or an unresolved template leave the verdict to the check BIRD runs on the
// candidate.
func (c *channelEdit) ebgpPolicyRemains(direction string) bool {
	p := c.peer
	session, ok := p.builder.projectedSession(p.ref.node)
	if !ok || session.RemoteAS.Origin == OriginUnsupported {
		return true
	}
	remoteAS, err := strconv.ParseInt(session.RemoteAS.Value, 10, 64)
	if err != nil {
		return true
	}
	var template *birdcfg.Node
	var inherited PolicyBlock
	if p.template != "" {
		refs := p.builder.index.blocks(declaration{kind: declareTemplate, proto: "bgp", name: p.template})
		if len(refs) != 1 {
			return true
		}
		templateSession, ok := p.builder.projectedSession(refs[0].node)
		if !ok || templateSession.InheritanceProblem != "" || templateSession.policyHidden != nil {
			return true
		}
		template, inherited = refs[0].node, templateSession.channelPolicy(c.family, direction)
	}
	if !providesEBGP(remoteAS, p.ref.node, template) {
		return true
	}
	if inherited.Issue == PolicyIssueNone && !inherited.stated {
		p.builder.block(p.object, c.family+" "+direction, reasonEBGPPolicyRemoval, birdcfg.Span{})
		return false
	}
	return true
}
