package web

import (
	"slices"

	"github.com/floreabogdan/birdy/internal/configmap"
)

func stagedSetDrafts(sets []configmap.SetDraft) map[string]configmap.SetDraft {
	staged := make(map[string]configmap.SetDraft, len(sets))
	for _, set := range sets {
		staged[set.Name] = set
	}
	return staged
}

func mergeASSetDraft(pending configmap.Draft, change configmap.SetDraft) configmap.Draft {
	merged := pending
	merged.ASSets = mergeSetDraftChange(pending.ASSets, change)
	return merged
}

func mergePrefixSetDraft(pending configmap.Draft, change configmap.SetDraft) configmap.Draft {
	merged := pending
	merged.PrefixSets = mergeSetDraftChange(pending.PrefixSets, change)
	return merged
}

func mergeSetDraftChange(sets []configmap.SetDraft, change configmap.SetDraft) []configmap.SetDraft {
	return mergeNamedDraft(sets, change, func(set configmap.SetDraft) string { return set.Name }, combineSetDrafts)
}

// combineSetDrafts lets the newer change replace the staged one. A staged create
// never meets an update of the same name: the edit form opens only for a set the
// files declare, and the updater refuses to create a name they already declare.
func combineSetDrafts(_, change configmap.SetDraft) configmap.SetDraft {
	return change
}

// setDraftFromForm turns a validated set form into the change to stage: a create for
// a new name, an update otherwise, and unchanged when an edit posts the entries the
// form showed.
func setDraftFromForm(name string, isNew bool, entries, shownEntries []string) (change configmap.SetDraft, unchanged bool) {
	if isNew {
		return configmap.SetDraft{Name: name, Kind: configmap.ChangeCreate, Entries: entries}, false
	}
	if slices.Equal(entries, shownEntries) {
		return change, true
	}
	return configmap.SetDraft{Name: name, Kind: configmap.ChangeUpdate, Entries: entries}, false
}
