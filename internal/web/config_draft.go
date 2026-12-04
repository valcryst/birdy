package web

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/store"
)

// localDraftInstance keys this install's config draft row. A constant rather than
// the router's label: renaming the instance must not orphan a draft an apply
// still resolves.
const localDraftInstance = "local"

// defaultConfigDrafts is the source New wires when the caller names none. The
// peer editor and an adaptive apply have to read the same row, so a nil source
// would let the editor store a draft the apply never sees.
func defaultConfigDrafts(log *slog.Logger, rows *store.Store, wired ConfigDraftSource) ConfigDraftSource {
	if wired != nil || rows == nil {
		return wired
	}
	drafts, err := configdraft.NewInstanceDrafts(rows, localDraftInstance)
	if err != nil {
		log.Warn("config drafts are unavailable; adaptive peer editing stays read-only", "error", err)
		return nil
	}
	return drafts
}

// ConfigDraftSource supplies edits against the source files, not the native
// model. An apply also needs the stored revision to claim those edits.
type ConfigDraftSource interface {
	PendingConfigDraft() (configmap.Draft, bool, error)
}

type configDraftLifecycle interface {
	ConfigDraftSource
	Instance() string
	CurrentDraft() (configdraft.Draft, bool, error)
	MarkApplied(draft configdraft.Draft, appliedHash string) (bool, error)
	ReturnToPending(draft configdraft.Draft) (bool, error)
	Confirm(draft configdraft.Draft) (bool, error)
	Discard(draft configdraft.Draft) (bool, error)
}

func (s *Server) draftLifecycle() (configDraftLifecycle, error) {
	if s.drafts == nil {
		return nil, nil
	}
	drafts, ok := s.drafts.(configDraftLifecycle)
	if !ok {
		return nil, errors.New("the wired config draft source cannot name and resolve a draft revision")
	}
	return drafts, nil
}

func (s *Server) pendingConfigDraft() (configmap.Draft, bool, error) {
	if s.drafts == nil {
		return configmap.Draft{}, false, nil
	}
	draft, ok, err := s.drafts.PendingConfigDraft()
	if err != nil {
		return configmap.Draft{}, false, fmt.Errorf("read the pending config draft: %w", err)
	}
	return draft, ok, nil
}

// The caller holds applyMu so a claim made before the pending version is
// recorded cannot be mistaken for an orphan.
func (s *Server) reconcileAdaptiveDraftLocked() error {
	drafts, err := s.draftLifecycle()
	if err != nil || drafts == nil {
		return err
	}
	draft, ok, err := drafts.CurrentDraft()
	if err != nil || !ok || draft.Pending() {
		return err
	}
	if _, pending, err := s.store.PendingConfigVersion(); err != nil {
		return err
	} else if pending {
		return nil
	}
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return err
	}
	if settings.AppliedConfigHash != "" && settings.AppliedConfigHash == draft.TargetHash {
		confirmed, err := drafts.Confirm(draft)
		if err != nil {
			return err
		}
		if confirmed {
			s.log.Info("consumed the config draft of a confirmed apply", "revision", draft.Revision)
		}
		return nil
	}
	returned, err := drafts.ReturnToPending(draft)
	if err != nil {
		return err
	}
	if returned {
		s.log.Info("returned an applied config draft to pending: no apply was waiting for it",
			"revision", draft.Revision)
	}
	return nil
}
