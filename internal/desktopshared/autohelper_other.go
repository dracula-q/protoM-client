//go:build (!linux && !windows) || android

package desktopshared

import (
	"context"
	"github.com/dracula-q/protoM-client/internal/platform"
)

func CanAutoElevateTunHelper() bool                                      { return false }
func EnsureTunHelper(_ context.Context, explicit string) (string, error) { return explicit, nil }
func OpenStandaloneTun(cfg platform.TunConfig) (platform.TunDevice, error) {
	return platform.OpenTun(cfg)
}
func RunAutoHelper() error { return platform.ErrUnsupported }
