package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Config version lifecycle.
const (
	ConfigPending   = "pending"   // applied with an armed auto-revert, awaiting confirm
	ConfigConfirmed = "confirmed" // kept
	ConfigReverted  = "reverted"  // rolled back, or the auto-revert fired
	ConfigFailed    = "failed"    // never took effect
)

// The file format a version wrote. Rendered is birdy's own file set from its
// model; source is the operator's hand-written files, edited in place.
const (
	ConfigFileFormatRendered = "rendered"
	ConfigFileFormatSource   = "source"
)

// ConfigVersion is one apply: the rendered config, what it replaced, and how it
// turned out.
type ConfigVersion struct {
	ID         int64
	CreatedAt  time.Time
	SHA256     string
	Size       int
	ConfigText string
	BackupPath string
	Status     string
	Deadline   time.Time // zero once resolved
	Message    string
	ResolvedAt time.Time // zero while pending
	// BaselineSessions are the BGP sessions established when this was applied.
	BaselineSessions string
	// ConfigFiles is the exact on-disk file set this apply wrote, JSON-encoded
	// (a render.FileSet). Empty for older single-file versions.
	ConfigFiles string
	// Mode is the config mode this apply ran in. Versions from before modes
	// existed read as native.
	Mode string
	// FileFormat is what birdy wrote: ConfigFileFormatRendered or
	// ConfigFileFormatSource. An unset value records the format the mode
	// implies, so an adaptive apply can never claim a rendered file set.
	FileFormat string
	// TargetVersion is the BIRD release line the written config was checked
	// against, e.g. 3.3.x. Empty on versions from before BIRD 3.
	TargetVersion string
}

// Expired reports whether a pending version's auto-revert deadline has passed,
// meaning BIRD has already reverted on its own and birdy just needs to catch up.
func (v ConfigVersion) Expired(now time.Time) bool {
	return v.Status == ConfigPending && !v.Deadline.IsZero() && now.After(v.Deadline)
}

