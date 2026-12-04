//go:build unix

package store

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// LockConfigOperation excludes a local mode switch during the file and socket
// phase of an apply, before SQLite has a pending version to guard the switch.
// This advisory lock is separate from SQLite's own database locks.
func (s *Store) LockConfigOperation() (release func(), err error) {
	if s.diskPath == "" {
		return func() {}, nil
	}
	fd, err := unix.Open(s.diskPath, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("store: open config operation lock: %w", err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("store: lock config operation: %w", err)
	}
	return func() { _ = unix.Close(fd) }, nil
}
