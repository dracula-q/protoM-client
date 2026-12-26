//go:build !unix

package tunnel

func isFatalWriteErrno(error) bool {
	return false
}
