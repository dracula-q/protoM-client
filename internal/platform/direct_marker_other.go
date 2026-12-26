//go:build !linux || android

package platform

func StartDirectMarker() (int, func(), error) { return -1, nil, ErrUnsupported }
func OpenDirectMarker(fd int) (DirectSocketMarker, error) {
	_ = CloseFD(fd)
	return nil, ErrUnsupported
}
