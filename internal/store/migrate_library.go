package store

import "database/sql"

func migrateToSchemaV3(tx *sql.Tx) error {
	// The bogon lists move out of the Library and into Settings: they are
	// referenced by name from every generated filter, so they must not be
	// renamed, deleted, or picked from a dropdown as if they were a normal set.
	if err := ensureColumn(tx, "prefix_sets", "system", `ALTER TABLE prefix_sets ADD COLUMN system INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE prefix_sets SET system = 1, originate = 0 WHERE name IN (?, ?)`, BogonSetV4, BogonSetV6); err != nil {
		return err
	}
	if err := seedBogonASNsIfEmpty(tx); err != nil {
		return err
	}
	return seedPolicies(tx) // adds EXPORT_OWN
}

func seedBogonASNsIfEmpty(tx *sql.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM bogon_asns`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	return replaceBogonASNs(tx, DefaultBogonASNs())
}

func migrateToSchemaV9(tx *sql.Tx) error {
	// An originated aggregate is an anchor route, and what it does with the
	// traffic it attracts is a choice: drop it silently (blackhole) or say so
	// (unreachable / prohibit). It used to always be blackhole.
	return ensureColumn(tx, "prefix_sets", "originate_action", `ALTER TABLE prefix_sets ADD COLUMN originate_action TEXT NOT NULL DEFAULT 'blackhole'`)
}

func migrateToSchemaV17(tx *sql.Tx) error {
	// A prefix set can be expanded from an IRR AS-SET with bgpq4.
	return ensureColumn(tx, "prefix_sets", "source", `ALTER TABLE prefix_sets ADD COLUMN source TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV21(tx *sql.Tx) error {
	// A prefix set expanded from an IRR AS-SET can be kept current on a timer;
	// auto_refresh opts it in; last_refreshed and refresh_error record the outcome.
	if err := ensureColumn(tx, "prefix_sets", "auto_refresh", `ALTER TABLE prefix_sets ADD COLUMN auto_refresh INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "prefix_sets", "last_refreshed", `ALTER TABLE prefix_sets ADD COLUMN last_refreshed TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return ensureColumn(tx, "prefix_sets", "refresh_error", `ALTER TABLE prefix_sets ADD COLUMN refresh_error TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV25(tx *sql.Tx) error {
	// An AS set can now be expanded from its IRR AS-SET with bgpq4, on demand
	// or on a timer, the same deal prefix sets got in v17/v21.
	if err := ensureColumn(tx, "as_sets", "auto_refresh", `ALTER TABLE as_sets ADD COLUMN auto_refresh INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "as_sets", "last_refreshed", `ALTER TABLE as_sets ADD COLUMN last_refreshed TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return ensureColumn(tx, "as_sets", "refresh_error", `ALTER TABLE as_sets ADD COLUMN refresh_error TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV27(tx *sql.Tx) error {
	// A prefix set can be switched off without deleting it: its define and any
	// originator stop rendering, like disabling a peer. Stored as `disabled`
	// rather than `enabled` so the column's zero value is "on", which is what
	// every set that predates this migration must stay.
	return ensureColumn(tx, "prefix_sets", "disabled", `ALTER TABLE prefix_sets ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0`)
}
