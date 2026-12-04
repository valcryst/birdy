package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// AdaptiveDraftState is where a stored config draft stands between the two points
// that may act on it: pending until an apply writes its changes to the config
// files, applied while the written candidate waits for confirm or rollback.
type AdaptiveDraftState string

const (
	AdaptiveDraftPending AdaptiveDraftState = "pending"
	AdaptiveDraftApplied AdaptiveDraftState = "applied"
)

// ParseAdaptiveDraftState maps a stored state to the two states birdy knows.
// Anything else is an error rather than a fallback: reading an applied draft as
// pending would offer it for a second apply.
func ParseAdaptiveDraftState(raw string) (AdaptiveDraftState, error) {
	switch state := AdaptiveDraftState(strings.TrimSpace(raw)); state {
	case AdaptiveDraftPending, AdaptiveDraftApplied:
		return state, nil
	}
	return "", fmt.Errorf("unknown adaptive draft state %q", raw)
}

// AdaptiveDraft is one instance's stored config draft: the typed changes as JSON,
// the revision the row carries, and the config hashes that guard the two steps
// which may act on it.
//
// Payload is opaque here. internal/configdraft owns its meaning, encodes and
// decodes it, and refuses a payload it does not know; the store keeps the bytes
// with the row that guards them.
type AdaptiveDraft struct {
	Instance string
	// Revision counts the drafts this instance has stored. Every save allocates
	// the next one, so a page that shows a revision can only act on that one.
	Revision int64
	// BaseHash is the logical config hash the changes were authored against.
	BaseHash string
	State    AdaptiveDraftState
	// TargetHash is the logical config hash an apply wrote. Set while applied,
	// empty while pending.
	TargetHash string
	Payload    string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// adaptiveDraftColumns keeps every read of the table on the column order
// scanAdaptiveDraft expects.
const adaptiveDraftColumns = `instance, revision, base_hash, state, target_hash, draft_json, created_at, updated_at`

// SaveAdaptiveDraft stores d as one instance's config draft and returns the row
// it wrote. The store allocates the revision and writes the row as pending with
// no applied hash: a saved draft has not reached any file yet.
//
// d.BaseHash must be the logical config hash the changes were authored against;
// a save replaces that base hash, which is what makes an apply onto other files
// impossible.
//
// It refuses with ErrConfigApplyPending while an apply waits for confirm or
// while the stored draft is still applied: the files an armed candidate wrote are
// not the config a new draft could be written against, and replacing an applied
// draft would leave the apply that wrote it with nothing to confirm or roll back.
func (s *Store) SaveAdaptiveDraft(d AdaptiveDraft) (AdaptiveDraft, error) {
	instance := strings.TrimSpace(d.Instance)
	switch {
	case instance == "":
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: no instance")
	case strings.TrimSpace(d.Payload) == "":
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: no payload")
	case !isSHA256Hex(d.BaseHash):
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: base hash %q is not a SHA-256 digest", d.BaseHash)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureNoPendingConfigApply(tx); err != nil {
		return AdaptiveDraft{}, err
	}
	current, ok, err := readAdaptiveDraft(tx, instance)
	if err != nil {
		return AdaptiveDraft{}, err
	}
	if ok && current.State == AdaptiveDraftApplied {
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: revision %d of %s is applied: %w",
			current.Revision, instance, ErrConfigApplyPending)
	}
	ts := now()
	_, err = tx.Exec(`
		INSERT INTO config_drafts (instance, revision, base_hash, state, target_hash, draft_json, created_at, updated_at)
		VALUES (?,
		        COALESCE((SELECT MAX(revision) FROM config_drafts WHERE instance = ?), 0) + 1,
		        ?, ?, '', ?, ?, ?)
		ON CONFLICT(instance) DO UPDATE SET
			revision    = excluded.revision,
			base_hash   = excluded.base_hash,
			state       = excluded.state,
			target_hash = '',
			draft_json  = excluded.draft_json,
			updated_at  = excluded.updated_at`,
		instance, instance, d.BaseHash, AdaptiveDraftPending, d.Payload, ts, ts)
	if err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: %w", err)
	}
	saved, ok, err := readAdaptiveDraft(tx, instance)
	if err != nil {
		return AdaptiveDraft{}, err
	}
	if !ok {
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: the row for %q is gone", instance)
	}
	if err := tx.Commit(); err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: save adaptive draft: %w", err)
	}
	return saved, nil
}

// GetAdaptiveDraft returns the instance's stored draft, or (_, false) when it has
// none. A stored state or row that cannot be read is an error, never an empty
// draft: a draft that cannot be read must stop an apply, not read as "nothing to
// do".
func (s *Store) GetAdaptiveDraft(instance string) (AdaptiveDraft, bool, error) {
	return readAdaptiveDraft(s.db, strings.TrimSpace(instance))
}

