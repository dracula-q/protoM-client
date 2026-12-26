//go:build !unix

package mobile

import (
	"errors"

	"github.com/dracula-q/protoM-client/internal/platform"
)

func adoptTunFD(int, int) (platform.TunDevice, error) {
	return nil, errors.New("mobile: TUN file descriptor adoption is unsupported on this OS")
}
