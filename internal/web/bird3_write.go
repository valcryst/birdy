package web

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/floreabogdan/birdy/internal/birdc"
	"github.com/floreabogdan/birdy/internal/birdversion"
	"github.com/floreabogdan/birdy/internal/store"
)

type bird3Writer interface {
	Mode() birdc.Mode
	Status(context.Context) (birdc.Status, error)
	DaemonConfigPath(context.Context) (string, error)
	ReconfigureArmed(context.Context) (bool, error)
}

func (s *Server) bird3Writer() bird3Writer {
	if c, ok := s.client.(bird3Writer); ok && c.Mode() == birdc.Mode3 {
		return c
	}
	return nil
}

// Check before changing files. Mutating socket commands also check the version
// on their own connection, which may have reached a replacement daemon.
func (s *Server) checkBird3Write(ctx context.Context, c bird3Writer) error {
	status, err := c.Status(ctx)
	if err != nil {
		return fmt.Errorf("cannot check the BIRD control socket: %w", err)
	}
	if err := birdversion.CheckDaemon(status.Version); err != nil {
		return err
	}
	if err := birdversion.CheckBinary(ctx, s.birdBinary); err != nil {
		return err
	}
	path, err := c.DaemonConfigPath(ctx)
	if err != nil {
		return fmt.Errorf("cannot verify the daemon's config path: %w", err)
	}
	if filepath.Clean(path) != filepath.Clean(s.birdConfPath) {
		return fmt.Errorf("--bird-conf is %s but BIRD loads %s", s.birdConfPath, path)
	}
	return nil
}

// A pending apply restores the last confirmed config on disk. A different
// file set may belong to a newer external reconfigure, not this apply.
func (s *Server) checkPendingFiles() error {
	settings, _, err := s.store.GetSettings()
	if err != nil {
		return err
	}
	if settings.ConfigMode == store.ConfigModeAdaptive {
		// An adaptive restore writes only the files it can prove the pending apply
		// left behind (see restoreAdaptiveFiles) and leaves every other file as it
		// is, so an edit made outside birdy does not block a rollback or the timeout
		// reconcile. A confirm checks the same attribution before it writes.
		return nil
	}
	if auth, _, err := s.birdConfState(settings.AppliedConfigHash); err != nil {
		return err
	} else if !auth.canApply() {
		return fmt.Errorf("bird.conf changed outside birdy; not modifying files or reloading filters")
	}
	return nil
}
