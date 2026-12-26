//go:build linux && !android

package platform

import (
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// DefaultRoutesFingerprint returns a deterministic fingerprint of the host's
// IPv4 and IPv6 default routes (0.0.0.0/0 and ::/0), excluding loopback,
// excludeIfName (the TUN device), and protoM's own /1 routes.
// Changes to the default gateway or metric on the same interface produce a
// different fingerprint so network watchers refresh bypass routes promptly.
func DefaultRoutesFingerprint(excludeIfName string) string {
	v4 := readLinuxDefaultRoutesV4(excludeIfName)
	v6 := readLinuxDefaultRoutesV6(excludeIfName)
	if len(v4) == 0 && len(v6) == 0 {
		return ""
	}
	return "v4:" + strings.Join(v4, ",") + "|v6:" + strings.Join(v6, ",")
}

func readLinuxDefaultRoutesV4(excludeIfName string) []string {
	if raw, err := os.ReadFile("/proc/net/route"); err == nil {
		return parseProcNetRouteV4(string(raw), excludeIfName)
	}
	if out, err := exec.Command("ip", "-4", "route", "show", "default").Output(); err == nil {
		return parseIPDefaultRouteOutput(string(out), excludeIfName)
	}
	return nil
}

func readLinuxDefaultRoutesV6(excludeIfName string) []string {
	if raw, err := os.ReadFile("/proc/net/ipv6_route"); err == nil {
		return parseProcNetRouteV6(string(raw), excludeIfName)
	}
	if out, err := exec.Command("ip", "-6", "route", "show", "default").Output(); err == nil {
		return parseIPDefaultRouteOutput(string(out), excludeIfName)
	}
	return nil
}

func parseProcNetRouteV4(content, excludeIfName string) []string {
	var routes []string
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 {
			continue // header
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		iface := fields[0]
		dest := fields[1]
		gw := fields[2]
		flagsHex := fields[3]
		metric := fields[6]
		mask := fields[7]

		if iface == "lo" || (excludeIfName != "" && strings.EqualFold(iface, excludeIfName)) {
			continue
		}
		if dest != "00000000" || mask != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(flagsHex, 16, 32)
		if err != nil || flags&0x1 == 0 { // RTF_UP
			continue
		}
		routes = append(routes, iface+"@"+gw+"#"+metric)
	}
	sort.Strings(routes)
	return routes
}

func parseProcNetRouteV6(content, excludeIfName string) []string {
	var routes []string
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		dest := fields[0]
		destLen := fields[1]
		nextHop := fields[4]
		metric := fields[5]
		flagsHex := fields[8]
		iface := fields[9]

		if iface == "lo" || (excludeIfName != "" && strings.EqualFold(iface, excludeIfName)) {
			continue
		}
		if dest != "00000000000000000000000000000000" || destLen != "00" {
			continue
		}
		flags, err := strconv.ParseUint(flagsHex, 16, 32)
		if err != nil || flags&0x1 == 0 { // RTF_UP
			continue
		}
		routes = append(routes, iface+"@"+nextHop+"#"+metric)
	}
	sort.Strings(routes)
	return routes
}

func parseIPDefaultRouteOutput(out, excludeIfName string) []string {
	var routes []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "default ") {
			continue
		}
		fields := strings.Fields(line)
		dev := ""
		gw := ""
		metric := ""
		for i := 0; i < len(fields)-1; i++ {
			switch fields[i] {
			case "dev":
				dev = fields[i+1]
			case "via":
				gw = fields[i+1]
			case "metric":
				metric = fields[i+1]
			}
		}
		if dev == "lo" || (excludeIfName != "" && strings.EqualFold(dev, excludeIfName)) {
			continue
		}
		routes = append(routes, dev+"@"+gw+"#"+metric)
	}
	sort.Strings(routes)
	return routes
}
