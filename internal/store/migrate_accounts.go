package store

import (
	"database/sql"
	"fmt"
)

func migrateToSchemaV36(tx *sql.Tx) error {
	// Per-user theme preference (was browser-local). Existing users default to
	// the system light/dark preference and the green (Modern) accent.
	if err := ensureColumn(tx, "users", "theme_mode", `ALTER TABLE users ADD COLUMN theme_mode TEXT NOT NULL DEFAULT 'system'`); err != nil {
		return err
	}
	return ensureColumn(tx, "users", "theme_accent", `ALTER TABLE users ADD COLUMN theme_accent TEXT NOT NULL DEFAULT 'green'`)
}

func migrateToSchemaV42(tx *sql.Tx) error {
	// Session cookies used to be stored raw, so anyone who could read the
	// database, a snapshot or a backup zip could replay a live login. The table
	// is keyed on SHA-256(token) now; existing rows are dropped rather than
	// hashed in place, because old snapshots and backups would keep the raw
	// values replayable. The rename is guarded for a database that already got
	// the new column from schema.go.
	has, err := hasColumn(tx, "sessions", "token")
	if err != nil {
		return err
	}
	if has {
		if _, err := tx.Exec(`ALTER TABLE sessions RENAME COLUMN token TO token_hash`); err != nil {
			return fmt.Errorf("rename sessions.token: %w", err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM sessions`); err != nil {
		return fmt.Errorf("drop pre-hash sessions: %w", err)
	}
	return nil
}
