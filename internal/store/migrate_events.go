package store

import (
	"database/sql"
	"strings"
)

func migrateToSchemaV13(tx *sql.Tx) error {
	// Alerts moved from a single settings.webhook_url to a table of
	// destinations. Carry an existing webhook over so nobody loses it.
	var legacy string
	if err := tx.QueryRow(`SELECT webhook_url FROM settings WHERE id = 1`).Scan(&legacy); err != nil && err != sql.ErrNoRows {
		return err
	}
	if strings.TrimSpace(legacy) == "" {
		return nil
	}
	ts := now()
	if _, err := tx.Exec(`
				INSERT INTO alert_destinations (name, type, enabled, url, smtp_port, smtp_security, created_at, updated_at)
				VALUES ('webhook', 'webhook', 1, ?, 587, 'starttls', ?, ?)`, legacy, ts, ts); err != nil {
		return err
	}
	return nil
}

func migrateToSchemaV14(tx *sql.Tx) error {
	// A destination can now choose which event kinds it wants; empty = all.
	return ensureColumn(tx, "alert_destinations", "events", `ALTER TABLE alert_destinations ADD COLUMN events TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV22(tx *sql.Tx) error {
	// The audit trail: an event can now record the operator who caused it (a
	// config apply, a model edit). System/BIRD events leave it empty.
	return ensureColumn(tx, "events", "actor", `ALTER TABLE events ADD COLUMN actor TEXT NOT NULL DEFAULT ''`)
}
