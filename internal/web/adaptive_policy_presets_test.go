package web

import (
	"slices"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
)

func presetOptions(view adaptivePolicyBuilderView) []string {
	names := make([]string, len(view.Presets))
	for i, option := range view.Presets {
		names[i] = option.Name
	}
	return names
}

func presetPrefixOptions() ([]adaptivePolicyOption, []adaptivePolicyOption) {
	return []adaptivePolicyOption{
		{Name: store.BogonSetV4, Label: store.BogonSetV4},
		{Name: store.AnnounceSetV4, Label: store.AnnounceSetV4},
		{Name: "OURS_V4", Label: "OURS_V4"},
	}, []adaptivePolicyOption{
		{Name: store.BogonSetV6, Label: store.BogonSetV6},
		{Name: store.AnnounceSetV6, Label: store.AnnounceSetV6},
	}
}

// A preset is a seeded policy, so the picker must not list a shape the native
// pack does not ship.
func TestAdaptivePolicyPresetsAreSeededPolicies(t *testing.T) {
	for _, direction := range []string{store.DirImport, store.DirExport} {
		view := adaptivePolicyBuilderView{Direction: direction}
		view.loadStructuredPolicyPresets("", false)
		if len(view.Presets) == 0 {
			t.Fatalf("%s: no presets offered", direction)
		}
		for _, option := range view.Presets {
			seeded, found := adaptiveSeededPolicy(option.Name)
			if !found {
				t.Errorf("%s is not a seeded policy", option.Name)
				continue
			}
			if seeded.Direction != direction {
				t.Errorf("%s is a %s preset on the %s form", option.Name, seeded.Direction, direction)
			}
		}
	}
}

// The role-based exports are expressible through the explicit marker list, so the
// picker offers every seeded policy of the direction.
func TestAdaptivePolicyPresetsOfferEverySeededExport(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirExport}
	view.loadStructuredPolicyPresets("", false)
	names := presetOptions(view)
	for _, seeded := range store.SeededPolicies() {
		if seeded.Direction == store.DirExport && !slices.Contains(names, seeded.Name) {
			t.Errorf("%s is seeded and expressible, but missing from the picker", seeded.Name)
		}
	}
}

func TestAdaptivePolicyPresetPrefillsTheSeededImportShape(t *testing.T) {
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{Direction: store.DirImport, LocalASN: 64496, PrefixV4: v4, PrefixV6: v6}
	view.loadStructuredPolicyPresets("IMPORT_SANITY", true)

	if view.Preset != "IMPORT_SANITY" {
		t.Fatalf("Preset = %q", view.Preset)
	}
	if view.DefaultRoute != store.DefaultReject {
		t.Errorf("DefaultRoute = %q", view.DefaultRoute)
	}
	if view.MinLenV4 != 8 || view.MaxLenV4 != 24 || view.MinLenV6 != 12 || view.MaxLenV6 != 48 {
		t.Errorf("length windows = %d..%d v4, %d..%d v6", view.MinLenV4, view.MaxLenV4, view.MinLenV6, view.MaxLenV6)
	}
	if view.MaxASPathLen != 64 {
		t.Errorf("MaxASPathLen = %d", view.MaxASPathLen)
	}
	if !view.RejectOwnASN {
		t.Error("the loop check stays off although our AS number is known")
	}
	if view.BogonV4 != store.BogonSetV4 || view.BogonV6 != store.BogonSetV6 {
		t.Errorf("bogon sets = %q/%q", view.BogonV4, view.BogonV6)
	}
	if view.BogonASSet != "" {
		t.Errorf("BogonASSet = %q, a preset must not bind an AS set itself", view.BogonASSet)
	}
	if !strings.Contains(view.PresetNotice, "reserved AS numbers") {
		t.Errorf("the unbound AS path check is not reported: %q", view.PresetNotice)
	}
	if view.RoleTag != "" || view.AnnounceV4 != "" || view.AnnounceEverything {
		t.Error("an import preset must not fill export or role fields")
	}
}

