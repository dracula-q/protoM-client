package gui

import (
	"strings"

	"github.com/dracula-q/protoM-client/internal/appversion"
	transport "github.com/dracula-q/protoM/apis/client"
)

// AppVersion returns the client release version injected via ldflags into
// internal/appversion.Version, falling back to the SDK transport version when
// the build-time variable is empty (for example older embedders/tests).
func AppVersion() string {
	if v := strings.TrimSpace(appversion.Version); v != "" {
		return v
	}
	return strings.TrimSpace(transport.Version)
}

func appVersion() string { return AppVersion() }
