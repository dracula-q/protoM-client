//go:build windows

package platform

import (
	"os/exec"
	"sort"
	"strings"
)

// DefaultRoutesFingerprint returns a deterministic fingerprint of the host's
// IPv4 and IPv6 default routes on Windows, excluding excludeIfName and protoM
// /1 split routes.
func DefaultRoutesFingerprint(excludeIfName string) string {
	var parts []string
	if out, err := exec.Command("route", "print", "-4", "0.0.0.0").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 5 && fields[0] == "0.0.0.0" && fields[1] == "0.0.0.0" {
				parts = append(parts, "v4:"+fields[2]+"@"+fields[3]+"#"+fields[4])
			}
		}
	}
	if out, err := exec.Command("netsh", "interface", "ipv6", "show", "route").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 6 && fields[3] == "::/0" {
				if excludeIfName != "" && strings.EqualFold(fields[4], excludeIfName) {
					continue
				}
				parts = append(parts, "v6:"+strings.Join(fields[4:], "@"))
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}
