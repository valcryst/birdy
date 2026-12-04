package configdraft

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/store"
)

// MarkApplied records that an apply wrote this draft's changes and that the config
// files now carry appliedHash. The draft stays stored as applied so a confirm and a
// rollback can both still find it; exactly one of them consumes it.
//
// It acts only on the row this draft was read from. A stored revision or base hash
// that no longer matches reports (false, nil) and leaves the row alone, which is
// how an apply that lost a race with a newer draft stays visible as stale.
func (d *InstanceDrafts) MarkApplied(draft Draft, appliedHash string) (bool, error) {
	if !draft.Pending() {
		return false, fmt.Errorf("configdraft: mark applied: draft revision %d of %s is %q, not pending",
			draft.Revision, d.instance, draft.State)
	}
	base := store.AdaptiveDraft{Instance: d.instance, Revision: draft.Revision, BaseHash: draft.BaseHash}
	ok, err := d.rows.MarkAdaptiveDraftApplied(base, appliedHash)
	if err != nil {
		return false, fmt.Errorf("record the apply of config draft revision %d of %s: %w",
			draft.Revision, d.instance, err)
	}
	return ok, nil
}

// ReturnToPending records that the files an apply wrote were rolled back, so the
// draft is offered for apply again instead of staying applied forever.
//
// It acts only on the applied row this draft was read from. A stored revision or
// applied hash that no longer matches reports (false, nil) and leaves the row
// alone.
func (d *InstanceDrafts) ReturnToPending(draft Draft) (bool, error) {
	if err := requireApplied(d.instance, draft); err != nil {
		return false, err
	}
	ok, err := d.rows.ReturnAdaptiveDraftToPending(d.appliedRow(draft))
	if err != nil {
		return false, fmt.Errorf("return config draft revision %d of %s to pending: %w",
			draft.Revision, d.instance, err)
	}
	return ok, nil
}

// Confirm consumes an applied draft whose changes are confirmed: the config files
// carry them, so the draft has nothing left to write.
//
// It deletes only the applied row this draft was read from, so a confirm for a
// draft that moved on cannot take its successor with it; (false, nil) reports that
// case and deletes nothing.
func (d *InstanceDrafts) Confirm(draft Draft) (bool, error) {
	if err := requireApplied(d.instance, draft); err != nil {
		return false, err
	}
	ok, err := d.rows.ConsumeAdaptiveDraft(d.appliedRow(draft))
	if err != nil {
		return false, fmt.Errorf("confirm config draft revision %d of %s: %w",
			draft.Revision, d.instance, err)
	}
	return ok, nil
}

// appliedRow is the row a step acts on after an apply: the revision that was
// applied and the hash the apply wrote, which is what proves the row is the one
// this draft produced.
func (d *InstanceDrafts) appliedRow(draft Draft) store.AdaptiveDraft {
	return store.AdaptiveDraft{Instance: d.instance, Revision: draft.Revision, TargetHash: draft.TargetHash}
}

// requireApplied reports why a step that acts on written files cannot run for this
// draft: a pending draft was never applied, and an applied one without its hash
// could match a row the caller never wrote.
func requireApplied(instance string, draft Draft) error {
	if draft.Pending() {
		return fmt.Errorf("configdraft: draft revision %d of %s is %q, not applied",
			draft.Revision, instance, draft.State)
	}
	if strings.TrimSpace(draft.TargetHash) == "" {
		return fmt.Errorf("configdraft: applied draft revision %d of %s carries no applied hash",
			draft.Revision, instance)
	}
	return nil
}