func TestAdaptivePolicyPresetReportsWhatItCannotBind(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirImport}
	view.loadStructuredPolicyPresets("IMPORT_SANITY", true)

	if view.BogonV4 != "" || view.BogonV6 != "" || view.BogonASSet != "" {
		t.Errorf("nothing may be bound without the config declaring it: %q/%q/%q", view.BogonV4, view.BogonV6, view.BogonASSet)
	}
	if view.RejectOwnASN {
		t.Error("the loop check needs our AS number, which is unknown here")
	}
	for _, want := range []string{store.BogonSetV4, store.BogonSetV6, "our own ASN", "reserved AS numbers"} {
		if !strings.Contains(view.PresetNotice, want) {
			t.Errorf("PresetNotice does not name %s: %q", want, view.PresetNotice)
		}
	}
}

func TestAdaptivePolicyPresetBindsTheSeededAnnounceSets(t *testing.T) {
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{Direction: store.DirExport, PrefixV4: v4, PrefixV6: v6}
	view.loadStructuredPolicyPresets("EXPORT_OWN", true)

	if view.AnnounceV4 != store.AnnounceSetV4 || view.AnnounceV6 != store.AnnounceSetV6 {
		t.Fatalf("announce sets = %q/%q", view.AnnounceV4, view.AnnounceV6)
	}
	if view.AnnounceEverything || view.AnnounceDefault {
		t.Error("EXPORT_OWN announces neither the full table nor the default route")
	}
	if view.PresetNotice != "" {
		t.Errorf("PresetNotice = %q, every symbol was declared", view.PresetNotice)
	}
}

func TestAdaptivePolicyPresetReportsMissingAnnounceSets(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirExport}
	view.loadStructuredPolicyPresets("EXPORT_OWN", true)

	if view.AnnounceV4 != "" || view.AnnounceV6 != "" {
		t.Errorf("announce sets = %q/%q", view.AnnounceV4, view.AnnounceV6)
	}
	for _, want := range []string{store.AnnounceSetV4, store.AnnounceSetV6} {
		if !strings.Contains(view.PresetNotice, want) {
			t.Errorf("PresetNotice does not name %s: %q", want, view.PresetNotice)
		}
	}
}

// EXPORT_DOWNSTREAM names two relationships; the marker list satisfies both without
// the builder guessing which community belongs to which role.
func TestAdaptivePolicyPresetAcceptsOneMarkerPerRole(t *testing.T) {
	seeded, found := adaptiveSeededPolicy("EXPORT_DOWNSTREAM")
	if !found {
		t.Fatal("EXPORT_DOWNSTREAM is not seeded")
	}
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{Direction: store.DirExport, PrefixV4: v4, PrefixV6: v6}
	view.loadStructuredPolicyPresets(seeded.Name, true)
	if view.RoleTag != "" {
		t.Errorf("RoleTag = %q, a preset must not pick a community", view.RoleTag)
	}
	for _, want := range []string{"IX peers and customers", "one local marker per relationship"} {
		if !strings.Contains(view.PresetNotice, want) {
			t.Errorf("PresetNotice does not name %q: %q", want, view.PresetNotice)
		}
	}

	view.RoleTag = "FROM_IX\nFROM_CUSTOMER"
	if gaps := view.presetBindingGaps(seeded); len(gaps) != 0 {
		t.Errorf("gaps = %v, want the two explicit markers to satisfy both relationships", gaps)
	}
	view.RoleTag = "FROM_IX"
	gaps := view.presetBindingGaps(seeded)
	if len(gaps) != 1 || !strings.Contains(gaps[0], "not every relationship") {
		t.Errorf("gaps = %v, want the missing marker reported", gaps)
	}
	view.RoleTag = "FROM_IX\nFROM_IX"
	gaps = view.presetBindingGaps(seeded)
	if len(gaps) != 1 || !strings.Contains(gaps[0], "not every relationship") {
		t.Errorf("gaps = %v, want a repeated marker counted once", gaps)
	}
}

func TestAdaptivePolicyPresetGapCoversTheScalarGuards(t *testing.T) {
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{
		Direction: store.DirImport, PrefixV4: v4, PrefixV6: v6,
		BogonV4: store.BogonSetV4, BogonV6: store.BogonSetV6, BogonASSet: "BOGON_ASNS",
		DefaultRoute: store.DefaultAccept, MaxASPathLen: 0, RejectOwnASN: true,
	}
	gap := view.structuredPresetGap("IMPORT_SANITY")
	for _, want := range []string{"IMPORT_SANITY", "rejects the default route", "prefix lengths", "AS paths longer than 64"} {
		if !strings.Contains(gap, want) {
			t.Errorf("gap does not name %q: %q", want, gap)
		}
	}
}

