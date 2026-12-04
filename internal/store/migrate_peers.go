package store

import (
	"database/sql"
	"fmt"
)

func migrateToSchemaV2(tx *sql.Tx) error {
	// Peers grew a role (which drives community tagging) and an
	// enforce-first-AS switch; "kind" and the single export prefix set are
	// subsumed by roles and export policies respectively.
	if err := ensureColumn(tx, "peers", "role", `ALTER TABLE peers ADD COLUMN role TEXT NOT NULL DEFAULT 'upstream'`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "peers", "enforce_first_as", `ALTER TABLE peers ADD COLUMN enforce_first_as INTEGER NOT NULL DEFAULT 1`); err != nil {
		return err
	}
	if err := migrateLegacyPeerKind(tx); err != nil {
		return err
	}
	if err := migrateLegacyPeerExportSet(tx); err != nil {
		return err
	}
	return seedPolicies(tx)
}

func migrateLegacyPeerKind(tx *sql.Tx) error {
	has, err := hasColumn(tx, "peers", "kind")
	if err != nil || !has {
		return err
	}
	if _, err := tx.Exec(`UPDATE peers SET role = 'ibgp' WHERE kind = 'ibgp'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE peers DROP COLUMN kind`); err != nil {
		return fmt.Errorf("drop peers.kind: %w", err)
	}
	return nil
}

func migrateLegacyPeerExportSet(tx *sql.Tx) error {
	// The old peers.export_set_id is replaced by export policies. Nothing
	// migrates it: a peer that announced a set now needs an export policy
	// naming that set, which is a decision, not a mechanical rewrite.
	has, err := hasColumn(tx, "peers", "export_set_id")
	if err != nil || !has {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE peers DROP COLUMN export_set_id`); err != nil {
		return fmt.Errorf("drop peers.export_set_id: %w", err)
	}
	return nil
}

func migrateToSchemaV8(tx *sql.Tx) error {
	// iBGP used to render "import all; export all;", which readvertises eBGP
	// routes with their original next hop. Unless the IGP carries every peering
	// subnet, the receiving router cannot resolve it and traffic is black-holed.
	// Default the fix ON; an operator who wants stock BIRD behaviour opts out.
	if err := ensureColumn(tx, "peers", "next_hop_self", `ALTER TABLE peers ADD COLUMN next_hop_self INTEGER NOT NULL DEFAULT 1`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "peers", "rr_client", `ALTER TABLE peers ADD COLUMN rr_client INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "settings", "rr_cluster_id", `ALTER TABLE settings ADD COLUMN rr_cluster_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	// The escape hatch: config birdy does not model, appended verbatim.
	return ensureColumn(tx, "settings", "raw_config", `ALTER TABLE settings ADD COLUMN raw_config TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV11(tx *sql.Tx) error {
	// eBGP export transforms: prepend our AS to steer inbound traffic, attach
	// communities to signal upstreams, and a drain flag for RFC 8326 graceful
	// shutdown before maintenance.
	if err := ensureColumn(tx, "peers", "prepend_count", `ALTER TABLE peers ADD COLUMN prepend_count INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := ensureColumn(tx, "peers", "export_communities", `ALTER TABLE peers ADD COLUMN export_communities TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return ensureColumn(tx, "peers", "drained", `ALTER TABLE peers ADD COLUMN drained INTEGER NOT NULL DEFAULT 0`)
}

func migrateToSchemaV18(tx *sql.Tx) error {
	// RFC 9234 BGP roles / Only-To-Customer. Off by default: turning it on for
	// an existing peer can reset the session if the far end has a conflicting
	// role, so it stays a deliberate per-peer opt-in.
	return ensureColumn(tx, "peers", "bgp_role", `ALTER TABLE peers ADD COLUMN bgp_role INTEGER NOT NULL DEFAULT 0`)
}

func migrateToSchemaV20(tx *sql.Tx) error {
	// Per-peer GTSM (RFC 5082) and graceful-restart negotiation. GTSM defaults
	// off; graceful restart defaults to "aware", which is BIRD's own default.
	if err := ensureColumn(tx, "peers", "gtsm", `ALTER TABLE peers ADD COLUMN gtsm INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	return ensureColumn(tx, "peers", "graceful_restart", `ALTER TABLE peers ADD COLUMN graceful_restart TEXT NOT NULL DEFAULT 'aware'`)
}

func migrateToSchemaV28(tx *sql.Tx) error {
	// Link-local IPv6 addresses require BIRD to know which interface the
	// neighbor sits on; without it BIRD rejects the config with "Link-local
	// addresses require defined interface".
	return ensureColumn(tx, "peers", "interface", `ALTER TABLE peers ADD COLUMN interface TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV29(tx *sql.Tx) error {
	// Per-neighbor inbound tagging: operators can identify routes learned
	// from a route server, downstream, or other specific session using
	// standard or large communities from the named community library.
	return ensureColumn(tx, "peers", "import_communities", `ALTER TABLE peers ADD COLUMN import_communities TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV35(tx *sql.Tx) error {
	// Existing iBGP sessions default to 'all' so an upgrade renders their
	// export byte-for-byte as before: a full mesh keeps carrying everything.
	return ensureColumn(tx, "peers", "ibgp_export_default", `ALTER TABLE peers ADD COLUMN ibgp_export_default TEXT NOT NULL DEFAULT 'all'`)
}

func migrateToSchemaV37(tx *sql.Tx) error {
	// A tunneled BGP neighbor's inner address is not enough to protect the
	// session when full routes are exported to the host FIB. Record the outer
	// GRE/WireGuard/IPsec endpoint so every covering BGP route is rejected by
	// the generated kernel filter and the tunnel cannot route through itself.
	return ensureColumn(tx, "peers", "transport_endpoint", `ALTER TABLE peers ADD COLUMN transport_endpoint TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV38(tx *sql.Tx) error {
	// Peer templates. An existing peers table gains the link and the override
	// list; NULL is "owns its own shape", so every pre-existing peer is unlinked
	// and renders byte-for-byte as before. SQLite only allows a REFERENCES column
	// to be added with a NULL default, which is the default we want.
	if err := ensureColumn(tx, "peers", "template_id", `ALTER TABLE peers ADD COLUMN template_id INTEGER REFERENCES peer_templates(id) ON DELETE RESTRICT`); err != nil {
		return err
	}
	return ensureColumn(tx, "peers", "template_overrides", `ALTER TABLE peers ADD COLUMN template_overrides TEXT NOT NULL DEFAULT ''`)
}

func migrateToSchemaV39(tx *sql.Tx) error {
	// Per-session BFD timers, on peers and on the templates that govern them.
	// 0 is "BIRD's default", so every existing session keeps rendering a bare
	// `bfd;` until someone sets a timer.
	for _, table := range []string{"peers", "peer_templates"} {
		for _, column := range []string{"bfd_interval", "bfd_multiplier"} {
			ddl := fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s INTEGER NOT NULL DEFAULT 0`, table, column)
			if err := ensureColumn(tx, table, column, ddl); err != nil {
				return err
			}
		}
	}
	return nil
}
