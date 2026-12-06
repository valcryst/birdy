package web

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/valcryst/birdy-ng/internal/birdc"
	"github.com/valcryst/birdy-ng/internal/configmap"
	birdconf "github.com/valcryst/birdy-ng/internal/render"
	"github.com/valcryst/birdy-ng/internal/store"
)

// The renderer's limits, checked first so a refusal lands under its control instead
// of in a rendered-filter error.
const (
	adaptiveBuilderBitsV4    = 32
	adaptiveBuilderBitsV6    = 128
	adaptiveBuilderASPathMax = 255
	adaptiveBuilderLocalPref = 4294967295
	adaptiveBuilderASNMax    = 4294967295
	adaptiveBuilderSymbolMax = 64
)

// One literal, so a sentence read in the UI greps back to its origin.
const adaptiveBuilderEmptyProblem = "This policy would check, change and permit nothing. " +
	"Name a check, a community or, for an export policy, what to announce."

type adaptiveBuilderSetting struct {
	Field   string
	Problem string
	Set     bool
}

// adaptiveBuilderPolicy is the posted form after validation. The renderer takes one
// accept-only set at a time, so each family keeps its own.
type adaptiveBuilderPolicy struct {
	spec    birdconf.StructuredPolicy
	allowV4 *store.PrefixSet
	allowV6 *store.PrefixSet
}

// structuredPolicyDraft reads the posted builder form into the draft it stages. A
// refusal leaves every problem in Errs under its control, so a caller that only shows
// the message still repeats all of them.
func (v *adaptivePolicyBuilderView) structuredPolicyDraft(form url.Values) (configmap.Draft, error) {
	v.Preview = ""
	v.Errs = map[string]string{}
	v.problems = nil
	v.readBuilderIdentity(form)
	// The define is read first because the filters may name it: the updater writes it
	// ahead of them in the same pass.
	definition := v.readBuilderDefinition(form)
	policy := v.readBuilderPolicy(form)
	if err := v.builderRefusal(); err != nil {
		return configmap.Draft{}, err
	}
	if !adaptiveBuilderPolicySelects(policy) {
		v.builderProblem("name", adaptiveBuilderEmptyProblem)
		return configmap.Draft{}, v.builderRefusal()
	}
	filters, err := v.renderBuilderFilters(policy)
	if err != nil {
		return configmap.Draft{}, err
	}
	v.checkBuilderFilterNames(filters)
	v.checkBuilderDefineFilterName(filters)
	if err := v.builderRefusal(); err != nil {
		return configmap.Draft{}, err
	}
	draft, err := adaptiveBuilderDraft(v.File, filters, definition)
	if err != nil {
		return configmap.Draft{}, err
	}
	v.Preview = adaptiveBuilderPreview(filters, definition)
	return draft, nil
}

// readBuilderIdentity checks the name and the file for shape only: a name the config
// or the pending draft already uses is refused once the derived filter names are known.
func (v *adaptivePolicyBuilderView) readBuilderIdentity(form url.Values) {
	v.Direction = strings.TrimSpace(form.Get("direction"))
	if v.Direction == "" {
		v.Direction = store.DirImport
	}
	switch v.Direction {
	case store.DirImport, store.DirExport:
	default:
		v.builderProblem("direction", "Choose import or export.")
	}
	v.Name = strings.TrimSpace(form.Get("name"))
	v.checkBuilderName()
	v.File = strings.TrimSpace(form.Get("file"))
	v.checkBuilderFile()
}

func (v *adaptivePolicyBuilderView) checkBuilderName() {
	switch {
	case v.Name == "":
		v.builderProblem("name", "A policy needs a name.")
	case !birdc.SymbolName(v.Name):
		v.builderProblem("name", "A name is letters, digits and underscores, and does not start with a digit.")
	case len(v.Name) > store.MaxPolicyNameLen:
		v.builderProblem("name", "A name is at most "+strconv.Itoa(store.MaxPolicyNameLen)+
			" characters, so the filter names it derives stay inside BIRD's 64.")
	}
}

