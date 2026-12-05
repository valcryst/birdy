package web

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

type adaptivePolicyOption struct {
	Name  string
	Label string
}

// Every binding comes from the config files or the pending draft; the builder
// declares no set, table, filter or community of its own.
type adaptivePolicyBuilderView struct {
	adaptivePolicyFormView

	Direction string

	// A list is empty when the config declares nothing the matching control could
	// bind, which keeps a preset from naming a symbol that does not exist.
	PrefixV4     []adaptivePolicyOption
	PrefixV6     []adaptivePolicyOption
	ASSets       []adaptivePolicyOption
	ROATablesV4  []adaptivePolicyOption
	ROATablesV6  []adaptivePolicyOption
	Communities  []store.CommunityDef
	Presets      []adaptivePolicyOption
	Preset       string
	PresetNotice string

	// The controls of an import policy.
	BogonV4      string
	BogonV6      string
	AcceptOnlyV4 string
	AcceptOnlyV6 string
	OriginASSet  string
	ROV          string
	ROA4         string
	ROA6         string
	ROVLogTag    string
	RejectOwnASN bool
	// It stays zero until the operator enters it; a config whose sessions agree
	// prefills it.
	LocalASN     int64
	BogonASSet   string
	DefaultRoute string
	MinLenV4     int
	MaxLenV4     int
	MinLenV6     int
	MaxLenV6     int
	MaxASPathLen int
	SetLocalPref int64

	// The controls of an export policy.
	AnnounceV4         string
	AnnounceV6         string
	AnnounceEverything bool
	AnnounceDefault    bool

	// Both directions.
	// A textarea list: a preset that names several relationships needs one explicit
	// marker for each, and an export filter permits a route carrying any of them.
	RoleTag               string
	MatchCommunity        string
	AddCommunity          string
	RemoveCommunity       string
	ClearCommunities      bool
	ClearLargeCommunities bool
	DefinitionName        string
	DefinitionValue       string

	// The draft's BIRD text, a named define included.
	Preview string

	bindings adaptivePolicyBindings
	problems []string
}

// adaptivePolicyBindings is what a new filter may name, keyed by symbol. A name
// missing here is one a save refuses, so the form never writes a filter BIRD cannot
// resolve at that place.
type adaptivePolicyBindings struct {
	communities map[string]store.CommunityDef
	prefixSets  map[string]adaptivePolicySet
	asSets      map[string]int
	roaV4       map[string]bool
	roaV6       map[string]bool
	symbols     map[string]adaptivePolicySymbol
}

// adaptivePolicySymbol is one name BIRD holds in its single symbol namespace,
// where a filter and a define cannot share a name.
type adaptivePolicySymbol struct {
	Kind    string
	Pending bool
}

// adaptivePolicySet is one prefix set as a filter can read it: the renderer reads the
// family and whether the set holds an entry, never the prefixes themselves.
type adaptivePolicySet struct {
	Name    string
	Family  string
	Entries int
}

func (s adaptivePolicySet) rendererSet() store.PrefixSet {
	return store.PrefixSet{Name: s.Name, Family: s.Family, Entries: make([]store.PrefixEntry, s.Entries)}
}

// populateAdaptivePolicyBuilder writes no control a preset or a refused save already
// filled.
func populateAdaptivePolicyBuilder(v *adaptivePolicyBuilderView, source adaptiveConfig, pending configmap.Draft) {
	if v.Errs == nil {
		v.Errs = map[string]string{}
	}
	v.IsNew = true
	v.bindings = adaptivePolicyBuilderBindings(source.parsed, pending)
	v.Direction = adaptivePolicyPresetDirection(v.Direction)
	v.Files, v.File = adaptivePolicyBuilderFiles(v.File, source)
	v.Communities = v.bindings.communityDefs()
	v.PrefixV4, v.PrefixV6 = v.bindings.prefixOptions(store.FamilyV4), v.bindings.prefixOptions(store.FamilyV6)
	v.ASSets = v.bindings.asSetOptions()
	v.ROATablesV4, v.ROATablesV6 = v.bindings.roaOptions(v.bindings.roaV4), v.bindings.roaOptions(v.bindings.roaV6)
	v.staged = stagedPolicies(pending)
	if v.LocalASN == 0 {
		v.LocalASN = configmap.ReadRouterIdentity(source.parsed).LocalASN
	}
	v.CanSave = v.Err == "" && v.Why == "" && !v.ReadOnly
}

// The default only fills an empty or unknown choice.
func adaptivePolicyBuilderFiles(chosen string, source adaptiveConfig) ([]adaptivePolicyFile, string) {
	files, fallback := adaptivePolicyFiles(source)
	for _, file := range files {
		if file.Path == chosen {
			return files, chosen
		}
	}
	return files, fallback
}