// MarkAdaptiveDraftApplied records that an apply wrote d's changes and that the
// config files now carry appliedHash. The draft stays stored as applied, so a
// confirm and a rollback can both still find it; exactly one of them consumes it.
//
// The step acts only on the row d was read from: d.Instance, d.Revision and
// d.BaseHash must still match a pending draft. Otherwise it reports false and
// leaves the row alone, which is how an apply that lost a race with a newer draft
// stays visible as stale. The other fields of d are not read.
func (s *Store) MarkAdaptiveDraftApplied(base AdaptiveDraft, appliedHash string) (bool, error) {
	if !isSHA256Hex(appliedHash) {
		return false, fmt.Errorf("store: mark adaptive draft applied: applied hash %q is not a SHA-256 digest", appliedHash)
	}
	res, err := s.db.Exec(`
		UPDATE config_drafts SET state = ?, target_hash = ?, updated_at = ?
		WHERE instance = ? AND revision = ? AND base_hash = ? AND state = ?`,
		AdaptiveDraftApplied, appliedHash, now(),
		strings.TrimSpace(base.Instance), base.Revision, base.BaseHash, AdaptiveDraftPending)
	if err != nil {
		return false, fmt.Errorf("store: mark adaptive draft applied: %w", err)
	}
	return affectedAny(res)
}

// ReturnAdaptiveDraftToPending records that the files an apply wrote were rolled
// back, so the draft is offered for apply again rather than left applied forever.
//
// It acts only on the applied row d was read from: d.Instance, d.Revision and
// d.TargetHash must still match it. Otherwise it reports false and leaves the row
// alone. The other fields of d are not read.
func (s *Store) ReturnAdaptiveDraftToPending(applied AdaptiveDraft) (bool, error) {
	res, err := s.db.Exec(`
		UPDATE config_drafts SET state = ?, target_hash = '', updated_at = ?
		WHERE instance = ? AND revision = ? AND target_hash = ? AND state = ?`,
		AdaptiveDraftPending, now(),
		strings.TrimSpace(applied.Instance), applied.Revision, applied.TargetHash, AdaptiveDraftApplied)
	if err != nil {
		return false, fmt.Errorf("store: return adaptive draft to pending: %w", err)
	}
	return affectedAny(res)
}

// DiscardAdaptiveDraft deletes the pending draft d names and nothing else: the row
// must still carry d's revision and base hash and still be pending. It reports
// false when the draft moved on or an apply has claimed it. An applied draft is
// resolved by a confirm or a rollback, never discarded here.
func (s *Store) DiscardAdaptiveDraft(pending AdaptiveDraft) (bool, error) {
	res, err := s.db.Exec(`
		DELETE FROM config_drafts
		WHERE instance = ? AND revision = ? AND base_hash = ? AND state = ?`,
		strings.TrimSpace(pending.Instance), pending.Revision, pending.BaseHash, AdaptiveDraftPending)
	if err != nil {
		return false, fmt.Errorf("store: discard adaptive draft: %w", err)
	}
	return affectedAny(res)
}

// ConsumeAdaptiveDraft deletes an applied draft whose changes are now confirmed:
// the config files carry them, so the draft has nothing left to write.
//
// It deletes only the applied row d was read from: d.Instance, d.Revision and
// d.TargetHash must still match it. Otherwise it reports false and deletes
// nothing, so a confirm for a draft that moved on cannot take its successor with
// it. The other fields of d are not read.
func (s *Store) ConsumeAdaptiveDraft(applied AdaptiveDraft) (bool, error) {
	res, err := s.db.Exec(`
		DELETE FROM config_drafts
		WHERE instance = ? AND revision = ? AND target_hash = ? AND state = ?`,
		strings.TrimSpace(applied.Instance), applied.Revision, applied.TargetHash, AdaptiveDraftApplied)
	if err != nil {
		return false, fmt.Errorf("store: consume adaptive draft: %w", err)
	}
	return affectedAny(res)
}

func readAdaptiveDraft(q rowQuerier, instance string) (AdaptiveDraft, bool, error) {
	d, err := scanAdaptiveDraft(q.QueryRow(`SELECT `+adaptiveDraftColumns+` FROM config_drafts WHERE instance = ?`, instance))
	if err == sql.ErrNoRows {
		return AdaptiveDraft{}, false, nil
	}
	if err != nil {
		return AdaptiveDraft{}, false, err
	}
	return d, true, nil
}

func scanAdaptiveDraft(sc scanner) (AdaptiveDraft, error) {
	var d AdaptiveDraft
	var state, created, updated string
	if err := sc.Scan(&d.Instance, &d.Revision, &d.BaseHash, &state, &d.TargetHash, &d.Payload, &created, &updated); err != nil {
		return AdaptiveDraft{}, err
	}
	var err error
	if d.State, err = ParseAdaptiveDraftState(state); err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: read adaptive draft %q: %w", d.Instance, err)
	}
	// Written by the store in RFC3339Nano, so a parse failure means a corrupt row.
	if d.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: parse adaptive draft created_at %q: %w", created, err)
	}
	if d.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return AdaptiveDraft{}, fmt.Errorf("store: parse adaptive draft updated_at %q: %w", updated, err)
	}
	return d, nil
}

// affectedAny reports whether a guarded write matched a row, so a lifecycle step
// can tell "the draft moved on" from a failure without treating it as ErrNotFound.
func affectedAny(res sql.Result) (bool, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
