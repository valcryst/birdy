package store

import (
	"database/sql"
	"fmt"
)

func migrateToSchemaV33(tx *sql.Tx) error {
	for _, column := range []struct {
		table string
		name  string
		ddl   string
	}{
		{"settings", "instance_api_token_expires_at", `ALTER TABLE settings ADD COLUMN instance_api_token_expires_at TEXT NOT NULL DEFAULT ''`},
		{"settings", "instance_api_token_revoked", `ALTER TABLE settings ADD COLUMN instance_api_token_revoked INTEGER NOT NULL DEFAULT 0`},
		{"instances", "group_name", `ALTER TABLE instances ADD COLUMN group_name TEXT NOT NULL DEFAULT ''`},
		{"instances", "tags", `ALTER TABLE instances ADD COLUMN tags TEXT NOT NULL DEFAULT ''`},
		{"instances", "last_check_at", `ALTER TABLE instances ADD COLUMN last_check_at TEXT NOT NULL DEFAULT ''`},
		{"instances", "last_success_at", `ALTER TABLE instances ADD COLUMN last_success_at TEXT NOT NULL DEFAULT ''`},
		{"instances", "last_latency_ms", `ALTER TABLE instances ADD COLUMN last_latency_ms INTEGER NOT NULL DEFAULT -1`},
		{"instances", "last_error", `ALTER TABLE instances ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`},
	} {
		if err := ensureColumn(tx, column.table, column.name, column.ddl); err != nil {
			return err
		}
	}
	return nil
}

func migrateToSchemaV34(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS instance_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
			scope TEXT NOT NULL DEFAULT 'dashboard timeline', expires_at TEXT NOT NULL DEFAULT '',
			revoked INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, last_used TEXT NOT NULL DEFAULT '')`); err != nil {
		return fmt.Errorf("create instance tokens: %w", err)
	}
	return nil
}
