//go:build unix

package tunnel

import (
	"errors"
	"syscall"
)

func isFatalWriteErrno(err error) bool {
	return errors.Is(err, syscall.EBADF) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ENODEV) ||
		errors.Is(err, syscall.ENXIO) ||
		errors.Is(err, syscall.EIO)
}