func (v *adaptivePolicyBuilderView) checkBuilderFile() {
	if len(v.Files) == 0 {
		v.builderProblem("file", "No file offers a placement for a new filter.")
		return
	}
	for _, file := range v.Files {
		if file.Path == v.File {
			return
		}
	}
	v.builderProblem("file", "Choose a file of this config.")
}

func (v *adaptivePolicyBuilderView) readBuilderPolicy(form url.Values) adaptiveBuilderPolicy {
	policy := adaptiveBuilderPolicy{spec: birdconf.StructuredPolicy{Name: v.Name, Direction: v.Direction}}
	v.readBuilderLimits(form, &policy.spec)
	v.readBuilderASPath(form, &policy.spec)
	v.readBuilderPrefixChecks(form, &policy)
	v.readBuilderValidation(form, &policy.spec)
	v.readBuilderCommunities(form, &policy.spec)
	v.readBuilderAnnouncements(form, &policy)
	// After every rule is known: whether a family needs a ROA table depends on
	// whether the policy covers that family at all.
	v.checkBuilderROVTables(policy.spec)
	v.checkBuilderExportActions(policy.spec)
	v.checkBuilderDirection(policy)
	return policy
}

func (v *adaptivePolicyBuilderView) readBuilderLimits(form url.Values, spec *birdconf.StructuredPolicy) {
	v.readBuilderDefaultRoute(form)
	spec.DefaultRoute = v.DefaultRoute
	v.readBuilderLengths(form)
	spec.MinLenV4, spec.MaxLenV4 = v.MinLenV4, v.MaxLenV4
	spec.MinLenV6, spec.MaxLenV6 = v.MinLenV6, v.MaxLenV6
}

func (v *adaptivePolicyBuilderView) readBuilderASPath(form url.Values, spec *birdconf.StructuredPolicy) {
	// The view keeps the typed value even when it is out of range, so a refused save
	// returns the control filled instead of reset to zero.
	v.MaxASPathLen = int(v.builderNumber(form, "maxAsPathLen", "An AS path limit is a whole number."))
	spec.MaxASPathLen = v.MaxASPathLen
	v.checkBuilderUnsigned("maxAsPathLen", int64(v.MaxASPathLen), adaptiveBuilderASPathMax,
		"An AS path limit is 0..255; 0 leaves it unchecked.")
	v.SetLocalPref = v.builderNumber(form, "setLocalPref", "A local preference is a whole number.")
	spec.SetLocalPref = v.SetLocalPref
	v.checkBuilderUnsigned("setLocalPref", v.SetLocalPref, adaptiveBuilderLocalPref,
		"A local preference is 0..4294967295; 0 leaves it alone.")
	v.LocalASN = v.builderNumber(form, "localASN", "Our AS number is a whole number.")
	v.RejectOwnASN = form.Get("rejectOwnAsn") == "on"
	v.checkBuilderUnsigned("localASN", v.LocalASN, adaptiveBuilderASNMax, "Our AS number is 1..4294967295.")
	if v.RejectOwnASN && v.LocalASN == 0 {
		v.builderProblem("localASN", "The loop check needs our AS number.")
	}
	spec.LocalASN, spec.RejectOwnASN = v.LocalASN, v.RejectOwnASN
}

func (v *adaptivePolicyBuilderView) readBuilderDefaultRoute(form url.Values) {
	v.DefaultRoute = strings.TrimSpace(form.Get("defaultRoute"))
	switch v.DefaultRoute {
	case "off":
		// The native select spells "no choice" as off; the renderer leaves an empty
		// mode to the other policies in the chain.
		v.DefaultRoute = ""
	case "", store.DefaultReject, store.DefaultAccept, store.DefaultOnly:
	default:
		v.builderProblem("defaultRoute",
			"Choose reject, accept or only, or leave the default route to the other policies.")
	}
}

func (v *adaptivePolicyBuilderView) readBuilderLengths(form url.Values) {
	v.MinLenV4 = int(v.builderNumber(form, "minLenV4", "A prefix length is a whole number."))
	v.MaxLenV4 = int(v.builderNumber(form, "maxLenV4", "A prefix length is a whole number."))
	v.MinLenV6 = int(v.builderNumber(form, "minLenV6", "A prefix length is a whole number."))
	v.MaxLenV6 = int(v.builderNumber(form, "maxLenV6", "A prefix length is a whole number."))
	v.checkBuilderLengthPair("lenV4", v.MinLenV4, v.MaxLenV4, adaptiveBuilderBitsV4)
	v.checkBuilderLengthPair("lenV6", v.MinLenV6, v.MaxLenV6, adaptiveBuilderBitsV6)
}

