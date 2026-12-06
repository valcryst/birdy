// Package configmap projects a parsed BIRD config onto birdy's model.
// ProjectConfig copies values as written and never resolves them; what the
// model cannot carry is reported with its file and line instead of dropped.
// ReadRouterIdentity resolves the local AS a symbol stands for, because a page
// must show that value rather than the name.
package configmap

import "github.com/valcryst/birdy-ng/internal/birdcfg"

// ValueOrigin says where a projected value stands.
type ValueOrigin uint8

const (
	// OriginLocal marks a value the block itself states.
	OriginLocal ValueOrigin = iota + 1

	// OriginInherited marks a value the peer's template states; Span and
	// InheritedFrom point at that statement in the template file.
	OriginInherited

	// OriginUnsupported marks a value the config states and the model has no
	// field for; Reason says why.
	OriginUnsupported
)

// ModelValue is one model field as the config writes it: the exact source text,
// empty for a switch that stands alone, never resolved or re-formatted.
type ModelValue struct {
	Value         string
	Origin        ValueOrigin
	Span          birdcfg.Span
	Reason        string
	InheritedFrom string
}

// Projection is birdy's model as read from one parsed config. Slices keep
// config order and Unsupported holds every top-level construct no rubric
// carries.
type Projection struct {
	Settings Settings

	Peers         []BGPSession
	PeerTemplates []BGPSession

	Policies    []Policy
	PrefixSets  []PrefixSet
	ASSets      []ASSet
	Communities []Community

	StaticRoutes []StaticRoute
	RPKIServers  []RPKIServer
	BMPStations  []BMPStation

	Unsupported []UnsupportedConstruct
}

// Settings holds the global values birdy models; RouterID is the only one
// today, the rest appears in Unsupported.
type Settings struct {
	RouterID ModelValue
}

// BGPSession is one protocol bgp or template bgp block. It carries the
// effective value of every field, and its unsupported statements keep the
// peer's own before the template's.
type BGPSession struct {
	Name     string
	Template string
	Span     birdcfg.Span

	Neighbor        ModelValue
	RemoteAS        ModelValue
	LocalAS         ModelValue
	SourceAddress   ModelValue
	Interface       ModelValue
	Description     ModelValue
	Disabled        ModelValue
	Multihop        ModelValue
	Passive         ModelValue
	Password        ModelValue
	GracefulRestart ModelValue
	BFD             ModelValue
	GTSM            ModelValue
	RRClient        ModelValue

	Channels    []Channel
	Unsupported []UnsupportedConstruct

	// SwitchStatements are the statements of this block, and once merged of its
	// template, that set a switch birdy writes. The peer's own come first, so a
	// form can tell a local switch from one the template also states.
	SwitchStatements []PeerSwitchStatement

	// InheritanceProblem is empty when the values above are the ones BIRD uses:
	// the session names no template, or exactly one that itself inherits nothing.
	// Otherwise it says why they may be incomplete (template missing, defined
	// twice, itself declared "from" another template, or a head birdy does not
	// read), and a caller that must not write on a guess keeps the session
	// read-only. It is a verdict only; birdy still merges the one named template.
	InheritanceProblem string

	// head keeps the statement's tokens for a template diagnostic, whose text
	// is the protocol's own head.
	head string

	// policyHidden is set when an include directly in the peer or its template
	// may hide a channel or a policy statement; it keeps the channel verdicts
	// unreliable even for a channel the session does not list.
	policyHidden *UnsupportedConstruct

	// localASRepeated is set when the block that supplies the local AS states it more
	// than once. BIRD keeps the last; the model keeps the first, so a form must show
	// neither as the one in effect.
	localASRepeated bool
}

// FilterMode is what a channel's import or export option says.
type FilterMode uint8

const (
	// FilterUnset means the channel does not state this direction.
	FilterUnset FilterMode = iota

	// FilterAll accepts or announces every route.
	FilterAll

	// FilterNone accepts or announces nothing.
	FilterNone

	// FilterNamed refers to a filter block by name.
	FilterNamed

	// FilterInline is a filter body written inside the channel.
	FilterInline
)

// ChannelFilter is a channel's import or export rule. An inline body stays
// unsupported because birdy never translates filter code into a policy.
type ChannelFilter struct {
	Mode          FilterMode
	Name          string
	Origin        ValueOrigin
	Span          birdcfg.Span
	Reason        string
	InheritedFrom string
}

// Channel is one ipv4 or ipv6 channel. A local channel overrides the template's
// options one by one; it does not replace the channel.
type Channel struct {
	Family string
	Span   birdcfg.Span

	Table       ModelValue
	Import      ChannelFilter
	Export      ChannelFilter
	NextHop     ModelValue
	ImportLimit ModelValue

	// ImportPolicy and ExportPolicy judge the effective policy statement of each
	// direction; Import and Export carry the value, these say whether birdy may
	// treat it as the whole truth.
	ImportPolicy PolicyBlock
	ExportPolicy PolicyBlock

	Unsupported []UnsupportedConstruct
}

// Policy is one named filter block. Its body is arbitrary filter code, so it
// stays in the config and is reported as unsupported instead of translated.
type Policy struct {
	Name string
	Span birdcfg.Span
	Body UnsupportedConstruct
	// Text is the body between the braces as the file writes it, so the page that
	// edits a filter shows the code it will replace rather than a rendering of it.
	Text string
}

// SetEntry is one element of a prefix or AS set, exactly as written.
type SetEntry struct {
	Value string
	Span  birdcfg.Span
}

// PrefixSet is a define whose value is a bracketed list of prefixes.
type PrefixSet struct {
	Name    string
	Span    birdcfg.Span
	Entries []SetEntry
}

// ASSet is a define whose value is a bracketed list of AS numbers or ranges.
type ASSet struct {
	Name    string
	Span    birdcfg.Span
	Entries []SetEntry
}

// Community is a define holding a single regular or large community tuple.
type Community struct {
	Name  string
	Span  birdcfg.Span
	Value ModelValue
}

// StaticRoute is one route of a static protocol. birdy's static model has no
// table, so Table is OriginUnsupported when the protocol declares one.
type StaticRoute struct {
	Protocol string
	Family   string
	Table    ModelValue
	Prefix   ModelValue
	Action   ModelValue
	NextHop  ModelValue
	Span     birdcfg.Span

	Unsupported []UnsupportedConstruct
}

// RPKIServer is one protocol rpki block and the RTR endpoint it configures; the
// ROA tables it feeds are rendered by birdy and not modelled.
type RPKIServer struct {
	Name string
	Span birdcfg.Span

	Host    ModelValue
	Port    ModelValue
	Retry   ModelValue
	Refresh ModelValue
	Expire  ModelValue
	// ROA4 and ROA6 are the tables the block's channels fill. A channel that states
	// no table leaves Origin zero: BIRD then fills the first table of that family the
	// config declares, so the name is nowhere in the block.
	ROA4 ModelValue
	ROA6 ModelValue

	Unsupported []UnsupportedConstruct
}

// BMPStation is one protocol bmp block and the collector it streams to.
type BMPStation struct {
	Name string
	Span birdcfg.Span

	Address       ModelValue
	Port          ModelValue
	PrePolicy     ModelValue
	PostPolicy    ModelValue
	TxBufferLimit ModelValue

	Unsupported []UnsupportedConstruct
}
