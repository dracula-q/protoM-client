// Package appversion holds the protoM client release version injected at build time.
package appversion

import "strings"

// Version is the client version shown in the UI and compared by the updater.
// Release builds override it with:
//
//	-ldflags "-X github.com/dracula-q/protoM-client/internal/appversion.Version=$PROTOM_VERSION_NAME"
//
// Local builds keep the default "dev", which updater.ParseVersion treats as
// older than any published release. transport.Version is the SDK protocol
// version ("1.0") and must not be used for client update comparisons.
var Version = "dev"

// Current returns the trimmed build version, falling back to "dev" when an
// empty value was injected through ldflags.
func Current() string {
	if v := strings.TrimSpace(Version); v != "" {
		return v
	}
	return "dev"
}
