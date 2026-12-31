//go:build unix

package plugin

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func unsupportedDirSync(error) bool { return false }

func tryStageLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