func (s *Store) CreateConfigVersion(v ConfigVersion) (int64, error) {
	mode, err := ParseConfigMode(v.Mode)
	if err != nil {
		return 0, fmt.Errorf("store: create config version: %w", err)
	}
	format, err := configFileFormatForMode(mode, v.FileFormat)
	if err != nil {
		return 0, fmt.Errorf("store: create config version: %w", err)
	}
	ts := now()
	deadline := ""
	if !v.Deadline.IsZero() {
		deadline = v.Deadline.UTC().Format(time.RFC3339Nano)
	}
	res, err := s.db.Exec(`
		INSERT INTO config_versions (created_at, sha256, size, config_text, backup_path, status, timeout_deadline, message, baseline_sessions, config_files, mode, file_format, target_version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts, v.SHA256, v.Size, v.ConfigText, v.BackupPath, v.Status, deadline, v.Message, v.BaselineSessions, v.ConfigFiles,
		mode, format, v.TargetVersion)
	if err != nil {
		return 0, fmt.Errorf("store: create config version: %w", err)
	}
	return res.LastInsertId()
}

// configFileFormatForMode fills in the format the mode implies, so a version
// that records only its mode cannot claim a rendered file set for files birdy
// edited in place.
func configFileFormatForMode(mode, format string) (string, error) {
	switch strings.TrimSpace(format) {
	case "":
		if mode == ConfigModeAdaptive {
			return ConfigFileFormatSource, nil
		}
		return ConfigFileFormatRendered, nil
	case ConfigFileFormatRendered, ConfigFileFormatSource:
		return strings.TrimSpace(format), nil
	}
	return "", fmt.Errorf("unknown config file format %q", format)
}

// PendingConfigVersion returns the single pending apply, or (_, false) if none.
// A pending apply blocks another: birdy allows only one armed reconfigure at a
// time, because BIRD itself holds only one previous config to revert to.
func (s *Store) PendingConfigVersion() (ConfigVersion, bool, error) {
	row := s.db.QueryRow(`
		SELECT id, created_at, sha256, size, config_text, backup_path, status, timeout_deadline, message, resolved_at, baseline_sessions, config_files, mode, file_format, target_version
		FROM config_versions WHERE status = ? ORDER BY id DESC LIMIT 1`, ConfigPending)
	v, err := scanConfigVersion(row)
	if err == sql.ErrNoRows {
		return ConfigVersion{}, false, nil
	}
	if err != nil {
		return ConfigVersion{}, false, err
	}
	return v, true, nil
}

func (s *Store) GetConfigVersion(id int64) (ConfigVersion, error) {
	row := s.db.QueryRow(`
		SELECT id, created_at, sha256, size, config_text, backup_path, status, timeout_deadline, message, resolved_at, baseline_sessions, config_files, mode, file_format, target_version
		FROM config_versions WHERE id = ?`, id)
	v, err := scanConfigVersion(row)
	if err == sql.ErrNoRows {
		return ConfigVersion{}, ErrNotFound
	}
	return v, err
}

// ResolveConfigVersion records a terminal outcome for a version and clears its
// deadline, so a resolved apply never looks pending again.
func (s *Store) ResolveConfigVersion(id int64, status, message string) error {
	res, err := s.db.Exec(`
		UPDATE config_versions SET status = ?, message = ?, timeout_deadline = '', resolved_at = ?
		WHERE id = ?`, status, message, now(), id)
	if err != nil {
		return fmt.Errorf("store: resolve config version: %w", err)
	}
	return affectedOne(res)
}

// ConfirmAppliedVersion records a confirmed native apply: it stamps the applied
// config hash and resolves the version in one transaction, so the hash cannot
// advance while the version stays pending, which would block the next apply on a
// change BIRD already ran. It advances no file baseline; an adaptive confirm
// goes through ConfirmConfigApply.
func (s *Store) ConfirmAppliedVersion(id int64, hash, status, message string) error {
	return s.ConfirmConfigApply(ConfigApplyConfirmation{VersionID: id, SHA256: hash, Status: status, Message: message})
}

// ConfigApplyConfirmation is what a confirm records in one go: the version it
// resolves, the hash of the config BIRD is now running, the file baseline the
// confirmed files leave on disk, and the draft the apply wrote.
type ConfigApplyConfirmation struct {
	VersionID int64
	SHA256    string
	Status    string
	Message   string
	// Baseline is the confirmed file state. Empty in native mode, where the
	// rendered config is the source of truth and no comparison exists; an empty
	// baseline then leaves the stored one untouched.
	Baseline ConfigBaseline
	// Draft is the applied adaptive draft this confirmation consumes in the same
	// transaction that advances the baseline, so a confirm either resolves the
	// version, the file state and the draft together or none of them. A zero
	// Draft consumes none.
	Draft AdaptiveDraft
}

// ConfirmConfigApply advances the applied config hash, stores the confirmed
// baseline, consumes the applied draft and resolves the version in one
// transaction, so an adaptive apply can never leave the hash advanced on a
// baseline or a draft that was not.
func (s *Store) ConfirmConfigApply(c ConfigApplyConfirmation) error {
	if !c.Baseline.Empty() {
		if msg := c.Baseline.Validate(); msg != "" {
			return fmt.Errorf("store: confirm config apply: %s", msg)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: confirm applied version: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ts := now()
	if _, err := tx.Exec(`UPDATE settings SET applied_config_hash = ?, updated_at = ? WHERE id = 1`, c.SHA256, ts); err != nil {
		return fmt.Errorf("store: set applied config hash: %w", err)
	}
	if !c.Baseline.Empty() {
		if err := saveConfigBaseline(tx, c.Baseline, ts); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`UPDATE config_versions SET status = ?, message = ?, timeout_deadline = '', resolved_at = ? WHERE id = ?`, c.Status, c.Message, ts, c.VersionID)
	if err != nil {
		return fmt.Errorf("store: resolve config version: %w", err)
	}
	if err := affectedOne(res); err != nil {
		return err
	}
	if appliedDraftNamed(c.Draft) {
		if err := consumeAppliedDraft(tx, c.Draft); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// appliedDraftNamed reports whether a confirmation names a draft to consume. A
// partial reference is left for consumeAppliedDraft to refuse rather than
// silently skipping the draft step.
func appliedDraftNamed(d AdaptiveDraft) bool {
	return strings.TrimSpace(d.Instance) != "" || d.Revision != 0 || strings.TrimSpace(d.TargetHash) != ""
}

// consumeAppliedDraft deletes exactly the applied draft row the confirmed
// version wrote. A row that moved on fails the whole confirmation, so the
// baseline cannot advance past a draft another apply replaced.
func consumeAppliedDraft(tx *sql.Tx, d AdaptiveDraft) error {
	instance := strings.TrimSpace(d.Instance)
	if instance == "" || d.Revision <= 0 || !isSHA256Hex(d.TargetHash) {
		return fmt.Errorf("store: confirm config apply: incomplete draft reference")
	}
	res, err := tx.Exec(`
		DELETE FROM config_drafts
		WHERE instance = ? AND revision = ? AND target_hash = ? AND state = ?`,
		instance, d.Revision, d.TargetHash, AdaptiveDraftApplied)
	if err != nil {
		return fmt.Errorf("store: consume the confirmed adaptive draft: %w", err)
	}
	consume, err := affectedAny(res)
	if err != nil {
		return fmt.Errorf("store: consume the confirmed adaptive draft: %w", err)
	}
	if !consume {
		return fmt.Errorf("store: confirm config apply: draft revision %d of %s is not applied on %s",
			d.Revision, instance, d.TargetHash)
	}
	return nil
}

// CountConfigVersions is the total the history pager needs. Counting rows is
// cheap; reading them is not, since each carries a full rendered bird.conf.
func (s *Store) CountConfigVersions() (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM config_versions`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count config versions: %w", err)
	}
	return n, nil
}

