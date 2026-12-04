package store

import "database/sql"

func migrateToSchemaV16(tx *sql.Tx) error {
	// Which BGP sessions were established when a config was applied, so the
	// pending panel can flag any that regressed.
	return ensureColumn(tx, "config_versions", "baseline_sessions", `ALTER TABLE config_versions ADD COLUMN baseline_sessions TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV19(tx *sql.Tx) error {
	// The rendered config is now written as bird.conf plus a birdy.d/ of
	// per-section includes. A pending apply records the exact file set so
	// confirm and re-apply write what was armed, not a fresh render.
	return ensureColumn(tx, "config_versions", "config_files", `ALTER TABLE config_versions ADD COLUMN config_files TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV43(tx *sql.Tx) error {
	// Config mode and the adaptive file baseline. Native is the default for
	// every existing install, so nothing changes for a router that lets birdy
	// render its config; adaptive is opt-in through an explicit adoption.
	// The baseline column starts empty, which is the documented "none".
	if err := ensureColumn(tx, "settings", "config_mode", `ALTER TABLE settings ADD COLUMN config_mode TEXT NOT NULL DEFAULT 'native'`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "settings", "config_baseline", `ALTER TABLE settings ADD COLUMN config_baseline TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	// Every version written before this one came from the renderer, which is
	// what the column defaults say; a history reapply across the mode boundary
	// is refused upstream.
	for _, column := range []struct {
		name string
		ddl  string
	}{
		{"mode", `ALTER TABLE config_versions ADD COLUMN mode TEXT NOT NULL DEFAULT 'native'`},
		{"file_format", `ALTER TABLE config_versions ADD COLUMN file_format TEXT NOT NULL DEFAULT 'rendered'`},
		{"target_version", `ALTER TABLE config_versions ADD COLUMN target_version TEXT NOT NULL DEFAULT ''`},
	} {
		if err := ensureColumn(tx, "config_versions", column.name, column.ddl); err != nil {
			return err
		}
	}
	return nil
}
