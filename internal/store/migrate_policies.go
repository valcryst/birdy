package store

import "database/sql"

func migrateToSchemaV4(tx *sql.Tx) error {
	// Origin-AS filtering: "accept only what this peer originates" (per
	// peer, since it needs the peer's own ASN) and "accept only origins in
	// this AS set" (per policy, so it can be shared).
	if err := ensureColumn(tx, "peers", "origin_peer_only", `ALTER TABLE peers ADD COLUMN origin_peer_only INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	return ensureColumn(tx, "policies", "origin_as_set_id", `ALTER TABLE policies ADD COLUMN origin_as_set_id INTEGER REFERENCES as_sets(id)`)
}

func migrateToSchemaV5(tx *sql.Tx) error {
	// RPKI origin validation: off, log-only, or reject invalids.
	return ensureColumn(tx, "policies", "rov", `ALTER TABLE policies ADD COLUMN rov TEXT NOT NULL DEFAULT 'off'`)
}

func migrateToSchemaV12(tx *sql.Tx) error {
	// A policy can match a single community: import rejects a route carrying
	// it, export accepts one: the customer-signalling pattern.
	return ensureColumn(tx, "policies", "match_community", `ALTER TABLE policies ADD COLUMN match_community TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV15(tx *sql.Tx) error {
	// BFD per peer, and RFC 7999 blackhole acceptance per import policy.
	if err := ensureColumn(tx, "peers", "bfd", `ALTER TABLE peers ADD COLUMN bfd INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	return ensureColumn(tx, "policies", "accept_blackhole", `ALTER TABLE policies ADD COLUMN accept_blackhole INTEGER NOT NULL DEFAULT 0`)
}