func adaptivePolicyBuilderBindings(parsed *birdcfg.ParsedConfig, pending configmap.Draft) adaptivePolicyBindings {
	projection := configmap.ProjectConfig(parsed)
	bindings := adaptivePolicyBindings{
		communities: adaptiveBuilderCommunities(projection, pending),
		prefixSets:  adaptiveBuilderPrefixSets(projection.PrefixSets, pending.PrefixSets),
		asSets:      adaptiveBuilderASSets(projection.ASSets, pending.ASSets),
		symbols:     adaptiveBuilderSymbols(projection, parsed, pending),
	}
	bindings.roaV4, bindings.roaV6 = adaptiveBuilderROATables(parsed)
	return bindings
}

// adaptiveBuilderCommunities reads the community defines the config will hold. A
// pending create is a name a filter in the same draft may use: both are written before
// BIRD reads the config.
func adaptiveBuilderCommunities(projection *configmap.Projection, pending configmap.Draft) map[string]store.CommunityDef {
	definitions := make(map[string]store.CommunityDef, len(projection.Communities))
	for _, community := range projection.Communities {
		if definition, ok := adaptiveBuilderCommunityDef(community.Name, community.Value.Value); ok {
			definitions[community.Name] = definition
		}
	}
	for _, draft := range pending.Communities {
		switch draft.Kind {
		case configmap.ChangeDelete:
			delete(definitions, draft.Name)
		case configmap.ChangeCreate, configmap.ChangeUpdate:
			// A staged value that does not parse cannot become a define; the name stays
			// unusable while the change is refused.
			definition, ok := adaptiveBuilderCommunityDef(draft.Name, draft.Value)
			if !ok {
				delete(definitions, draft.Name)
				continue
			}
			definitions[draft.Name] = definition
		}
	}
	return definitions
}

func adaptiveBuilderCommunityDef(name, text string) (store.CommunityDef, bool) {
	value, problem := adaptiveCommunityLiteral(text)
	if problem != "" {
		return store.CommunityDef{}, false
	}
	return adaptiveNamedCommunity(name, value), true
}

func adaptiveNamedCommunity(name string, value store.Community) store.CommunityDef {
	return store.CommunityDef{Name: name, Large: value.Large, A: value.A, B: value.B, C: value.C}
}

func (b adaptivePolicyBindings) communityDefs() []store.CommunityDef {
	definitions := make([]store.CommunityDef, 0, len(b.communities))
	for _, definition := range b.communities {
		definitions = append(definitions, definition)
	}
	slices.SortFunc(definitions, func(a, b store.CommunityDef) int { return strings.Compare(a.Name, b.Name) })
	return definitions
}

// adaptiveBuilderPrefixSets keeps the family each set commits to: a set whose entries
// mix families stays listed with no family, so a control that picks it refuses it
// instead of comparing an IPv4 route against an IPv6 set, which is false on every route
// and disables the check without saying so.
func adaptiveBuilderPrefixSets(projected []configmap.PrefixSet, staged []configmap.SetDraft) map[string]adaptivePolicySet {
	sets := make(map[string]adaptivePolicySet, len(projected))
	for _, set := range projected {
		sets[set.Name] = adaptivePolicySet{
			Name:    set.Name,
			Family:  adaptiveProjectedPrefixFamily(set.Entries),
			Entries: len(set.Entries),
		}
	}
	for _, draft := range staged {
		switch draft.Kind {
		case configmap.ChangeDelete:
			delete(sets, draft.Name)
		case configmap.ChangeCreate, configmap.ChangeUpdate:
			sets[draft.Name] = adaptivePolicySet{
				Name:    draft.Name,
				Family:  adaptivePrefixFamily(draft.Entries),
				Entries: len(draft.Entries),
			}
		}
	}
	return sets
}

func adaptiveBuilderASSets(projected []configmap.ASSet, staged []configmap.SetDraft) map[string]int {
	sets := make(map[string]int, len(projected))
	for _, set := range projected {
		sets[set.Name] = len(set.Entries)
	}
	for _, draft := range staged {
		switch draft.Kind {
		case configmap.ChangeDelete:
			delete(sets, draft.Name)
		case configmap.ChangeCreate, configmap.ChangeUpdate:
			sets[draft.Name] = len(draft.Entries)
		}
	}
	return sets
}

func adaptiveBuilderROATables(parsed *birdcfg.ParsedConfig) (map[string]bool, map[string]bool) {
	roa4, roa6, _ := adaptiveRPKIChannelChoices(parsed)
	// A table the RPKI page refuses to bind is left out: a filter would read whichever
	// of the two names BIRD resolved first.
	return adaptiveBuilderNameSet(roa4), adaptiveBuilderNameSet(roa6)
}

func adaptiveBuilderNameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// adaptiveBuilderSymbols lists every name a new filter or define may not take. The
// pending draft claims the name whether it creates, updates or removes it: the merged
// draft claims it either way, and the update refuses the second change.
func adaptiveBuilderSymbols(projection *configmap.Projection, parsed *birdcfg.ParsedConfig,
	pending configmap.Draft) map[string]adaptivePolicySymbol {
	symbols := make(map[string]adaptivePolicySymbol)
	for _, policy := range projection.Policies {
		symbols[policy.Name] = adaptivePolicySymbol{Kind: "a filter"}
	}
	for _, community := range projection.Communities {
		symbols[community.Name] = adaptivePolicySymbol{Kind: "a community"}
	}
	for _, set := range projection.PrefixSets {
		symbols[set.Name] = adaptivePolicySymbol{Kind: "a prefix set"}
	}
	for _, set := range projection.ASSets {
		symbols[set.Name] = adaptivePolicySymbol{Kind: "an AS set"}
	}
	for _, peer := range projection.Peers {
		symbols[peer.Name] = adaptivePolicySymbol{Kind: "a peer"}
	}
	for _, template := range projection.PeerTemplates {
		symbols[template.Name] = adaptivePolicySymbol{Kind: "a peer template"}
	}
	for _, table := range configmap.TableDeclarations(parsed) {
		symbols[table.Name] = adaptivePolicySymbol{Kind: "a table"}
	}
	adaptiveBuilderPendingSymbols(symbols, pending)
	return symbols
}

func adaptiveBuilderPendingSymbols(symbols map[string]adaptivePolicySymbol, pending configmap.Draft) {
	for _, change := range pending.Policies {
		symbols[change.Name] = adaptivePolicySymbol{Kind: "a filter", Pending: true}
	}
	for _, change := range pending.Communities {
		symbols[change.Name] = adaptivePolicySymbol{Kind: "a community", Pending: true}
	}
	for _, change := range pending.PrefixSets {
		symbols[change.Name] = adaptivePolicySymbol{Kind: "a prefix set", Pending: true}
	}
	for _, change := range pending.ASSets {
		symbols[change.Name] = adaptivePolicySymbol{Kind: "an AS set", Pending: true}
	}
}

func (b adaptivePolicyBindings) prefixOptions(family string) []adaptivePolicyOption {
	options := make([]adaptivePolicyOption, 0, len(b.prefixSets))
	for _, set := range b.prefixSets {
		if set.Family == family {
			options = append(options, adaptivePolicyOption{
				Name:  set.Name,
				Label: adaptiveOptionCountLabel(set.Name, set.Entries, "prefix", "prefixes"),
			})
		}
	}
	adaptiveSortOptions(options)
	return options
}

func (b adaptivePolicyBindings) asSetOptions() []adaptivePolicyOption {
	options := make([]adaptivePolicyOption, 0, len(b.asSets))
	for name, entries := range b.asSets {
		options = append(options, adaptivePolicyOption{
			Name:  name,
			Label: adaptiveOptionCountLabel(name, entries, "entry", "entries"),
		})
	}
	adaptiveSortOptions(options)
	return options
}

func (b adaptivePolicyBindings) roaOptions(tables map[string]bool) []adaptivePolicyOption {
	options := make([]adaptivePolicyOption, 0, len(tables))
	for name := range tables {
		options = append(options, adaptivePolicyOption{Name: name, Label: name})
	}
	adaptiveSortOptions(options)
	return options
}

func adaptiveSortOptions(options []adaptivePolicyOption) {
	slices.SortFunc(options, func(a, b adaptivePolicyOption) int { return strings.Compare(a.Name, b.Name) })
}

func adaptiveOptionCountLabel(name string, count int, singular, plural string) string {
	noun := plural
	if count == 1 {
		noun = singular
	}
	return name + " (" + strconv.Itoa(count) + " " + noun + ")"
}

// adaptivePrefixFamily names the family a list of BIRD patterns commits to, or "" when
// the entries mix families or one is not a prefix at all.
func adaptivePrefixFamily(entries []string) string {
	family := ""
	for _, entry := range entries {
		entryFamily, ok := adaptivePrefixEntryFamily(entry)
		if !ok {
			return ""
		}
		if family != "" && family != entryFamily {
			return ""
		}
		family = entryFamily
	}
	return family
}

func adaptiveProjectedPrefixFamily(entries []configmap.SetEntry) string {
	patterns := make([]string, 0, len(entries))
	for _, entry := range entries {
		patterns = append(patterns, entry.Value)
	}
	return adaptivePrefixFamily(patterns)
}

// adaptivePrefixEntryFamily ignores BIRD's length modifier ("{low,high}" or "+"), which
// a prefix parser would refuse.
func adaptivePrefixEntryFamily(pattern string) (string, bool) {
	if at := strings.IndexAny(pattern, "{+-"); at >= 0 {
		pattern = pattern[:at]
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(pattern))
	if err != nil {
		return "", false
	}
	if prefix.Addr().Is4() {
		return store.FamilyV4, true
	}
	return store.FamilyV6, true
}
