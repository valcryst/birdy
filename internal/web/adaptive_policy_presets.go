package web

import (
	"slices"
	"strconv"
	"strings"

	"github.com/floreabogdan/birdy/internal/store"
)

// loadStructuredPolicyPresets fills the preset picker and, with apply, prefills
// the builder from the seeded policy. apply false keeps what the operator typed
// and restores only the selection.
//
// A seeded policy carries values, not bindings, and an Adaptive config holds only
// the symbols its operator declared. A guard whose symbol is missing is left
// unset and reported in PresetNotice rather than approximated. The name stays
// untouched: a preset describes a shape, and the filter's name belongs to the
// operator.
func (v *adaptivePolicyBuilderView) loadStructuredPolicyPresets(preset string, apply bool) {
	direction := adaptivePolicyPresetDirection(v.Direction)
	v.Presets, v.Preset, v.PresetNotice = adaptivePolicyPresets(direction), "", ""
	if preset == "" {
		return
	}
	seeded, found := adaptiveSeededPolicy(preset)
	switch {
	case !found:
		v.PresetNotice = "No built-in policy is named " + preset + "."
		return
	case seeded.Direction != direction:
		v.PresetNotice = seeded.Name + " is a " + seeded.Direction + " policy; this form builds " + direction + " filters."
		return
	}
	v.Preset = seeded.Name
	if apply {
		v.applyStructuredPolicyPreset(seeded)
	}
}

// adaptivePolicyPresets offers every seeded policy of the direction, in seed
// order. The role-based exports are offered too: the preset names the
// relationships and the operator enters one explicit marker for each, because the
// builder cannot know which community a config stamps.
func adaptivePolicyPresets(direction string) []adaptivePolicyOption {
	var presets []adaptivePolicyOption
	for _, seeded := range store.SeededPolicies() {
		if seeded.Direction != direction {
			continue
		}
		presets = append(presets, adaptivePolicyOption{Name: seeded.Name, Label: seeded.Name})
	}
	return presets
}

func adaptiveSeededPolicy(name string) (store.SeededPolicy, bool) {
	for _, seeded := range store.SeededPolicies() {
		if seeded.Name == name {
			return seeded, true
		}
	}
	return store.SeededPolicy{}, false
}

func adaptivePolicyPresetDirection(direction string) string {
	if direction == store.DirExport {
		return store.DirExport
	}
	return store.DirImport
}

// applyStructuredPolicyPreset writes the seeded values over the fields the preset
// owns. Everything the builder does not model stays as the operator left it, and
// every written value remains editable.
func (v *adaptivePolicyBuilderView) applyStructuredPolicyPreset(seeded store.SeededPolicy) {
	v.DefaultRoute = seeded.DefaultRoute
	v.MinLenV4, v.MaxLenV4 = seeded.MinLenV4, seeded.MaxLenV4
	v.MinLenV6, v.MaxLenV6 = seeded.MinLenV6, seeded.MaxLenV6
	v.MaxASPathLen, v.SetLocalPref = seeded.MaxASPathLen, seeded.SetLocalPref
	v.AnnounceEverything, v.AnnounceDefault = seeded.AnnounceEverything, seeded.AnnounceDefault
	v.BogonV4, v.BogonV6 = "", ""
	v.AnnounceV4, v.AnnounceV6 = "", ""
	// A role marker is a decision per peer, and the preset cannot verify the tags a
	// config actually uses.
	v.RoleTag = ""
	// BogonASSet is neither bound nor cleared: the preset cannot verify that a
	// declared AS set holds the reserved ranges, so only an explicit selection sets
	// that check.

	notices := v.bindPresetRoleMarkers(seeded)
	notices = append(notices, v.bindPresetBogonPrefixes(seeded)...)
	notices = append(notices, v.bindPresetAnnounceSets(seeded)...)
	notices = append(notices, v.bindPresetOwnASN(seeded)...)
	notices = append(notices, v.bindPresetBogonASNs(seeded)...)
	v.PresetNotice = strings.Join(notices, " ")
}