func (v *adaptivePolicyBuilderView) checkBuilderLengthPair(field string, minLen, maxLen, bits int) {
	switch {
	case minLen < 0 || maxLen < 0 || minLen > bits || maxLen > bits:
		v.builderProblem(field, "Prefix lengths are 0.."+strconv.Itoa(bits)+".")
	case maxLen != 0 && minLen > maxLen:
		v.builderProblem(field, "The shortest prefix length must not exceed the longest.")
	}
}

func (v *adaptivePolicyBuilderView) readBuilderPrefixChecks(form url.Values, policy *adaptiveBuilderPolicy) {
	v.BogonV4 = strings.TrimSpace(form.Get("bogonV4"))
	v.BogonV6 = strings.TrimSpace(form.Get("bogonV6"))
	v.AcceptOnlyV4 = strings.TrimSpace(form.Get("acceptOnlyV4"))
	v.AcceptOnlyV6 = strings.TrimSpace(form.Get("acceptOnlyV6"))
	v.OriginASSet = strings.TrimSpace(form.Get("originASSet"))
	v.BogonASSet = strings.TrimSpace(form.Get("bogonASSet"))
	policy.spec.BogonSetV4 = v.builderPrefixSetName("bogonV4", v.BogonV4, store.FamilyV4)
	policy.spec.BogonSetV6 = v.builderPrefixSetName("bogonV6", v.BogonV6, store.FamilyV6)
	policy.allowV4 = v.builderAllowList("acceptOnlyV4", v.AcceptOnlyV4, store.FamilyV4)
	policy.allowV6 = v.builderAllowList("acceptOnlyV6", v.AcceptOnlyV6, store.FamilyV6)
	policy.spec.OriginASSet = v.builderASSetName("originASSet", v.OriginASSet)
	policy.spec.BogonASSet = v.builderASSetName("bogonASSet", v.BogonASSet)
}

// A set of the other family is refused rather than written: the comparison would be
// false on every route, which looks like a check and enforces none.
func (v *adaptivePolicyBuilderView) builderPrefixSetName(field, name, family string) string {
	if name == "" {
		return ""
	}
	set, known := v.bindings.prefixSets[name]
	switch {
	case !known:
		v.builderProblem(field, "The config declares no prefix set called "+name+".")
		return ""
	case set.Family == "":
		v.builderProblem(field, name+" does not commit to one address family, so a filter cannot bind it.")
		return ""
	case set.Family != family:
		v.builderProblem(field, name+" is an "+adaptiveBuilderFamilyLabel(set.Family)+
			" set; this control takes "+adaptiveBuilderFamilyLabel(family)+".")
		return ""
	}
	return name
}

func (v *adaptivePolicyBuilderView) builderAllowList(field, name, family string) *store.PrefixSet {
	validated := v.builderPrefixSetName(field, name, family)
	if validated == "" {
		return nil
	}
	set := v.bindings.prefixSets[validated]
	if set.Entries == 0 {
		v.builderProblem(field, validated+" is empty, so it would permit nothing.")
		return nil
	}
	rendered := set.rendererSet()
	return &rendered
}

func (v *adaptivePolicyBuilderView) builderASSetName(field, name string) string {
	if name == "" {
		return ""
	}
	if _, known := v.bindings.asSets[name]; !known {
		v.builderProblem(field, "The config declares no AS set called "+name+".")
		return ""
	}
	return name
}

