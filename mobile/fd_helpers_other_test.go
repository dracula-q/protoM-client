//go:build !unix

package mobile

import "testing"

// isFDClosed exists so platform-independent test files compile on systems
// without Unix pipe descriptors. Host FD tests skip via makePipeFD.
func isFDClosed(int) bool { return false }

// makePipeFD skips host FD ownership tests where OS pipes are unavailable.
func makePipeFD(t *testing.T) (readFD int, writeFD int) {
	t.Helper()
	t.Skip("host file-descriptor TUN tests require a Unix host")
	return -1, -1
}

// closeFD is a no-op on platforms without Unix descriptors.
func closeFD(int) error { return nil }