func TestAdaptivePolicyPresetGapIsSilentWhenTheFilterMatches(t *testing.T) {
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{
		Direction: store.DirImport, PrefixV4: v4, PrefixV6: v6,
		BogonV4: store.BogonSetV4, BogonV6: store.BogonSetV6, BogonASSet: "BOGON_ASNS",
		DefaultRoute: store.DefaultReject, RejectOwnASN: true, LocalASN: 64496,
		MinLenV4: 8, MaxLenV4: 24, MinLenV6: 12, MaxLenV6: 48, MaxASPathLen: 64,
	}
	if gap := view.structuredPresetGap("IMPORT_SANITY"); gap != "" {
		t.Errorf("gap = %q, want a filter that carries every seeded rule", gap)
	}
}

// A preset that announces only the selected sets must not stage as a full table
// without the operator acknowledging the wider export.
func TestAdaptivePolicyPresetGapCoversABroaderExport(t *testing.T) {
	v4, v6 := presetPrefixOptions()
	view := adaptivePolicyBuilderView{
		Direction: store.DirExport, PrefixV4: v4, PrefixV6: v6,
		AnnounceV4: store.AnnounceSetV4, AnnounceV6: store.AnnounceSetV6,
		BogonV4: store.BogonSetV4, BogonV6: store.BogonSetV6,
		AnnounceEverything: true,
	}
	gap := view.structuredPresetGap("EXPORT_OWN")
	if !strings.Contains(gap, "announces everything") {
		t.Errorf("gap = %q, want the full table acknowledged", gap)
	}
	view.AnnounceEverything = false
	if gap := view.structuredPresetGap("EXPORT_OWN"); gap != "" {
		t.Errorf("gap = %q, want EXPORT_OWN to match its own shape", gap)
	}
}

func TestAdaptivePolicyPresetSelectionKeepsTypedFields(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirImport, MinLenV4: 3, BogonV4: "OURS_V4", PresetNotice: "stale"}
	view.loadStructuredPolicyPresets("IMPORT_SANITY", false)

	if view.Preset != "IMPORT_SANITY" {
		t.Errorf("Preset = %q, a re-render must keep the selection", view.Preset)
	}
	if view.MinLenV4 != 3 || view.BogonV4 != "OURS_V4" {
		t.Errorf("a prefill ran over the operator's fields: %d/%q", view.MinLenV4, view.BogonV4)
	}
	if view.PresetNotice != "" {
		t.Errorf("PresetNotice = %q", view.PresetNotice)
	}
}

func TestAdaptivePolicyPresetRefusesTheOtherDirection(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirExport, MinLenV4: 3}
	view.loadStructuredPolicyPresets("IMPORT_SANITY", true)

	if view.Preset != "" {
		t.Errorf("Preset = %q", view.Preset)
	}
	if view.MinLenV4 != 3 {
		t.Error("an import preset must not prefill an export form")
	}
	if !strings.Contains(view.PresetNotice, "import policy") {
		t.Errorf("PresetNotice = %q", view.PresetNotice)
	}
}

func TestAdaptivePolicyPresetUnknownName(t *testing.T) {
	view := adaptivePolicyBuilderView{Direction: store.DirImport}
	view.loadStructuredPolicyPresets("NOT_A_SEEDED_POLICY", true)

	if view.Preset != "" {
		t.Errorf("Preset = %q", view.Preset)
	}
	if !strings.Contains(view.PresetNotice, "NOT_A_SEEDED_POLICY") {
		t.Errorf("PresetNotice = %q", view.PresetNotice)
	}
}

// The canonical definition is what seeds the native model and what the picker
// reads; the announced sets must be the ones the seed plants.
func TestSeededExportOwnAnnouncesTheSeededSets(t *testing.T) {
	seeded, found := adaptiveSeededPolicy("EXPORT_OWN")
	if !found {
		t.Fatal("EXPORT_OWN is not seeded")
	}
	if want := []string{store.AnnounceSetV4, store.AnnounceSetV6}; !slices.Equal(seeded.AnnounceSets, want) {
		t.Errorf("AnnounceSets = %v, want %v", seeded.AnnounceSets, want)
	}
}