func (v *adaptivePolicyBuilderView) readBuilderValidation(form url.Values, spec *birdconf.StructuredPolicy) {
	v.ROV = strings.TrimSpace(form.Get("rov"))
	switch v.ROV {
	case "", "off":
		v.ROV = store.ROVOff
	case store.ROVLog, store.ROVReject:
	default:
		v.builderProblem("rov", "Choose off, log or reject.")
	}
	spec.ROV = v.ROV
	v.ROA4 = strings.TrimSpace(form.Get("roa4"))
	v.ROA6 = strings.TrimSpace(form.Get("roa6"))
	spec.ROATableV4 = v.builderROATable("roa4", v.ROA4, v.bindings.roaV4)
	spec.ROATableV6 = v.builderROATable("roa6", v.ROA6, v.bindings.roaV6)
	v.readBuilderROVTag(form, spec)
}

func (v *adaptivePolicyBuilderView) builderROATable(field, name string, tables map[string]bool) string {
	if name == "" {
		return ""
	}
	if !tables[name] {
		v.builderProblem(field, "The config declares no "+field+" table called "+name+".")
		return ""
	}
	return name
}

// A family the policy has rules for needs its ROA table, or the filter validates
// against nothing while looking protected. A family with no rule of its own needs
// no table: it gets no filter.
func (v *adaptivePolicyBuilderView) checkBuilderROVTables(spec birdconf.StructuredPolicy) {
	for _, channel := range birdconf.StructuredROATablesMissing(spec) {
		v.builderProblem(adaptiveBuilderROAField(channel),
			"Route-origin validation needs the "+adaptiveBuilderFamilyLabel(channel)+" ROA table.")
	}
}

func adaptiveBuilderROAField(channel string) string {
	if channel == "ipv6" {
		return "roa6"
	}
	return "roa4"
}

func (v *adaptivePolicyBuilderView) readBuilderROVTag(form url.Values, spec *birdconf.StructuredPolicy) {
	v.ROVLogTag = strings.TrimSpace(form.Get("rovLogTag"))
	switch {
	case spec.ROV == store.ROVLog && v.ROVLogTag == "":
		v.builderProblem("rovLogTag", "Log-only mode needs the community an invalid route is tagged with.")
	case spec.ROV != store.ROVLog && v.ROVLogTag != "":
		v.builderProblem("rovLogTag", "The tag is only read in log-only mode.")
	case v.ROVLogTag != "":
		spec.ROVLogTag = v.builderCommunity("rovLogTag", v.ROVLogTag)
	}
}

func (v *adaptivePolicyBuilderView) readBuilderCommunities(form url.Values, spec *birdconf.StructuredPolicy) {
	v.MatchCommunity = strings.TrimSpace(form.Get("matchCommunity"))
	v.AddCommunity = strings.TrimSpace(form.Get("addCommunity"))
	v.RemoveCommunity = strings.TrimSpace(form.Get("removeCommunity"))
	if match := v.builderCommunity("matchCommunity", v.MatchCommunity); match != nil {
		spec.MatchCommunities = []store.CommunityDef{*match}
	}
	spec.AddCommunities = v.builderCommunityList("addCommunity", v.AddCommunity)
	spec.RemoveCommunities = v.builderCommunityList("removeCommunity", v.RemoveCommunity)
	v.ClearCommunities = form.Get("clearCommunities") == "on"
	v.ClearLargeCommunities = form.Get("clearLargeCommunities") == "on"
	spec.ClearStandardCommunities, spec.ClearLargeCommunities = v.ClearCommunities, v.ClearLargeCommunities
}

func (v *adaptivePolicyBuilderView) readBuilderAnnouncements(form url.Values, policy *adaptiveBuilderPolicy) {
	v.AnnounceV4 = strings.TrimSpace(form.Get("announceV4"))
	v.AnnounceV6 = strings.TrimSpace(form.Get("announceV6"))
	v.AnnounceDefault = form.Get("announceDefault") == "on"
	v.AnnounceEverything = form.Get("announceEverything") == "on"
	policy.spec.AnnounceDefault = v.AnnounceDefault
	policy.spec.AnnounceEverything = v.AnnounceEverything
	for _, choice := range []struct{ field, name, family string }{
		{"announceV4", v.AnnounceV4, store.FamilyV4},
		{"announceV6", v.AnnounceV6, store.FamilyV6},
	} {
		if name := v.builderPrefixSetName(choice.field, choice.name, choice.family); name != "" {
			policy.spec.AnnounceSets = append(policy.spec.AnnounceSets, v.bindings.prefixSets[name].rendererSet())
		}
	}
	v.readBuilderRoleTag(form, &policy.spec)
}

