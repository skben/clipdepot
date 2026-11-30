//go:build windows

package daemon

import (
	"errors"
	"os"
)

// ErrAlreadyRunning means another daemon holds the lock.
var ErrAlreadyRunning = errors.New("daemon already running")

// On Windows an exclusively opened file acts as the lock (Phase 3: named mutex).
func acquireLock(path string) (func(), error) {
	_ = os.Remove(path) // fails while another process holds it open
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, ErrAlreadyRunning
	}
	return func() { f.Close(); os.Remove(path) }, nil
}
