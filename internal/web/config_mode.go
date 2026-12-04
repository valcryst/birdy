package web

import (
	"fmt"

	"github.com/floreabogdan/birdy/internal/store"
)

// configMode returns the config mode this instance runs: native, where birdy's
// renderer owns the config, or adaptive, where the operator's own files do. It is
// read once per page or action and never cached: only the local admin command
// changes it, but that change must reach the next request.
func (s *Server) configMode() (string, error) {
	settings, ok, err := s.store.GetSettings()
	if err != nil {
		return "", fmt.Errorf("read the config mode: %w", err)
	}
	if !ok {
		return store.ConfigModeNative, nil
	}
	return settings.ConfigMode, nil
}
