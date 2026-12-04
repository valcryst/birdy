package configmap

import (
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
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
}

func (p *peerUpdate) applyChannels(drafts []ChannelDraft) {
	for _, draft := range drafts {
		if draft.Family != "ipv4" && draft.Family != "ipv6" {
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
	channel := channelEdit{peer: p, family: draft.Family}
	channel.block, channel.hasBlock = p.localChannel(draft.Family)
	if !channel.setFilter("import", draft.Import) {
		return
	}
	if !channel.setFilter("export", draft.Export) {
		return
	}
	if !channel.setLimit(draft.ImportLimit) {
		return
	}
	channel.write()
}

func (p *peerUpdate) localChannel(family string) (blockRef, bool) {
	for _, child := range p.ref.node.Body {
		if headKey(child) == family {
			return blockRef{file: p.ref.file, node: child}, true
		}
	}
	return blockRef{}, false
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
	if ref.Mode == FilterNamed && !c.peer.builder.resolveFilter(c.peer.object, field, ref.Name) {
		return false
	}
	statement := direction + " " + text + ";"
	switch nodes := c.filterStatements(direction); len(nodes) {
	case 0:
		c.added = append(c.added, statement)
	case 1:
		if isBlock(c.block.source(), nodes[0]) {
			c.peer.builder.block(c.peer.object, field, reasonInlineFilter, nodes[0].Span)
			return false
		}
		c.peer.rewrite(nodes[0], statement, field)
	default:
		c.peer.builder.block(c.peer.object, field, reasonDuplicateOption, nodes[1].Span)
		return false
	}
	return true
}

func (c *channelEdit) filterStatements(direction string) []*birdcfg.Node {
	if !c.hasBlock {
		return nil
	}
	var nodes []*birdcfg.Node
	for _, child := range c.block.node.Body {
		if headKey(child) == direction && isFilterOption(c.block.source(), child) {
			nodes = append(nodes, child)
		}
	}
	return nodes
}

// isFilterOption tells the filter reference apart from the import statements
// beside it, "import limit" and "import keep filtered".
func isFilterOption(src string, node *birdcfg.Node) bool {
	words := statementWords(node)
	if len(words) < 2 {
		return false
	}
	switch words[1] {
	case "all", "none":
		return len(words) == 2
	case "filter":
		return true
	}
	return false
}

// filterOptionText spells a filter reference the way an option takes it, or names
// why the reference cannot be written.
func filterOptionText(ref ChannelFilterRef) (string, string) {
	switch ref.Mode {
	case FilterAll:
		return filterKeyword("all", ref.Name)
	case FilterNone:
		return filterKeyword("none", ref.Name)
	case FilterNamed:
		if problem := validateDraftValue(valueWord, ref.Name); problem != "" {
			return "", problem
		}
		return "filter " + ref.Name, ""
	}
	return "", reasonChannelFilterRef
}

func filterKeyword(keyword, name string) (string, string) {
	if name != "" {
		return "", reasonChannelFilterRef
	}
	return keyword, ""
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
