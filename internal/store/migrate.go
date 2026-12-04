package store

import (
	"database/sql"
	"fmt"
)

// schemaVersion is the migration level this build expects. Bump it and append
// a step to schemaMigrations when the shape of an existing database has to
// change.
const schemaVersion = 43

// schemaMigration is one forward-only step of the schema history. The steps run
// in slice order inside one transaction; version is the schema level the step
// belongs to, and it runs only when the database is older than that.
type schemaMigration struct {
	version int
	apply   func(*sql.Tx) error
}

// schemaMigrations is the schema history in execution order, not sorted by
// version: v17 is listed before v16, and existing databases have always applied
// the steps in this order.
var schemaMigrations = [...]schemaMigration{
	{1, migrateToSchemaV1},
	{2, migrateToSchemaV2},
	{3, migrateToSchemaV3},
	{4, migrateToSchemaV4},
	{5, migrateToSchemaV5},
	// A fresh install should have somewhere to put its own aggregates, and
	// EXPORT_OWN should already point at it.
	{6, seedAnnounceSets},
	// A public RTR endpoint, disabled, so RPKI is one click away without
	// birdy ever dialling out on its own.
	{7, seedRPKIServers},
	{8, migrateToSchemaV8},
	{9, migrateToSchemaV9},
	{10, migrateToSchemaV10},
	{11, migrateToSchemaV11},
	{12, migrateToSchemaV12},
	{13, migrateToSchemaV13},
	{14, migrateToSchemaV14},
	{15, migrateToSchemaV15},
	{17, migrateToSchemaV17},
	{16, migrateToSchemaV16},
	{18, migrateToSchemaV18},
	{19, migrateToSchemaV19},
	{20, migrateToSchemaV20},
	{21, migrateToSchemaV21},
	{22, migrateToSchemaV22},
	// The named-communities library. Seed the well-known ones so it is not
	// empty on an existing database.
	{23, seedCommunities},
	{24, migrateToSchemaV24},
	{25, migrateToSchemaV25},
	{26, migrateToSchemaV26},
	{27, migrateToSchemaV27},
	{28, migrateToSchemaV28},
	{29, migrateToSchemaV29},
	{30, migrateToSchemaV30},
	{31, migrateToSchemaV31},
	{32, migrateToSchemaV32},
	{33, migrateToSchemaV33},
	{34, migrateToSchemaV34},
	{35, migrateToSchemaV35},
	{36, migrateToSchemaV36},
	{37, migrateToSchemaV37},
	{38, migrateToSchemaV38},
	{39, migrateToSchemaV39},
	{40, migrateToSchemaV40},
	{41, migrateToSchemaV41},
	{42, migrateToSchemaV42},
	{43, migrateToSchemaV43},
}

// migrate brings an existing database up to schemaVersion. The CREATE TABLE
// statements in schema.go are all IF NOT EXISTS and run unconditionally, so
// migrations here only handle what that cannot express: new columns on tables
// that already exist, and one-time data seeding.
//
// birdy's database is a single file the user can snapshot and restore, so
// migrations must be forward-only and safe to re-run.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if version > schemaVersion {
		// Open has already refused this (checkNotNewer); never treat a database
		// from the future as up to date.
		return newerSchemaError(version)
	}
	if version == schemaVersion {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, migration := range schemaMigrations {
		if version >= migration.version {
			continue
		}
		if err := migration.apply(tx); err != nil {
			return err
		}
	}

	// PRAGMA does not accept bind parameters.
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return fmt.Errorf("set user_version: %w", err)
	}
	return tx.Commit()
}

// checkNotNewer refuses a database whose schema is ahead of this binary, written
// by a newer birdy and opened after a downgrade or a restore onto a router that
// was not upgraded. Its tables may have a shape this code does not understand,
// and carrying on risks writing wrong data into the one file that holds the
// whole model. Open calls it before touching the schema.
func checkNotNewer(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if version > schemaVersion {
		return newerSchemaError(version)
	}
	return nil
}

func newerSchemaError(version int) error {
	return fmt.Errorf("database schema %d is newer than this birdy (%d); upgrade birdy or restore an older snapshot", version, schemaVersion)
}

func hasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false, fmt.Errorf("table_info(%s): %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, ctype      string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func ensureColumn(tx *sql.Tx, table, column, ddl string) error {
	has, err := hasColumn(tx, table, column)
	if err != nil || has {
		return err
	}
	if _, err := tx.Exec(ddl); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}