// bindPresetRoleMarkers reports the relationships the seeded export policy names.
// The form binds the markers the operator enters and cannot verify that they are
// the ones the config stamps on those routes, so the preset never picks a
// community itself.
func (v *adaptivePolicyBuilderView) bindPresetRoleMarkers(seeded store.SeededPolicy) []string {
	roles := seededAnnounceRoles(seeded)
	if len(roles) == 0 {
		return nil
	}
	markers := "the local marker your own import filters stamp on those routes"
	if len(roles) > 1 {
		markers = "one local marker per relationship, each on its own line"
	}
	return []string{"This preset announces routes from your " + joinRoleLabels(roles) +
		". Enter " + markers + " under Role marker: the preset picks no community and cannot verify " +
		"that yours matches what your config stamps."}
}

// seededAnnounceRoles names the relationships a seeded export policy announces by.
// The builder expresses each one as a local marker community, and the preset
// cannot know which community a config uses.
func seededAnnounceRoles(seeded store.SeededPolicy) []string {
	var roles []string
	if seeded.AnnounceFromUpstream {
		roles = append(roles, "upstreams")
	}
	if seeded.AnnounceFromIX {
		roles = append(roles, "IX peers")
	}
	if seeded.AnnounceFromCustomer {
		roles = append(roles, "customers")
	}
	return roles
}

func joinRoleLabels(roles []string) string {
	switch len(roles) {
	case 0:
		return ""
	case 1:
		return roles[0]
	}
	return strings.Join(roles[:len(roles)-1], ", ") + " and " + roles[len(roles)-1]
}

// bindPresetBogonPrefixes points the prefix check at the seed's own bogon set
// names. A missing name leaves that family unchecked, so the gap is reported
// instead of hidden.
func (v *adaptivePolicyBuilderView) bindPresetBogonPrefixes(seeded store.SeededPolicy) []string {
	if !seeded.RejectBogonPrefixes {
		return nil
	}
	var notices []string
	for _, family := range []struct {
		set     string
		options []adaptivePolicyOption
		bound   *string
	}{
		{store.BogonSetV4, v.PrefixV4, &v.BogonV4},
		{store.BogonSetV6, v.PrefixV6, &v.BogonV6},
	} {
		if adaptivePolicyOptionNamed(family.options, family.set) {
			*family.bound = family.set
			continue
		}
		notices = append(notices, "The preset rejects bogon prefixes, but this config declares no "+family.set+" set; that family stays unchecked until you choose a set.")
	}
	return notices
}

// bindPresetOwnASN turns the loop check on only when the builder already knows our
// AS number. The number is a property of the router, not of the preset.
func (v *adaptivePolicyBuilderView) bindPresetOwnASN(seeded store.SeededPolicy) []string {
	v.RejectOwnASN = seeded.RejectOwnASN && v.LocalASN != 0
	if !seeded.RejectOwnASN || v.RejectOwnASN {
		return nil
	}
	return []string{"This preset rejects routes carrying our own ASN; enter our AS number under AS path, then tick the loop check."}
}

// bindPresetAnnounceSets points the announce selects at the sets the seed
// announces. An export filter that announces nothing is the failure this preset
// exists to prevent, so an unbound set is reported instead of skipped.
func (v *adaptivePolicyBuilderView) bindPresetAnnounceSets(seeded store.SeededPolicy) []string {
	var notices []string
	for _, name := range seeded.AnnounceSets {
		if notice := v.bindPresetAnnounceSet(name); notice != "" {
			notices = append(notices, notice)
		}
	}
	return notices
}

func (v *adaptivePolicyBuilderView) bindPresetAnnounceSet(name string) string {
	switch {
	case adaptivePolicyOptionNamed(v.PrefixV4, name):
		if v.AnnounceV4 == "" {
			v.AnnounceV4 = name
			return ""
		}
		return "The builder announces one IPv4 set; " + name + " is not bound."
	case adaptivePolicyOptionNamed(v.PrefixV6, name):
		if v.AnnounceV6 == "" {
			v.AnnounceV6 = name
			return ""
		}
		return "The builder announces one IPv6 set; " + name + " is not bound."
	}
	return "The preset announces " + name + ", which this config does not declare; select the set holding your aggregates or that family announces nothing."
}

// bindPresetBogonASNs names the AS set the Native renderer binds for the seed's
// mode. An Adaptive config declares that set or it is absent, and birdy cannot
// verify a declared set's members, so the preset leaves the choice to the
// operator.
func (v *adaptivePolicyBuilderView) bindPresetBogonASNs(seeded store.SeededPolicy) []string {
	set := seededBogonASSetName(seeded.BogonASNs)
	if set == "" {
		return nil
	}
	notice := "This preset rejects reserved AS numbers as " + set +
		". Birdy cannot verify that an AS set holds those ranges"
	if v.BogonASSet != "" {
		return []string{notice + "."}
	}
	return []string{notice + ", so that check stays off until you select one under AS path."}
}