// A role marker selects routes for an export policy; an import policy stamps it, and
// the explicit add list already says that. One marker per relationship lets a preset
// that names several keep its shape without the builder inferring any value.
func (v *adaptivePolicyBuilderView) readBuilderRoleTag(form url.Values, spec *birdconf.StructuredPolicy) {
	v.RoleTag = strings.TrimSpace(form.Get("roleTag"))
	if v.RoleTag == "" {
		return
	}
	if v.Direction == store.DirImport {
		v.builderProblem("roleTag",
			"A role marker selects routes for an export policy. Stamp it on an import under Communities, as an add.")
		return
	}
	spec.RoleTags = v.builderCommunityList("roleTag", v.RoleTag)
}

// The template hides the controls the direction has no place for, so a value here is a
// hand-built POST; staging it would write a filter that silently ignores what it claims.
func (v *adaptivePolicyBuilderView) checkBuilderDirection(policy adaptiveBuilderPolicy) {
	if v.Direction == store.DirExport {
		v.reportBuilderSettings(v.importOnlySettings(policy.spec))
		return
	}
	v.reportBuilderSettings(v.exportOnlySettings())
}

func (v *adaptivePolicyBuilderView) importOnlySettings(spec birdconf.StructuredPolicy) []adaptiveBuilderSetting {
	return []adaptiveBuilderSetting{
		{"defaultRoute", "DefaultRoute is an import setting and has no place in an export policy.",
			spec.DefaultRoute != ""},
		{"lenV4", "MinLenV4 and MaxLenV4 are import settings and have no place in an export policy.",
			v.MinLenV4 != 0 || v.MaxLenV4 != 0},
		{"lenV6", "MinLenV6 and MaxLenV6 are import settings and have no place in an export policy.",
			v.MinLenV6 != 0 || v.MaxLenV6 != 0},
		{"acceptOnlyV4", "AcceptOnlyV4 is an import setting and has no place in an export policy.",
			v.AcceptOnlyV4 != ""},
		{"acceptOnlyV6", "AcceptOnlyV6 is an import setting and has no place in an export policy.",
			v.AcceptOnlyV6 != ""},
		{"originASSet", "OriginASSet is an import setting and has no place in an export policy.",
			v.OriginASSet != ""},
		{"rov", "ROV is an import check and has no place in an export policy.", spec.ROV != store.ROVOff},
		{"roa4", "ROA4 is an import check and has no place in an export policy.", v.ROA4 != ""},
		{"roa6", "ROA6 is an import check and has no place in an export policy.", v.ROA6 != ""},
		{"rovLogTag", "ROVLogTag is an import check and has no place in an export policy.", v.ROVLogTag != ""},
		{"rejectOwnAsn", "RejectOwnASN is an import check and has no place in an export policy.",
			v.RejectOwnASN},
		{"localASN", "LocalASN is an import check and has no place in an export policy.", v.LocalASN != 0},
		{"bogonASSet", "BogonASSet is an import check and has no place in an export policy.",
			v.BogonASSet != ""},
		{"maxAsPathLen", "MaxASPathLen is an import setting and has no place in an export policy.",
			v.MaxASPathLen != 0},
		{"setLocalPref", "SetLocalPref is an import setting and has no place in an export policy.",
			v.SetLocalPref != 0},
	}
}

func (v *adaptivePolicyBuilderView) exportOnlySettings() []adaptiveBuilderSetting {
	return []adaptiveBuilderSetting{
		{"announceEverything", "AnnounceEverything is an export setting and has no place in an import policy.",
			v.AnnounceEverything},
		{"announceDefault", "AnnounceDefault is an export setting and has no place in an import policy.",
			v.AnnounceDefault},
		{"announceV4", "AnnounceV4 is an export setting and has no place in an import policy.",
			v.AnnounceV4 != ""},
		{"announceV6", "AnnounceV6 is an export setting and has no place in an import policy.",
			v.AnnounceV6 != ""},
	}
}

