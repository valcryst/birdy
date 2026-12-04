//go:build !unix

package store

import "errors"

func (s *Store) LockConfigOperation() (func(), error) {
	return nil, errors.New("store: config operations require an advisory file lock on this platform")
}
