//go:build !windows

package store

import (
	"crypto/rand"
	"io"
	"os"
	"syscall"
)

// lockFile takes flock(2) on the container: shared for readers, exclusive for
// writers. With noBlock it returns (false, nil) instead of waiting.
func lockFile(f *os.File, exclusive, noBlock bool) (bool, error) {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if noBlock {
		how |= syscall.LOCK_NB
	}
	err := syscall.Flock(int(f.Fd()), how)
	if err == syscall.EWOULDBLOCK {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func randReader() io.Reader { return rand.Reader }
