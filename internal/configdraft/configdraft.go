// Package configdraft keeps the typed config changes an instance wants to write
// into its own config files, in the words of internal/configmap rather than in
// config text.
//
// A draft is written once and then acted on twice: an apply turns its changes
// into edits and reports back with the hash it wrote, and a confirm consumes it.
// Both act only on the revision and config hash a caller was shown, so a page
// that went stale can neither apply changes onto files they were not written for
// nor confirm changes another draft has replaced. The row lives in SQLite behind
// the store boundary, so a draft survives a restart of the process.
package configdraft

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// Draft is one instance's stored config draft: its changes, the revision the
// store gave them, and the config hash they were authored against.
//
// Nothing here reads or writes a config file. An apply builds its candidate
// elsewhere and reports back with MarkApplied, which is what lets a confirm and a
// rollback prove they resolve the files that apply wrote.
type Draft struct {
	// Revision counts the drafts this instance has stored, so a caller that shows
	// one can only act on exactly that one.
	Revision int64
	// BaseHash is the logical hash of the config files the changes were written
	// against. An apply after an edit outside birdy is refused rather than written
	// onto files the draft never described.
	BaseHash string
	State    store.AdaptiveDraftState
	// TargetHash is the logical hash the applied files have. Empty while pending.
	TargetHash string
	Changes    configmap.Draft
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (d Draft) Pending() bool {
	return d.State == store.AdaptiveDraftPending
}

// AdaptiveDraftStore is the persistence boundary a draft source needs: the SQLite
// rows of one instance's config draft. *store.Store implements it, and it is the
// only thing this package knows about the database.
type AdaptiveDraftStore interface {
	GetAdaptiveDraft(instance string) (store.AdaptiveDraft, bool, error)
	SaveAdaptiveDraft(draft store.AdaptiveDraft) (store.AdaptiveDraft, error)
	MarkAdaptiveDraftApplied(base store.AdaptiveDraft, appliedHash string) (bool, error)
	ReturnAdaptiveDraftToPending(applied store.AdaptiveDraft) (bool, error)
	ConsumeAdaptiveDraft(applied store.AdaptiveDraft) (bool, error)
	DiscardAdaptiveDraft(pending store.AdaptiveDraft) (bool, error)
}

// InstanceDrafts is one instance's config draft and the steps that act on it. It
// satisfies web.ConfigDraftSource, which is how an adaptive apply reads the
// changes to write.
type InstanceDrafts struct {
	rows     AdaptiveDraftStore
	instance string
}

// NewInstanceDrafts binds the draft store to one instance. The instance key names
// the row, so every call for the same instance has to use the same spelling: a
// second spelling would look like a second instance with no draft.
func NewInstanceDrafts(rows AdaptiveDraftStore, instance string) (*InstanceDrafts, error) {
	key := strings.TrimSpace(instance)
	if key == "" {
		return nil, errors.New("configdraft: no instance key")
	}
	if rows == nil {
		return nil, errors.New("configdraft: no draft store")
	}
	return &InstanceDrafts{rows: rows, instance: key}, nil
}

// Instance names the row this source binds, so a confirmation that consumes a
// draft in the store's transaction can name the same row.
func (d *InstanceDrafts) Instance() string { return d.instance }

// CurrentDraft returns the instance's stored draft, pending or applied, so a
// confirm or a rollback after a restart still finds the revision it resolves.
// (_, false) means the instance has no draft.
func (d *InstanceDrafts) CurrentDraft() (Draft, bool, error) {
	row, ok, err := d.rows.GetAdaptiveDraft(d.instance)
	if err != nil {
		return Draft{}, false, fmt.Errorf("read the config draft of %s: %w", d.instance, err)
	}
	if !ok {
		return Draft{}, false, nil
	}
	draft, err := draftFromRow(row)
	if err != nil {
		return Draft{}, false, err
	}
	return draft, true, nil
}

// PendingConfigDraft returns the changes an apply would write, and nothing once
// they are on disk: an applied draft waits for confirm, not for a second apply.
func (d *InstanceDrafts) PendingConfigDraft() (configmap.Draft, bool, error) {
	draft, ok, err := d.CurrentDraft()
	if err != nil || !ok {
		return configmap.Draft{}, false, err
	}
	if !draft.Pending() {
		return configmap.Draft{}, false, nil
	}
	return draft.Changes, true, nil
}

// SaveDraft stores changes as the instance's new draft, replacing whatever it had
// and advancing the revision. baseHash is the logical hash of the config files the
// changes were written against and the only config an apply will accept them on.
//
// A draft that changes nothing is refused, and so is a save while an apply waits
// for confirm (store.ErrConfigApplyPending): the files that apply wrote are not the
// config a new draft could be written against.
func (d *InstanceDrafts) SaveDraft(changes configmap.Draft, baseHash string) (Draft, error) {
	payload, err := encodeDraftChanges(changes)
	if err != nil {
		return Draft{}, err
	}
	row, err := d.rows.SaveAdaptiveDraft(store.AdaptiveDraft{
		Instance: d.instance,
		BaseHash: baseHash,
		Payload:  payload,
	})
	if err != nil {
		return Draft{}, fmt.Errorf("save the config draft of %s: %w", d.instance, err)
	}
	return draftFromRow(row)
}

// Discard deletes the pending draft d was read from and nothing else: the row must
// still carry d's revision and base hash and still be pending. It reports false
// when the draft moved on or an apply claimed it. An applied draft is resolved by a
// confirm or a rollback, never discarded here.
func (d *InstanceDrafts) Discard(draft Draft) (bool, error) {
	discarded, err := d.rows.DiscardAdaptiveDraft(store.AdaptiveDraft{
		Instance: d.instance,
		Revision: draft.Revision,
		BaseHash: draft.BaseHash,
	})
	if err != nil {
		return false, fmt.Errorf("discard the config draft of %s: %w", d.instance, err)
	}
	return discarded, nil
}

// draftFromRow decodes one stored row. A payload that cannot be read is an error,
// never an empty draft: it must stop the apply it belongs to.
func draftFromRow(row store.AdaptiveDraft) (Draft, error) {
	changes, err := decodeDraftChanges(row.Payload)
	if err != nil {
		return Draft{}, fmt.Errorf("read the config draft of %s: %w", row.Instance, err)
	}
	return Draft{
		Revision:   row.Revision,
		BaseHash:   row.BaseHash,
		State:      row.State,
		TargetHash: row.TargetHash,
		Changes:    changes,
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,
	}, nil
}
