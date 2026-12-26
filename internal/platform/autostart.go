package platform

import (
	"fmt"
	"os"
	"strings"
)

const (
	defaultAutostartAppID = "protom"
	defaultAutostartName  = "protoM"
)

// AutostartOptions configures a user-login autostart entry.
type AutostartOptions struct {
	AppID    string   // unique entry identifier (default "protom")
	Name     string   // display name (default "protoM")
	ExecPath string   // path to executable (default os.Executable())
	Args     []string // optional command-line arguments (e.g. ["--minimized"])
	Comment  string   // optional description for XDG .desktop entry
	Hidden   bool     // optional XDG Hidden flag
}

func (o AutostartOptions) normalize(requireExec bool) (AutostartOptions, error) {
	out := o
	out.AppID = sanitizeAutostartID(out.AppID)
	if strings.TrimSpace(out.Name) == "" {
		out.Name = defaultAutostartName
	}
	if strings.TrimSpace(out.ExecPath) == "" && requireExec {
		exe, err := os.Executable()
		if err != nil {
			return AutostartOptions{}, fmt.Errorf("platform: resolve executable path for autostart: %w", err)
		}
		out.ExecPath = exe
	}
	return out, nil
}

func sanitizeAutostartID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return defaultAutostartAppID
	}
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), ".")
	if res == "" {
		return defaultAutostartAppID
	}
	return res
}

// SetAutostart enables or disables launching the application on user login.
// On Linux it manages ~/.config/autostart/<appID>.desktop (respecting
// XDG_CONFIG_HOME). On Windows it manages HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
func SetAutostart(opts AutostartOptions, enabled bool) error {
	norm, err := opts.normalize(enabled)
	if err != nil {
		return err
	}
	return setPlatformAutostart(norm, enabled)
}

// IsAutostartEnabled reports whether login autostart is currently enabled for appID.
func IsAutostartEnabled(appID string) (bool, error) {
	return isPlatformAutostartEnabled(sanitizeAutostartID(appID))
}

// formatDesktopEntry renders a Freedesktop XDG .desktop autostart file with
// compliant Exec= and string-value escaping.
func formatDesktopEntry(opts AutostartOptions) string {
	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	b.WriteString("Version=1.0\n")
	b.WriteString("Name=")
	b.WriteString(escapeDesktopString(opts.Name))
	b.WriteByte('\n')
	if strings.TrimSpace(opts.Comment) != "" {
		b.WriteString("Comment=")
		b.WriteString(escapeDesktopString(opts.Comment))
		b.WriteByte('\n')
	}
	b.WriteString("Exec=")
	b.WriteString(formatDesktopExec(opts.ExecPath, opts.Args))
	b.WriteByte('\n')
	b.WriteString("Terminal=false\n")
	if opts.Hidden {
		b.WriteString("Hidden=true\n")
	} else {
		b.WriteString("Hidden=false\n")
		b.WriteString("X-GNOME-Autostart-enabled=true\n")
	}
	return b.String()
}

func escapeDesktopString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatDesktopExec(execPath string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, escapeDesktopExecArg(execPath))
	for _, a := range args {
		parts = append(parts, escapeDesktopExecArg(a))
	}
	return strings.Join(parts, " ")
}

func escapeDesktopExecArg(arg string) string {
	// Per Freedesktop Desktop Entry Spec, literal '%' must be doubled as '%%'.
	needsQuote := arg == ""
	for _, r := range arg {
		switch r {
		case ' ', '\t', '\n', '\r', '"', '\'', '\\', '>', '<', '~', '|', '&', ';', '$', '*', '?', '#', '(', ')', '`':
			needsQuote = true
		}
	}
	if !needsQuote {
		return strings.ReplaceAll(arg, "%", "%%")
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range arg {
		switch r {
		case '"', '`', '$':
			// Double-escaped: once for Exec quoting, once for desktop string unescaping.
			b.WriteString(`\\`)
			b.WriteRune(r)
		case '\\':
			b.WriteString(`\\\\`)
		case '%':
			b.WriteString("%%")
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// formatWindowsRunCommand formats an executable path and arguments for the
// Windows HKCU\...\Run registry value.
func formatWindowsRunCommand(execPath string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quoteWindowsArg(execPath, true))
	for _, a := range args {
		parts = append(parts, quoteWindowsArg(a, false))
	}
	return strings.Join(parts, " ")
}

func quoteWindowsArg(s string, alwaysQuote bool) string {
	needsQuote := alwaysQuote || s == "" || strings.ContainsAny(s, " \t\"")
	if !needsQuote {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			backslashes++
		case '"':
			for j := 0; j < backslashes*2+1; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			backslashes = 0
		default:
			for j := 0; j < backslashes; j++ {
				b.WriteByte('\\')
			}
			backslashes = 0
			b.WriteByte(s[i])
		}
	}
	for j := 0; j < backslashes*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}
