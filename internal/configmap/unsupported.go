package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// UnsupportedKind separates a construct that is a block of its own from one
// statement inside a block birdy does model.
type UnsupportedKind uint8

const (
	// UnsupportedBlock is a block birdy does not model as a whole, e.g. a
	// protocol type, a function or a filter body.
	UnsupportedBlock UnsupportedKind = iota + 1

	// UnsupportedStatement is one statement inside a block birdy models.
	UnsupportedStatement
)

// UnsupportedConstruct is a block or statement birdy's model cannot carry.
// Text is the statement exactly as written, block excluded, and Span covers
// the whole construct, so Span.Start.Line is the line an operator opens.
type UnsupportedConstruct struct {
	Kind UnsupportedKind
	// Keyword is the statement's first token as parsed, so callers need not
	// split Text, which keeps comments and spacing as written.
	Keyword       string
	Text          string
	Reason        string
	Origin        ValueOrigin
	InheritedFrom string
	Span          birdcfg.Span
}

// Reasons name the model gap in the words a form shows beside the construct.
// Each is one literal so a message read in the UI greps back to its origin.
const (
	reasonNotModeled        = "birdy has no model object for this statement"
	reasonNoProtocolModel   = "birdy does not model this protocol type"
	reasonNoLogModel        = "birdy has no log settings in its model"
	reasonNoCLIModel        = "birdy renders its own CLI socket"
	reasonNoTableModel      = "birdy renders its own routing tables"
	reasonFilterCode        = "filter code is never translated into a birdy policy; it stays in the config as written"
	reasonAnonymous         = "birdy's model needs a name for this object; the protocol block has none"
	reasonNoBody            = "the protocol has no block"
	reasonDuplicateOption   = "the option is set more than once in this block"
	reasonLocalAS           = "the local AS is a router-wide setting in birdy, not a session field"
	reasonLocalPort         = "birdy's peer model has no local or remote port"
	reasonNeighborExtra     = "birdy's peer model takes a neighbor address and an AS, not further neighbor sub-options"
	reasonRemoteAS          = "birdy's model stores the remote AS as a number; a symbolic reference is not resolved"
	reasonChannelTable      = "birdy does not model a per-channel or import table"
	reasonInlineFilter      = "an inline filter has no equivalent in birdy's policy model"
	reasonKeepFiltered      = "birdy does not model import keep filtered"
	reasonImportLimitForm   = "birdy reads only a plain number as an import limit; an action, off or a symbol stays as written"
	reasonBFDBlock          = "birdy models BFD timers as peer fields, not as a bfd block"
	reasonRPKIReload        = "birdy does not model the rpki reload option"
	reasonNextHopAddress    = "birdy models next hop self as a switch, not an explicit next hop address"
	reasonRoATable          = "ROA channel bindings are not rewritten"
	reasonStaticRouteShape  = "birdy's static route model needs a prefix and an action"
	reasonStaticAction      = "birdy's static route model takes via, blackhole, drop, unreachable, reject or prohibit"
	reasonStaticExtra       = "birdy's static route model carries only a prefix, an action and a next hop"
	reasonRouteAttributes   = "birdy's static route model has no per-route attributes"
	reasonStaticChannels    = "BIRD's static protocol has one channel; birdy's model has no second one"
	reasonEmptyStatic       = "the static protocol declares no route; birdy's model has only routes"
	reasonTemplateMissing   = "the template this protocol declares from is not defined in the config"
	reasonTemplateDuplicate = "the template this protocol declares from is defined more than once"
	reasonTemplateChain     = "the template this protocol declares from itself declares from another template, which birdy does not resolve"
	reasonTemplateParent    = "this template declares from another template, which birdy does not resolve"
	reasonTemplateHead      = "birdy reads template inheritance only from a head of the form protocol bgp NAME from TEMPLATE"
	reasonPolicyForm        = "birdy rewrites only all, none and filter NAME; this form of the option stays as written"
	reasonPolicyInclude     = "an include in this block may state or change the policy, which birdy does not read"
	reasonSetDefine         = "birdy models a define only when its value is a prefix set, an AS set or a single community"
	reasonCommunityList     = "birdy's community library stores one community per name; a list is not modeled"
	reasonEmptySet          = "an empty set has no entry to classify"
)

// AnonymousProtocol reports the entry that marks a protocol block stating no name, so
// a page that offers a name field does not list it again as a gap in birdy's model.
func (u UnsupportedConstruct) AnonymousProtocol() bool {
	return u.Keyword == "protocol" && u.Reason == reasonAnonymous
}

// unsupportedOption reports one statement of a modeled block.
func unsupportedOption(src string, node *birdcfg.Node, reason string) UnsupportedConstruct {
	return unsupportedConstruct(src, node, UnsupportedStatement, reason)
}

// unsupportedWhole reports a construct that is not part of a modeled block and
// picks its kind from the shape the parser saw.
func unsupportedWhole(src string, node *birdcfg.Node, reason string) UnsupportedConstruct {
	kind := UnsupportedStatement
	if isBlock(src, node) {
		kind = UnsupportedBlock
	}
	return unsupportedConstruct(src, node, kind, reason)
}

func unsupportedConstruct(src string, node *birdcfg.Node, kind UnsupportedKind, reason string) UnsupportedConstruct {
	return UnsupportedConstruct{
		Kind:    kind,
		Keyword: headKey(node),
		Text:    statementText(src, node),
		Reason:  reason,
		Origin:  OriginLocal,
		Span:    node.Span,
	}
}

// inheritedConstructs re-stamps a template's constructs as inherited, so a
// peer's list says where each one actually stands.
func inheritedConstructs(entries []UnsupportedConstruct, template string) []UnsupportedConstruct {
	out := make([]UnsupportedConstruct, 0, len(entries))
	for _, entry := range entries {
		entry.Origin = OriginInherited
		entry.InheritedFrom = template
		out = append(out, entry)
	}
	return out
}