// seededBogonASSetName is the symbol the Native renderer writes for a seed's
// BogonASNs mode; an Adaptive config has it only if its operator declares it.
func seededBogonASSetName(mode string) string {
	switch mode {
	case store.BogonASNsAll:
		return "BOGON_ASNS"
	case store.BogonASNsExceptPrivate:
		return "BOGON_ASNS_EXCEPT_PRIVATE"
	}
	return ""
}

// structuredPresetGap names where the posted fields differ from the seeded policy.
// Read the form into v first. A non-empty result means staging the filter needs the
// operator's deliberate acknowledgement.
func (v *adaptivePolicyBuilderView) structuredPresetGap(preset string) string {
	preset = strings.TrimSpace(preset)
	if preset == "" {
		return ""
	}
	seeded, found := adaptiveSeededPolicy(preset)
	if !found || seeded.Direction != adaptivePolicyPresetDirection(v.Direction) {
		return ""
	}
	gaps := v.presetBindingGaps(seeded)
	if len(gaps) == 0 {
		return ""
	}
	return "This filter differs from the " + seeded.Name + " preset: " + strings.Join(gaps, "; ") + "."
}

func (v *adaptivePolicyBuilderView) presetBindingGaps(seeded store.SeededPolicy) []string {
	var gaps []string
	gaps = append(gaps, v.presetScalarGaps(seeded)...)
	gaps = append(gaps, v.presetAnnounceGaps(seeded)...)
	// An announce-everything filter permits the role routes and the announce sets
	// without binding either, so neither is missing from what it announces.
	if !v.AnnounceEverything {
		gaps = append(gaps, v.presetRoleGaps(seeded)...)
		for _, name := range seeded.AnnounceSets {
			if v.AnnounceV4 != name && v.AnnounceV6 != name {
				gaps = append(gaps, "it announces "+name+", but the filter does not bind that set")
			}
		}
	}
	if seeded.RejectBogonPrefixes {
		gaps = append(gaps, presetBogonPrefixGaps(v.BogonV4, v.BogonV6)...)
	}
	if seeded.RejectOwnASN && !v.RejectOwnASN {
		gaps = append(gaps, "it rejects routes carrying our own ASN, but the loop check is off")
	}
	if set := seededBogonASSetName(seeded.BogonASNs); set != "" && v.BogonASSet == "" {
		gaps = append(gaps, "it rejects reserved AS numbers as "+set+", but no AS set is selected under AS path")
	}
	return gaps
}

// presetScalarGaps compares the scalar rules the seed carries. A zero in the seed
// is no rule, so the form has nothing to miss there.
func (v *adaptivePolicyBuilderView) presetScalarGaps(seeded store.SeededPolicy) []string {
	var gaps []string
	if seeded.DefaultRoute != "" && seeded.DefaultRoute != v.DefaultRoute {
		gaps = append(gaps, "it "+adaptiveDefaultRoutePhrase(seeded.DefaultRoute)+
			", but the form selects "+adaptiveDefaultRouteChoice(v.DefaultRoute))
	}
	if seeded.MinLenV4 != 0 || seeded.MaxLenV4 != 0 || seeded.MinLenV6 != 0 || seeded.MaxLenV6 != 0 {
		if seeded.MinLenV4 != v.MinLenV4 || seeded.MaxLenV4 != v.MaxLenV4 ||
			seeded.MinLenV6 != v.MinLenV6 || seeded.MaxLenV6 != v.MaxLenV6 {
			gaps = append(gaps, "it limits prefix lengths to "+adaptiveLengthWindow(seeded.MinLenV4, seeded.MaxLenV4)+
				" (IPv4) and "+adaptiveLengthWindow(seeded.MinLenV6, seeded.MaxLenV6)+
				", but the form has "+adaptiveLengthWindow(v.MinLenV4, v.MaxLenV4)+
				" (IPv4) and "+adaptiveLengthWindow(v.MinLenV6, v.MaxLenV6)+" (IPv6)")
		}
	}
	if seeded.MaxASPathLen > 0 && v.MaxASPathLen != seeded.MaxASPathLen {
		limit := "leaves the path length unchecked"
		if v.MaxASPathLen > 0 {
			limit = "limits them to " + strconv.Itoa(v.MaxASPathLen)
		}
		gaps = append(gaps, "it rejects AS paths longer than "+strconv.Itoa(seeded.MaxASPathLen)+
			", but the form "+limit)
	}
	if seeded.SetLocalPref > 0 && v.SetLocalPref != seeded.SetLocalPref {
		choice := "leaves it alone"
		if v.SetLocalPref > 0 {
			choice = "sets " + strconv.FormatInt(v.SetLocalPref, 10)
		}
		gaps = append(gaps, "it sets local preference "+strconv.FormatInt(seeded.SetLocalPref, 10)+
			", but the form "+choice)
	}
	return gaps
}