func (v *adaptivePolicyBuilderView) reportBuilderSettings(settings []adaptiveBuilderSetting) {
	for _, setting := range settings {
		if setting.Set {
			v.builderProblem(setting.Field, setting.Problem)
		}
	}
}

// An export policy's community changes only run inside a permit, so they name no rule
// of their own; an import policy's actions do.
func adaptiveBuilderPolicySelects(policy adaptiveBuilderPolicy) bool {
	spec := policy.spec
	chosen := []bool{
		policy.allowV4 != nil, policy.allowV6 != nil,
		spec.DefaultRoute != "", spec.MinLenV4 != 0, spec.MaxLenV4 != 0,
		spec.MinLenV6 != 0, spec.MaxLenV6 != 0, spec.MaxASPathLen > 0, spec.SetLocalPref > 0,
		spec.RejectOwnASN, spec.BogonSetV4 != "", spec.BogonSetV6 != "",
		spec.BogonASSet != "", spec.OriginASSet != "", spec.ROV != store.ROVOff,
		len(spec.MatchCommunities) > 0, len(spec.RoleTags) > 0,
	}
	for _, set := range chosen {
		if set {
			return true
		}
	}
	if spec.Direction == store.DirImport {
		return adaptiveBuilderChangesCommunities(spec)
	}
	return spec.AnnounceEverything || spec.AnnounceDefault || len(spec.AnnounceSets) > 0
}

// checkBuilderExportActions refuses community changes on a family of an export policy
// that permits nothing: the renderer writes them inside the permit branch, so a bogon
// guard alone would stage a filter whose actions never run.
func (v *adaptivePolicyBuilderView) checkBuilderExportActions(spec birdconf.StructuredPolicy) {
	if spec.Direction != store.DirExport || !adaptiveBuilderChangesCommunities(spec) {
		return
	}
	for _, family := range []struct{ channel, field string }{
		{store.FamilyV4, "announceV4"},
		{store.FamilyV6, "announceV6"},
	} {
		if !adaptiveBuilderExportRule(spec, family.channel) || adaptiveBuilderExportPermit(spec, family.channel) {
			continue
		}
		v.builderProblem(family.field, "The "+adaptiveBuilderFamilyLabel(family.channel)+
			" filter permits no route, so the community changes would never run. Announce a set of this"+
			" family, the default route, a role marker or a matching community.")
	}
}

// adaptiveBuilderExportRule reports whether the family's filter is rendered at all, even
// as a reject: a bogon guard or a selected set is a rule of its own.
func adaptiveBuilderExportRule(spec birdconf.StructuredPolicy, family string) bool {
	if adaptiveBuilderExportPermit(spec, family) || adaptiveBuilderBogonSet(spec, family) != "" {
		return true
	}
	return slices.ContainsFunc(spec.AnnounceSets, func(set store.PrefixSet) bool { return set.Family == family })
}

// adaptiveBuilderExportPermit reports whether the family's filter permits any route. An
// empty set announces nothing, so it is no permit.
func adaptiveBuilderExportPermit(spec birdconf.StructuredPolicy, family string) bool {
	if spec.AnnounceEverything || spec.AnnounceDefault ||
		len(spec.MatchCommunities) > 0 || len(spec.RoleTags) > 0 {
		return true
	}
	return slices.ContainsFunc(spec.AnnounceSets, func(set store.PrefixSet) bool {
		return set.Family == family && len(set.Entries) > 0
	})
}

func adaptiveBuilderBogonSet(spec birdconf.StructuredPolicy, family string) string {
	if family == store.FamilyV6 {
		return spec.BogonSetV6
	}
	return spec.BogonSetV4
}

func adaptiveBuilderChangesCommunities(spec birdconf.StructuredPolicy) bool {
	return len(spec.AddCommunities) > 0 || len(spec.RemoveCommunities) > 0 ||
		spec.ClearStandardCommunities || spec.ClearLargeCommunities
}

