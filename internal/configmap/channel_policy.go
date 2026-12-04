package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// PolicyIssue names why the effective policy of one channel direction is not a
// single "all", "none" or "filter NAME" statement birdy can rewrite.
type PolicyIssue uint8

const (
	// PolicyIssueNone means the direction states no policy or exactly one modeled form.
	PolicyIssueNone PolicyIssue = iota

	// PolicyIssueUnmodeled is a policy statement in a form birdy does not model,
	// such as "import where ...".
	PolicyIssueUnmodeled

	// PolicyIssueInline is a filter body written inside the channel.
	PolicyIssueInline

	// PolicyIssueDuplicate means the direction carries more than one policy statement.
	PolicyIssueDuplicate

	// PolicyIssueIncluded means an include inside the channel, its peer or its
	// template may state or change the policy; birdy does not read into it.
	PolicyIssueIncluded
)

// PolicyBlock is the verdict for one channel direction. It is decided on tokens,
// so a comment between the words of a statement changes nothing, and "limit",
// "keep filtered" and "table" statements never count as policy. When the channel
// states a policy statement itself, that one decides; otherwise the template's
// does, and Construct.Origin is OriginInherited with Construct.InheritedFrom
// naming the template. Construct is the statement behind a non-None Issue.
type PolicyBlock struct {
	Issue     PolicyIssue
	Construct UnsupportedConstruct

	// stated is what lets a channel's own statement mask the template's, even
	// when that statement is a clean one.
	stated bool

	// subprefix survives a channel's own export statement, see directionStatement.
	subprefix bool
}

type directionForm uint8

const (
	formNotPolicy directionForm = iota
	formModeled
	formInline
	formUnmodeled
)

// directionStatement is the one reading of an import or export statement that
// both the projection and the updater use, so they cannot disagree about what a
// statement sets. filter is meaningful for formModeled and formInline only.
type directionStatement struct {
	direction string
	form      directionForm
	filter    ChannelFilter

	// subprefix marks "export in PREFIX ...": BIRD keeps that prefix as a field
	// of its own, so a later "export all" replaces the filter but not the prefix.
	subprefix bool
}

// PolicyBlockFor returns the verdict of "import" or "export"; any other word
// yields the zero PolicyBlock.
func (c Channel) PolicyBlockFor(direction string) PolicyBlock {
	switch direction {
	case "import":
		return c.ImportPolicy
	case "export":
		return c.ExportPolicy
	}
	return PolicyBlock{}
}

// classifyDirectionStatement tells the statements that set a direction's policy
// from the ones that only sit beside it. The words after the key decide, never
// the source text, which may carry comments.
func classifyDirectionStatement(node *birdcfg.Node) directionStatement {
	words := statementWords(node)
	if len(words) == 0 || (words[0] != "import" && words[0] != "export") {
		return directionStatement{}
	}
	statement := directionStatement{direction: words[0], form: formUnmodeled}
	if len(words) < 2 {
		return statement
	}
	switch words[1] {
	case "limit", "keep", "table":
		statement.form = formNotPolicy
	case "in":
		statement.subprefix = words[0] == "export"
	case "all":
		statement.modeledWhen(node, len(words) == 2, FilterAll, "")
	case "none":
		statement.modeledWhen(node, len(words) == 2, FilterNone, "")
	case "filter":
		statement.classifyFilterWords(node, words)
	}
	return statement
}

func (s *directionStatement) classifyFilterWords(node *birdcfg.Node, words []string) {
	if len(words) == 2 && node.Braced {
		s.form = formInline
		s.filter = ChannelFilter{Mode: FilterInline, Origin: OriginUnsupported, Reason: reasonInlineFilter, Span: node.Span}
		return
	}
	if len(words) == 3 {
		s.modeledWhen(node, true, FilterNamed, words[2])
	}
}

func (s *directionStatement) modeledWhen(node *birdcfg.Node, shapeFits bool, mode FilterMode, name string) {
	if !shapeFits || node.Braced {
		return
	}
	s.form = formModeled
	s.filter = ChannelFilter{Mode: mode, Name: name, Origin: OriginLocal, Span: node.Span}
}

// notePolicy records one channel statement in the verdict of its direction.
func (c *Channel) notePolicy(src string, node *birdcfg.Node) {
	if node.Kind == birdcfg.NodeInclude {
		c.hidePolicy(unsupportedOption(src, node, reasonPolicyInclude))
		return
	}
	statement := classifyDirectionStatement(node)
	if statement.form == formNotPolicy {
		return
	}
	block := &c.ImportPolicy
	if statement.direction == "export" {
		block = &c.ExportPolicy
	}
	block.note(src, node, statement)
}

// hidePolicy marks both directions unreliable. stated is set so the verdict
// also wins over a template's statement when the channels are merged.
func (c *Channel) hidePolicy(construct UnsupportedConstruct) {
	for _, block := range []*PolicyBlock{&c.ImportPolicy, &c.ExportPolicy} {
		block.stated = true
		block.Issue = PolicyIssueIncluded
		block.Construct = construct
	}
}

func (b *PolicyBlock) note(src string, node *birdcfg.Node, statement directionStatement) {
	b.subprefix = b.subprefix || statement.subprefix
	if b.stated {
		// An include verdict must survive later statements, a duplicate would be maskable on inheritance.
		if b.Issue != PolicyIssueDuplicate && b.Issue != PolicyIssueIncluded {
			b.Issue = PolicyIssueDuplicate
			b.Construct = unsupportedOption(src, node, reasonDuplicateOption)
		}
		return
	}
	b.stated = true
	switch statement.form {
	case formInline:
		b.Issue = PolicyIssueInline
		b.Construct = unsupportedOption(src, node, reasonInlineFilter)
	case formUnmodeled:
		b.Issue = PolicyIssueUnmodeled
		b.Construct = unsupportedOption(src, node, reasonPolicyForm)
	}
}

// channelPolicy is the effective verdict of one direction of the session's channel
// of a family, the zero PolicyBlock when the session has no such channel.
func (s BGPSession) channelPolicy(family, direction string) PolicyBlock {
	if s.policyHidden != nil {
		return PolicyBlock{Issue: PolicyIssueIncluded, Construct: *s.policyHidden}
	}
	for _, channel := range s.Channels {
		if channel.Family == family {
			return channel.PolicyBlockFor(direction)
		}
	}
	return PolicyBlock{}
}

// inheritPolicy lets an inherited include verdict win over any local statement:
// the included file may restate the direction after the local one. Hidden options
// (e.g. export in prefix) can persist despite a later filter statement.
func inheritPolicy(local, inherited PolicyBlock, template string) PolicyBlock {
	if !inherited.stated {
		return local
	}
	maskedByLocal := local.stated && !(inherited.subprefix && local.Issue == PolicyIssueNone)
	if maskedByLocal && inherited.Issue != PolicyIssueIncluded {
		return local
	}
	out := inherited
	if out.Issue != PolicyIssueNone {
		out.Construct.Origin = OriginInherited
		out.Construct.InheritedFrom = template
	}
	return out
}
