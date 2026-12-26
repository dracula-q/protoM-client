//go:build android

package mobile

import "github.com/dracula-q/protoM-client/internal/platform"

func adoptTunFD(fd int, mtu int) (platform.TunDevice, error) {
	return platform.AdoptTunFD(fd, mtu)
}
