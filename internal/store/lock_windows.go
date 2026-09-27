//go:build windows

package store

import (
	"crypto/rand"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes LockFileEx on the container. Blocking semantics match
// flock(2); with noBlock a busy file returns (false, nil).
func lockFile(f *os.File, exclusive, noBlock bool) (bool, error) {
	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if noBlock {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, new(windows.Overlapped))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
}

func randReader() io.Reader { return rand.Reader }