// presetAnnounceGaps reports an announcement wider or narrower than the seed's. The
// announce-set check cannot see this for a seed that names no set, such as the
// full-table export.
func (v *adaptivePolicyBuilderView) presetAnnounceGaps(seeded store.SeededPolicy) []string {
	if seeded.Direction != store.DirExport {
		return nil
	}
	var gaps []string
	switch {
	case seeded.AnnounceEverything && !v.AnnounceEverything:
		gaps = append(gaps, "it announces the full table, but the filter does not")
	case !seeded.AnnounceEverything && v.AnnounceEverything:
		gaps = append(gaps, "it does not announce the full table, but the filter announces everything")
	}
	switch {
	case seeded.AnnounceDefault && !v.AnnounceDefault:
		gaps = append(gaps, "it announces the default route, but the filter does not")
	case !seeded.AnnounceDefault && v.AnnounceDefault:
		gaps = append(gaps, "it does not announce the default route, but the filter does")
	}
	return gaps
}

// presetRoleGaps counts the explicit markers against the relationships the seed
// names. One marker per relationship satisfies the preset: which marker belongs to
// which relationship is the operator's statement, and the builder cannot check it.
func (v *adaptivePolicyBuilderView) presetRoleGaps(seeded store.SeededPolicy) []string {
	roles := seededAnnounceRoles(seeded)
	if len(roles) == 0 {
		return nil
	}
	labels := joinRoleLabels(roles)
	switch markers := adaptiveRoleMarkerCount(v.RoleTag); {
	case markers == 0:
		return []string{"it announces routes from your " + labels + ", but no local marker is selected, so those routes stay unannounced"}
	case markers < len(roles):
		return []string{"it announces routes from your " + labels + ", but only " + strconv.Itoa(markers) +
			" local marker is selected, so not every relationship is announced"}
	}
	return nil
}

// adaptiveRoleMarkerCount counts distinct markers: a repeated line adds no permit,
// so it must not stand in for a second relationship.
func adaptiveRoleMarkerCount(text string) int {
	seen := make(map[string]bool)
	count := 0
	for _, line := range adaptiveCommunityLines(text) {
		if !seen[line.Text] {
			seen[line.Text] = true
			count++
		}
	}
	return count
}

// The gap text reuses the builder select's wording, so the warning and the control
// name a default-route rule the same way.
func adaptiveDefaultRoutePhrase(mode string) string {
	switch mode {
	case store.DefaultReject:
		return "rejects the default route"
	case store.DefaultAccept:
		return "exempts the default route from the length limits"
	case store.DefaultOnly:
		return "accepts only the default route"
	}
	return "handles the default route as " + mode
}

func adaptiveDefaultRouteChoice(mode string) string {
	if mode == "" {
		return "no separate check"
	}
	return mode
}

func adaptiveLengthWindow(minLen, maxLen int) string {
	if maxLen == 0 {
		if minLen == 0 {
			return "no limit"
		}
		return strconv.Itoa(minLen) + ".."
	}
	return strconv.Itoa(minLen) + ".." + strconv.Itoa(maxLen)
}

func presetBogonPrefixGaps(bogonV4, bogonV6 string) []string {
	var gaps []string
	for _, family := range []struct {
		label string
		bound string
	}{
		{"IPv4", bogonV4},
		{"IPv6", bogonV6},
	} {
		if family.bound == "" {
			gaps = append(gaps, "it rejects bogon prefixes, but no "+family.label+" bogon set is selected")
		}
	}
	return gaps
}

func adaptivePolicyOptionNamed(options []adaptivePolicyOption, name string) bool {
	return slices.ContainsFunc(options, func(option adaptivePolicyOption) bool { return option.Name == name })
}
