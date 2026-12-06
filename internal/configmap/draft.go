package configmap

type ChangeKind uint8

const (
	// ChangeUpdate edits a block in place. A rename is an update: the updater
	// rewrites the head and refuses a name another statement of the config still
	// uses, instead of following references.
	ChangeUpdate ChangeKind = iota + 1
	ChangeCreate
	ChangeDelete
)

// Draft leaves options with nil pointers unchanged.
type Draft struct {
	RouterID *string

	Peers        []PeerDraft
	BGPTemplates []BGPTemplateDraft
	Policies     []PolicyDraft
	PrefixSets   []SetDraft
	ASSets       []SetDraft
	Communities  []CommunityDraft
	StaticRoutes []StaticRouteDraft
	RPKIServers  []RPKIServerDraft
	BMPStations  []BMPStationDraft
}

// PeerDraft rejects removing a switch set by the template: omission would inherit it.
// A new peer goes in the template's file, or in the entry file without a template.
type PeerDraft struct {
	Name string
	Kind ChangeKind

	// SetName renames the declaration head. The updater refuses a name another
	// statement of the config uses: a rename does not follow references.
	SetName *string

	// CloneSource names the protocol bgp block a create copies. Neither the copy's
	// statements nor a secret of the block enter the draft: they are read from the
	// config the draft is applied to, so a clone states no value beyond its name and
	// neighbor.
	CloneSource *string

	Template    string
	SetTemplate *string
	LocalAS     *int64

	Neighbor      *string
	RemoteAS      *int64
	SourceAddress *string
	Password      *string
	Multihop      *int64
	Passive       *bool
	BFD           *bool
	RRClient      *bool
	TTLSecurity   *bool

	Channels []ChannelDraft
}

// BGPTemplateDraft keeps source code separate from the peer option model.
// A create can target a config file; an edit preserves the existing declaration head.
type BGPTemplateDraft struct {
	Name   string
	Kind   ChangeKind
	File   string
	Parent string
	Body   string
}

// ChannelDraft overrides only the requested options of an inherited channel. A
// Remove flag deletes the channel's own statement of that option, so the template's
// value, or BIRD's default, applies again; it is never written as an explicit "off"
// or "none", and a draft that removes and sets the same option is refused.
type ChannelDraft struct {
	Family             string
	Present            *bool
	Import             *ChannelFilterRef
	Export             *ChannelFilterRef
	ImportLimit        *int64
	ImportKeepFiltered bool

	RemoveImport      bool
	RemoveExport      bool
	RemoveImportLimit bool
}

type ChannelFilterRef struct {
	Mode FilterMode
	Name string
}

// CanonicalText spells the reference the way a channel option takes it ("all",
// "none" or "filter NAME"), the text the config is written with and a form shows.
// It does not validate: a mode or name ApplyDraft would refuse is spelled as
// given, and a mode that is no reference yields an empty string.
func (r ChannelFilterRef) CanonicalText() string {
	switch r.Mode {
	case FilterAll:
		return "all"
	case FilterNone:
		return "none"
	case FilterNamed:
		return "filter " + r.Name
	}
	return ""
}

// SetDraft replaces the entry list without allowing a change of set kind.
type SetDraft struct {
	Name    string
	Kind    ChangeKind
	Entries []string
}

type CommunityDraft struct {
	Name  string
	Kind  ChangeKind
	Value string
}

// PolicyDraft writes one named BIRD filter. Body is the statements between the
// block's braces exactly as the operator entered them; a create and an update
// carry one, a delete carries none. File is where a create writes the block and
// keeps the default of the entry file when empty; an update replaces the body
// where the filter already stands.
type PolicyDraft struct {
	Name string
	Kind ChangeKind
	File string
	Body *string

	// Structured marks a body birdy renders rather than one an operator wrote, so a
	// create writes it in front of the file's first protocol or template instead of
	// the file's first statement: it names the sets and helpers declared above it.
	Structured bool
}

type StaticAction uint8

const (
	// StaticRouteVia routes the prefix to NextHop.
	StaticRouteVia StaticAction = iota + 1

	// StaticRouteBlackhole, StaticRouteUnreachable and StaticRouteProhibit
	// discard the prefix without a next hop.
	StaticRouteBlackhole
	StaticRouteUnreachable
	StaticRouteProhibit

	// StaticRouteReject and StaticRouteDrop are BIRD's aliases for unreachable
	// and blackhole. They stand last because a pending draft stores the value,
	// so a new action must not renumber an existing one.
	StaticRouteReject
	StaticRouteDrop
)

// StaticRouteDraft is a requested change to one route of a protocol static
// block. Prefix identifies the route, so an update keeps it and rewrites action
// and next hop; NextHop is required for StaticRouteVia and refused otherwise.
type StaticRouteDraft struct {
	Protocol string
	Kind     ChangeKind
	Prefix   string
	Action   StaticAction
	NextHop  string
}

// RPKIServerDraft is a requested change to a protocol rpki block and its RTR
// endpoint. An unnamed block, which BIRD accepts, is addressed by an empty name
// when it is the only rpki protocol of the config. NewName adds a name to such a
// block; a block that already states one is not renamed. A create needs a name
// and binds the roa4/roa6 tables the config already declares; it writes neither a
// table declaration nor a filter.
type RPKIServerDraft struct {
	Name string
	Kind ChangeKind

	NewName *string

	Host    *string
	Port    *int64
	Retry   *int64
	Refresh *int64
	Expire  *int64

	// ROA4Table and ROA6Table name the table a new block's channel fills. A nil
	// value writes no channel of that family; a create needs at least one of the
	// two, because BIRD refuses a protocol rpki without a channel.
	ROA4Table *string
	ROA6Table *string
}

// BMPStationDraft is a requested change to a protocol bmp block; Name follows
// the same rule as RPKIServerDraft.Name.
type BMPStationDraft struct {
	Name string
	Kind ChangeKind

	Address       *string
	Port          *int64
	TxBufferLimit *int64

	// PrePolicy and PostPolicy are create-only: a new block states the RIB views it
	// monitors, while an update leaves the monitoring statements as written. A false
	// value is written as the statement's absence, which is BIRD's default.
	PrePolicy  *bool
	PostPolicy *bool
}
