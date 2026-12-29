//go:build linux && !android

package desktopshared

import "strings"

// Up to the first 4 KiB of the child process's diagnostics. Never forward
// arbitrary child output to the UI: it may contain local paths or profile data.
// The parent reads the buffer only after cmd.Wait completes.
type helperStderr struct {
	buf [4096]byte
	n   int
}

func (d *helperStderr) Write(p []byte) (int, error) {
	d.n += copy(d.buf[d.n:], p)
	return len(p), nil
}

func (d *helperStderr) reason() string {
	for _, line := range strings.Split(string(d.buf[:d.n]), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "error: unknown subcommand") && strings.Contains(line, "_tun-helper-install"):
			return "the installer subcommand is missing; reinstall the matching Linux client bundle"
		case strings.HasPrefix(line, "flag provided but not defined:"):
			return "the helper rejected a command-line option; check that the GUI and helper are from the same release"
		case strings.HasPrefix(line, "panic:"), strings.HasPrefix(line, "fatal error:"):
			return "the helper process crashed before startup"
		case strings.HasPrefix(line, "Usage:") || strings.HasPrefix(line, "Usage of "):
			return "the helper rejected its command-line arguments"
		}
	}
	return ""
}
