package platform

import (
	"errors"
	"strings"
	"testing"
)

func TestNoIPv6DefaultDoesNotMaskFirewallFailure(t *testing.T) {
	b := &windowsKillSwitchBackend{ops: windowsKillSwitchOps{runOutput: func(name string, args ...string) (string, error) {
		if name == "netsh" && strings.Contains(strings.Join(args, " "), "add route") {
			return "", errors.New("access denied")
		}
		return "", nil
	}}}
	if _, err := b.engage(nil); err == nil {
		t.Fatal("reported success without IPv6 protection")
	}
}
