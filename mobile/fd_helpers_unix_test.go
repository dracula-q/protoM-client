//go:build unix

package mobile

import (
	"errors"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// isFDClosed reports whether fd is no longer open in the current process.
func isFDClosed(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return errors.Is(err, syscall.EBADF)
}

// makePipeFD creates a close-on-exec pipe for exercising host TUN descriptor
// ownership on Unix hosts.
func makePipeFD(t *testing.T) (readFD int, writeFD int) {
	t.Helper()
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
		t.Fatalf("pipe2: %v", err)
	}
	return fds[0], fds[1]
}

// closeFD closes a test file descriptor.
func closeFD(fd int) error { return unix.Close(fd) }
