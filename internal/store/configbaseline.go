package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// ConfigBaseline is the on-disk state of a hand-written config birdy has taken
// over: the files it resolves to with their SHA-256 and the digest of the
// logical config they add up to. An apply compares the files against it to tell
// an outside edit from one birdy may overwrite.
type ConfigBaseline struct {
	Root  string `json:"root"`
	Entry string `json:"entry"`
	// Files keeps the include order: the logical hash covers the concatenation.
	Files       []ConfigBaselineFile `json:"files"`
	LogicalHash string               `json:"logical_hash"`
}

// ConfigBaselineFile is one file of a baseline with the digest it had.
type ConfigBaselineFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Empty reports whether no baseline was recorded, which is the normal state in
// native mode.
func (b ConfigBaseline) Empty() bool {
	return b.Root == "" && b.Entry == "" && len(b.Files) == 0 && b.LogicalHash == ""
}

// Validate reports why the baseline cannot be persisted, or "" when it can: a
// baseline missing a part would let an apply compare the files against nothing.
func (b ConfigBaseline) Validate() string {
	switch {
	case strings.TrimSpace(b.Root) == "":
		return "config baseline has no root"
	case strings.TrimSpace(b.Entry) == "":
		return "config baseline has no entry file"
	case len(b.Files) == 0:
		return "config baseline has no files"
	case !isSHA256Hex(b.LogicalHash):
		return fmt.Sprintf("config baseline logical hash %q is not a SHA-256 digest", b.LogicalHash)
	}
	seen := make(map[string]struct{}, len(b.Files))
	for _, f := range b.Files {
		if strings.TrimSpace(f.Path) == "" {
			return "config baseline holds a file without a path"
		}
		if !isSHA256Hex(f.SHA256) {
			return fmt.Sprintf("config baseline file %q: %q is not a SHA-256 digest", f.Path, f.SHA256)
		}
		// BIRD reads a doubled include twice; a baseline that counts a file once
		// would then match a logical config it does not describe.
		if _, dup := seen[f.Path]; dup {
			return fmt.Sprintf("config baseline lists %q twice", f.Path)
		}
		seen[f.Path] = struct{}{}
	}
	return ""
}

func isSHA256Hex(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func encodeConfigBaseline(b ConfigBaseline) (string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", fmt.Errorf("store: encode config baseline: %w", err)
	}
	return string(raw), nil
}

// decodeConfigBaseline reads the stored JSON; an empty column is the documented
// "no baseline" state, not a decode failure.
func decodeConfigBaseline(raw string) (ConfigBaseline, error) {
	if strings.TrimSpace(raw) == "" {
		return ConfigBaseline{}, nil
	}
	var b ConfigBaseline
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return ConfigBaseline{}, fmt.Errorf("store: decode config baseline: %w", err)
	}
	return b, nil
}

// saveConfigBaseline writes the JSON form inside tx, so a confirm can advance
// it in the same transaction as the applied hash and the version.
func saveConfigBaseline(tx *sql.Tx, b ConfigBaseline, ts string) error {
	raw, err := encodeConfigBaseline(b)
	if err != nil {
		return err
	}
	return writeConfigBaselineColumn(tx, raw, ts)
}

// clearConfigBaseline blanks the column inside tx, so a native install cannot
// carry a stale baseline that a later switch would take for the current state.
func clearConfigBaseline(tx *sql.Tx, ts string) error {
	return writeConfigBaselineColumn(tx, "", ts)
}

// writeConfigBaselineColumn upserts, so a switch that runs before the identity
// row was saved still records its baseline.
func writeConfigBaselineColumn(tx *sql.Tx, raw, ts string) error {
	_, err := tx.Exec(`
		INSERT INTO settings (id, config_baseline, created_at, updated_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_baseline = excluded.config_baseline,
			updated_at = excluded.updated_at
	`, raw, ts, ts)
	if err != nil {
		return fmt.Errorf("store: save config baseline: %w", err)
	}
	return nil
}
