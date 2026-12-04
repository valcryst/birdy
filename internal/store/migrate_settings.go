package store

import "database/sql"

func migrateToSchemaV1(tx *sql.Tx) error {
	// Databases created before M2 have a settings table with no router_id.
	if err := ensureColumn(tx, "settings", "router_id", `ALTER TABLE settings ADD COLUMN router_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return seedStarterPack(tx)
}

func migrateToSchemaV10(tx *sql.Tx) error {
	// The authorship guard. This is the sha256 of the exact bytes birdy last
	// wrote to bird.conf and that BIRD is running. Empty means birdy has
	// never written the file, so it must not overwrite a config it did not
	// author without the operator explicitly adopting the router first.
	return ensureColumn(tx, "settings", "applied_config_hash", `ALTER TABLE settings ADD COLUMN applied_config_hash TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV24(tx *sql.Tx) error {
	// The access whitelist is an application-level IP allow-list. Defaults to
	// 0.0.0.0/0 (allow all) so an upgrade never locks anyone out.
	return ensureColumn(tx, "settings", "access_whitelist", `ALTER TABLE settings ADD COLUMN access_whitelist TEXT NOT NULL DEFAULT '0.0.0.0/0'`)
}

func migrateToSchemaV26(tx *sql.Tx) error {
	// Pin the preferred source address (krt_prefsrc) on routes birdy exports
	// to the kernel FIB: the address the kernel stamps as the source of
	// locally-originated traffic to those destinations, typically a loopback.
	// One per family; empty (the default) leaves kernel export disabled.
	if err := ensureColumn(tx, "settings", "kernel_prefsrc_v4", `ALTER TABLE settings ADD COLUMN kernel_prefsrc_v4 TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return ensureColumn(tx, "settings", "kernel_prefsrc_v6", `ALTER TABLE settings ADD COLUMN kernel_prefsrc_v6 TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV30(tx *sql.Tx) error {
	// Installing selected BGP routes into the host FIB is deliberately
	// opt-in per family. Existing routers stay fail-closed across upgrade.
	if err := ensureColumn(tx, "settings", "kernel_export_bgp_v4", `ALTER TABLE settings ADD COLUMN kernel_export_bgp_v4 INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "settings", "kernel_export_bgp_v6", `ALTER TABLE settings ADD COLUMN kernel_export_bgp_v6 INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	// Existing routers rendered `export all` and installed every BGP route in
	// the kernel FIB; switching them to `export none` would drop those routes on
	// the next apply, so keep both families on for a database with settings.
	var hasSettings int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM settings WHERE id = 1`).Scan(&hasSettings); err != nil {
		return err
	}
	if hasSettings == 0 {
		return nil
	}
	if _, err := tx.Exec(`UPDATE settings SET kernel_export_bgp_v4 = 1, kernel_export_bgp_v6 = 1 WHERE id = 1`); err != nil {
		return err
	}
	return nil
}

func migrateToSchemaV31(tx *sql.Tx) error {
	// Update checks track either signed stable releases or the main
	// development branch. Stable is the conservative upgrade default.
	return ensureColumn(tx, "settings", "update_channel", `ALTER TABLE settings ADD COLUMN update_channel TEXT NOT NULL DEFAULT 'stable'`)
}

func migrateToSchemaV32(tx *sql.Tx) error {
	return ensureColumn(tx, "settings", "instance_api_token_hash", `ALTER TABLE settings ADD COLUMN instance_api_token_hash TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV40(tx *sql.Tx) error {
	// Host names the browser UI answers to, against DNS rebinding. Empty on
	// upgrade: IP addresses and localhost always work, so an operator who
	// browsed by name gets in by IP or tunnel and adds the name; a default
	// that guessed names would be the hole this closes.
	return ensureColumn(tx, "settings", "allowed_hosts", `ALTER TABLE settings ADD COLUMN allowed_hosts TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV41(tx *sql.Tx) error {
	// Two production fixes, both rendered only when set so existing configs stay
	// byte-for-byte the same: an RTR server's highest protocol version (0: BIRD's
	// default) for a cache that refuses RTR v2, and the kernel protocols' netlink
	// receive buffer in MiB (0: BIRD's default) for a full-table router whose
	// kernel drops netlink messages.
	if err := ensureColumn(tx, "rpki_servers", "max_version", `ALTER TABLE rpki_servers ADD COLUMN max_version INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	return ensureColumn(tx, "settings", "kernel_netlink_rx_buffer_mb", `ALTER TABLE settings ADD COLUMN kernel_netlink_rx_buffer_mb INTEGER NOT NULL DEFAULT 0`)
}
