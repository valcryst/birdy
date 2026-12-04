package configdraft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// draftChangesFormat marks the payload a stored draft carries. A row written by
// another version is refused rather than decoded into changes it does not mean.
const draftChangesFormat = "birdy-config-draft/1"

// storedDraftChanges is the payload as it sits in the database: the format marker
// and the typed changes. Only this package writes or reads it.
type storedDraftChanges struct {
	Format  string          `json:"format"`
	Changes configmap.Draft `json:"changes"`
}

// encodeDraftChanges renders changes as the payload a draft row holds. A change
// set that asks for nothing is refused: it would read as "there is a draft" while
// an apply had nothing to write.
func encodeDraftChanges(changes configmap.Draft) (string, error) {
	empty, err := draftChangesEmpty(changes)
	if err != nil {
		return "", err
	}
	if empty {
		return "", errors.New("configdraft: the draft changes nothing")
	}
	raw, err := json.Marshal(storedDraftChanges{Format: draftChangesFormat, Changes: changes})
	if err != nil {
		return "", fmt.Errorf("configdraft: encode the draft changes: %w", err)
	}
	return string(raw), nil
}

// decodeDraftChanges reads the typed changes back. The payload is data from the
// database and it decides what an apply writes, so a foreign format, an unknown
// field or a change set that asks for nothing is an error.
func decodeDraftChanges(payload string) (configmap.Draft, error) {
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	var stored storedDraftChanges
	if err := decoder.Decode(&stored); err != nil {
		return configmap.Draft{}, fmt.Errorf("configdraft: decode the draft changes: %w", err)
	}
	if stored.Format != draftChangesFormat {
		return configmap.Draft{}, fmt.Errorf("configdraft: draft changes have format %q, want %q",
			stored.Format, draftChangesFormat)
	}
	empty, err := draftChangesEmpty(stored.Changes)
	if err != nil {
		return configmap.Draft{}, err
	}
	if empty {
		return configmap.Draft{}, errors.New("configdraft: the draft changes nothing")
	}
	return stored.Changes, nil
}

// draftChangesEmpty reports whether changes ask for nothing. It compares the
// encoded forms rather than listing the draft's fields, so a new kind of config
// change is covered without this check having to learn about it.
func draftChangesEmpty(changes configmap.Draft) (bool, error) {
	raw, err := json.Marshal(changes)
	if err != nil {
		return false, fmt.Errorf("configdraft: compare the draft changes: %w", err)
	}
	zero, err := json.Marshal(configmap.Draft{})
	if err != nil {
		return false, fmt.Errorf("configdraft: compare the draft changes: %w", err)
	}
	return bytes.Equal(raw, zero), nil
}