// renderBuilderFilters renders one filter per family. A family without a list of its
// own is rendered with the other family's set, which the renderer turns into a reject:
// an allow-list must not lapse into "anything" on the channel it does not name.
func (v *adaptivePolicyBuilderView) renderBuilderFilters(policy adaptiveBuilderPolicy) ([]birdconf.PolicyFilter, error) {
	families := []struct {
		channel string
		own     *store.PrefixSet
		other   *store.PrefixSet
	}{
		{store.FamilyV4, policy.allowV4, policy.allowV6},
		{store.FamilyV6, policy.allowV6, policy.allowV4},
	}
	filters := make([]birdconf.PolicyFilter, 0, len(families))
	for _, family := range families {
		perFamily := policy.spec
		perFamily.AcceptOnlySet = adaptiveBuilderFamilyAllowList(family.own, family.other)
		rendered, err := birdconf.RenderStructuredPolicy(perFamily)
		if err != nil {
			return nil, fmt.Errorf("render the structured filter: %w", err)
		}
		for _, filter := range rendered {
			if filter.Family == family.channel {
				filters = append(filters, filter)
			}
		}
	}
	return filters, nil
}

func adaptiveBuilderFamilyAllowList(own, other *store.PrefixSet) *store.PrefixSet {
	if own != nil {
		return own
	}
	return other
}

func (v *adaptivePolicyBuilderView) checkBuilderFilterNames(filters []birdconf.PolicyFilter) {
	for _, filter := range filters {
		if symbol, taken := v.bindings.symbols[filter.Name]; taken {
			v.reportBuilderSymbolTaken("name", symbol, filter.Name)
		}
	}
}

func (v *adaptivePolicyBuilderView) reportBuilderSymbolTaken(field string, symbol adaptivePolicySymbol, name string) {
	if symbol.Pending {
		v.builderProblem(field, "A pending draft already changes "+symbol.Kind+" "+name+".")
		return
	}
	v.builderProblem(field, "The config already declares "+symbol.Kind+" "+name+".")
}

// readBuilderDefinition reads the define the form stages and binds it for this
// request, so the community controls can name it in the same pass.
func (v *adaptivePolicyBuilderView) readBuilderDefinition(form url.Values) *store.CommunityDef {
	v.DefinitionName = strings.TrimSpace(form.Get("definitionName"))
	v.DefinitionValue = strings.TrimSpace(form.Get("definitionValue"))
	if v.DefinitionName == "" {
		if v.DefinitionValue != "" {
			v.builderProblem("definitionValue", "A community value is only read with a name.")
		}
		return nil
	}
	v.checkBuilderDefineName()
	if v.Errs["definitionName"] != "" {
		return nil
	}
	if v.DefinitionValue == "" {
		v.builderProblem("definitionValue", "A named community needs the tuple BIRD expects, e.g. (64496, 100).")
		return nil
	}
	value, problem := adaptiveCommunityLiteral(v.DefinitionValue)
	if problem != "" {
		v.builderProblem("definitionValue", problem)
		return nil
	}
	definition := adaptiveNamedCommunity(v.DefinitionName, value)
	v.bindBuilderDefinition(&definition)
	return &definition
}

// bindBuilderDefinition makes the define resolvable by the filters this form stages:
// the updater writes it ahead of them, so a filter may name it where it stands.
func (v *adaptivePolicyBuilderView) bindBuilderDefinition(definition *store.CommunityDef) {
	v.bindings.communities[definition.Name] = *definition
}

func (v *adaptivePolicyBuilderView) checkBuilderDefineName() {
	switch {
	case !birdc.SymbolName(v.DefinitionName):
		v.builderProblem("definitionName", "A name is letters, digits and underscores, and does not start with a digit.")
		return
	case len(v.DefinitionName) > adaptiveBuilderSymbolMax:
		v.builderProblem("definitionName", "A BIRD symbol is at most 64 characters.")
		return
	}
	if problem := store.ControlKeywordError(v.DefinitionName); problem != "" {
		v.builderProblem("definitionName", problem)
		return
	}
	if symbol, taken := v.bindings.symbols[v.DefinitionName]; taken {
		v.reportBuilderSymbolTaken("definitionName", symbol, v.DefinitionName)
	}
}