// ListConfigVersionsPage reads one page. Paging in SQL rather than in memory
// matters here: every row holds an entire config, so "read them all and slice" is
// megabytes of text to render fifty lines of table.
func (s *Store) ListConfigVersionsPage(limit, offset int) ([]ConfigVersion, error) {
	rows, err := s.db.Query(`
		SELECT id, created_at, sha256, size, config_text, backup_path, status, timeout_deadline, message, resolved_at, baseline_sessions, config_files, mode, file_format, target_version
		FROM config_versions ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: list config versions: %w", err)
	}
	defer rows.Close()
	var out []ConfigVersion
	for rows.Next() {
		v, err := scanConfigVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ListConfigVersions(limit int) ([]ConfigVersion, error) {
	rows, err := s.db.Query(`
		SELECT id, created_at, sha256, size, config_text, backup_path, status, timeout_deadline, message, resolved_at, baseline_sessions, config_files, mode, file_format, target_version
		FROM config_versions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list config versions: %w", err)
	}
	defer rows.Close()
	var out []ConfigVersion
	for rows.Next() {
		v, err := scanConfigVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanConfigVersion(sc scanner) (ConfigVersion, error) {
	var v ConfigVersion
	var created, deadline, resolved string
	if err := sc.Scan(&v.ID, &created, &v.SHA256, &v.Size, &v.ConfigText, &v.BackupPath,
		&v.Status, &deadline, &v.Message, &resolved, &v.BaselineSessions, &v.ConfigFiles,
		&v.Mode, &v.FileFormat, &v.TargetVersion); err != nil {
		return ConfigVersion{}, err
	}
	// These are written by the store in RFC3339Nano, so a parse failure means a
	// corrupt row. Surface it rather than yielding the zero time, which would
	// quietly change Expired().
	var perr error
	if v.CreatedAt, perr = time.Parse(time.RFC3339Nano, created); perr != nil {
		return ConfigVersion{}, fmt.Errorf("store: parse config version created_at %q: %w", created, perr)
	}
	if deadline != "" {
		if v.Deadline, perr = time.Parse(time.RFC3339Nano, deadline); perr != nil {
			return ConfigVersion{}, fmt.Errorf("store: parse config version deadline %q: %w", deadline, perr)
		}
	}
	if resolved != "" {
		if v.ResolvedAt, perr = time.Parse(time.RFC3339Nano, resolved); perr != nil {
			return ConfigVersion{}, fmt.Errorf("store: parse config version resolved_at %q: %w", resolved, perr)
		}
	}
	return v, nil
}

// SetAppliedConfigHash records the sha256 of the bytes birdy has written to
// bird.conf and that BIRD is running. The authorship guard reads it back to
// decide whether birdy owns the file on disk.
func (s *Store) SetAppliedConfigHash(hash string) error {
	res, err := s.db.Exec(`UPDATE settings SET applied_config_hash = ?, updated_at = ? WHERE id = 1`, hash, now())
	if err != nil {
		return fmt.Errorf("store: set applied config hash: %w", err)
	}
	return affectedOne(res)
}
