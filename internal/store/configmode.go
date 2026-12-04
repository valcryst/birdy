package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The config mode is stored once and changes only on an explicit admin command,
// never at startup: native renders the whole config from the model, adaptive
// edits the operator's own files in place.
const (
	ConfigModeNative   = "native"
	ConfigModeAdaptive = "adaptive"
)

// ErrConfigApplyPending reports that an apply waits for confirm or rollback; a
// mode switch or a fresh adoption is refused meanwhile.
var ErrConfigApplyPending = errors.New("store: config apply pending")

// ParseConfigMode maps a stored or requested mode to the two birdy knows; an
// empty value is native. Anything else is an error rather than a fallback:
// falling back would let the next apply overwrite a hand-written config.
func ParseConfigMode(mode string) (string, error) {
	switch strings.TrimSpace(mode) {
	case "", ConfigModeNative:
		return ConfigModeNative, nil
	case ConfigModeAdaptive:
		return ConfigModeAdaptive, nil
	}
	return "", fmt.Errorf("unknown config mode %q", mode)
}

// AdoptConfigBaseline takes the parsed files as the adaptive baseline and
// switches to adaptive in one transaction, since adaptive without a baseline
// would have nothing to compare the files against. A second adoption accepts
// whatever the files now hold, which is how an external edit is acknowledged.
func (s *Store) AdoptConfigBaseline(baseline ConfigBaseline) error {
	if msg := baseline.Validate(); msg != "" {
		return fmt.Errorf("store: adopt config baseline: %s", msg)
	}
	return s.writeConfigMode(ConfigModeAdaptive, &baseline)
}

// SwitchToNativeConfigMode switches back to native and drops the baseline,
// which describes files only the adaptive writer owned; the next adoption
// reparses them.
func (s *Store) SwitchToNativeConfigMode() error {
	return s.writeConfigMode(ConfigModeNative, nil)
}

// writeConfigMode writes mode and baseline in one transaction, so a crash
// cannot leave adaptive active without its digests. The pending check runs in
// the same transaction, so no apply can start before the write commits.
func (s *Store) writeConfigMode(mode string, baseline *ConfigBaseline) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: write config mode: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureNoPendingConfigApply(tx); err != nil {
		return err
	}
	ts := now()
	if baseline != nil {
		if err := saveConfigBaseline(tx, *baseline, ts); err != nil {
			return err
		}
	} else if err := clearConfigBaseline(tx, ts); err != nil {
		return err
	}
	if err := saveConfigMode(tx, mode, ts); err != nil {
		return err
	}
	return tx.Commit()
}

func saveConfigMode(tx *sql.Tx, mode, ts string) error {
	_, err := tx.Exec(`
		INSERT INTO settings (id, config_mode, created_at, updated_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_mode = excluded.config_mode,
			updated_at = excluded.updated_at
	`, mode, ts, ts)
	if err != nil {
		return fmt.Errorf("store: save config mode: %w", err)
	}
	return nil
}

func ensureNoPendingConfigApply(q rowQuerier) error {
	var pending int
	if err := q.QueryRow(`SELECT COUNT(*) FROM config_versions WHERE status = ?`, ConfigPending).Scan(&pending); err != nil {
		return fmt.Errorf("store: count pending config versions: %w", err)
	}
	if pending > 0 {
		return ErrConfigApplyPending
	}
	return nil
}