// checkBuilderDefineFilterName runs after the render: only a rendered filter can carry
// the name of a define that no config symbol claims yet.
func (v *adaptivePolicyBuilderView) checkBuilderDefineFilterName(filters []birdconf.PolicyFilter) {
	if v.DefinitionName == "" || v.Errs["definitionName"] != "" {
		return
	}
	for _, filter := range filters {
		if filter.Name == v.DefinitionName {
			v.builderProblem("definitionName", "The policy's own filter is called "+v.DefinitionName+".")
			return
		}
	}
}

// adaptiveBuilderDraft turns the rendered filters into the draft the form stages. The
// updater stores what stands between the braces, so the body is cut from the block the
// renderer wrote; a shape that does not match is a refused render, not a guessed body.
func adaptiveBuilderDraft(file string, filters []birdconf.PolicyFilter,
	definition *store.CommunityDef) (configmap.Draft, error) {
	draft := configmap.Draft{}
	if definition != nil {
		draft.Communities = []configmap.CommunityDraft{{
			Name:  definition.Name,
			Kind:  configmap.ChangeCreate,
			Value: definition.Value().BIRD(),
		}}
	}
	for _, filter := range filters {
		body, err := adaptiveStructuredFilterBody(filter)
		if err != nil {
			return configmap.Draft{}, err
		}
		draft.Policies = append(draft.Policies, configmap.PolicyDraft{
			Name:       filter.Name,
			Kind:       configmap.ChangeCreate,
			File:       file,
			Body:       &body,
			Structured: true,
		})
	}
	return draft, nil
}

func adaptiveStructuredFilterBody(filter birdconf.PolicyFilter) (string, error) {
	rest, ok := strings.CutPrefix(filter.Source, "filter "+filter.Name+"\n{\n")
	if !ok {
		return "", fmt.Errorf("split the rendered filter %s: the block header is missing", filter.Name)
	}
	body, ok := strings.CutSuffix(rest, "}\n\n")
	if !ok {
		return "", fmt.Errorf("split the rendered filter %s: the block is not closed", filter.Name)
	}
	return configmap.TrimFilterBody(body), nil
}

// The define opens the entry file and the filters follow in the chosen one; the preview
// keeps that order so a reader checks a symbol before the block naming it.
func adaptiveBuilderPreview(filters []birdconf.PolicyFilter, definition *store.CommunityDef) string {
	var preview strings.Builder
	if definition != nil {
		fmt.Fprintf(&preview, "define %s = %s;\n\n", definition.Name, definition.Value().BIRD())
	}
	for _, filter := range filters {
		preview.WriteString(filter.Source)
	}
	return strings.TrimRight(preview.String(), "\n") + "\n"
}

// A number out of range still comes back, so the control shows what the operator typed
// beside its refusal; text that does not parse lands in Errs and leaves zero.
func (v *adaptivePolicyBuilderView) builderNumber(form url.Values, field, shape string) int64 {
	text := strings.TrimSpace(form.Get(field))
	if text == "" {
		return 0
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		v.builderProblem(field, shape)
		return 0
	}
	return value
}

func (v *adaptivePolicyBuilderView) checkBuilderUnsigned(field string, value, max int64, problem string) {
	if value < 0 || value > max {
		v.builderProblem(field, problem)
	}
}

func adaptiveBuilderFamilyLabel(family string) string {
	if family == store.FamilyV6 {
		return "IPv6"
	}
	return "IPv4"
}

// Keeps the first refusal of a control: a later check on the same value would only
// repeat or contradict the one the operator has to fix first.
func (v *adaptivePolicyBuilderView) builderProblem(field, message string) {
	if _, held := v.Errs[field]; held {
		return
	}
	v.Errs[field] = message
	v.problems = append(v.problems, message)
}

// Appends to a control that holds several entries, so every line the operator has to
// fix is named instead of only the first.
func (v *adaptivePolicyBuilderView) builderProblemLine(field, message string) {
	if held, taken := v.Errs[field]; taken {
		v.Errs[field] = held + "\n" + message
		v.problems = append(v.problems, message)
		return
	}
	v.builderProblem(field, message)
}

func (v *adaptivePolicyBuilderView) builderRefusal() error {
	if len(v.problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(v.problems, " "))
}
