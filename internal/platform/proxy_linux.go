//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	linuxCmdTimeout          = 10 * time.Second
	linuxProxyMechanismGNOME = "gnome"
	linuxProxyMechanismKDE   = "kde"
)

// DefaultSystemProxyDriver returns the Linux desktop system proxy driver
// supporting GNOME (via gsettings) and KDE (via kreadconfig/kwriteconfig +
// dbus-send). Returns ErrUnsupported when neither desktop proxy tool is available.
func DefaultSystemProxyDriver() SystemProxyDriver {
	return newLinuxProxyDriver()
}

type linuxProxyDriver struct {
	lookPath func(string) (string, error)
	getenv   func(string) string
	homeDir  func() (string, error)
	run      func(name string, args ...string) ([]byte, error)
}

func newLinuxProxyDriver() *linuxProxyDriver {
	return &linuxProxyDriver{
		lookPath: exec.LookPath,
		getenv:   os.Getenv,
		homeDir:  os.UserHomeDir,
		run:      runLinuxCommand,
	}
}

func runLinuxCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), linuxCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return out, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return out, fmt.Errorf("%s %s: %s (%w)", name, strings.Join(args, " "), msg, err)
	}
	return out, nil
}

type linuxProxyTools struct {
	gsettings   string
	kreadconfig string
	kwrite      string
	dbusSend    string
	kioslaverc  string
}

func (d *linuxProxyDriver) detectTools() linuxProxyTools {
	var t linuxProxyTools

	// Following Throne's linux_SystemProxy.cpp: GNOME settings are used whenever
	// gsettings and the org.gnome.system.proxy schema are available (GTK apps
	// and Firefox read them under KDE too).
	if p, err := d.lookPath("gsettings"); err == nil && p != "" {
		if d.hasGSettingsSchema(p, "org.gnome.system.proxy") {
			t.gsettings = p
		}
	}

	if d.isKDESession() {
		pairs := [][2]string{
			{"kreadconfig6", "kwriteconfig6"},
			{"kreadconfig5", "kwriteconfig5"},
			{"kreadconfig", "kwriteconfig"},
		}
		for _, pair := range pairs {
			r, rErr := d.lookPath(pair[0])
			w, wErr := d.lookPath(pair[1])
			if rErr == nil && wErr == nil && r != "" && w != "" {
				t.kreadconfig = r
				t.kwrite = w
				break
			}
		}
		if t.kwrite != "" {
			if p, err := d.lookPath("dbus-send"); err == nil {
				t.dbusSend = p
			}
			t.kioslaverc = d.kioslavercPath()
		}
	}
	return t
}

func (d *linuxProxyDriver) hasGSettingsSchema(gsettingsBin, schema string) bool {
	out, err := d.run(gsettingsBin, "list-schemas")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == schema {
			// Also confirm reading works in this user session.
			if _, gerr := d.run(gsettingsBin, "get", schema, "mode"); gerr == nil {
				return true
			}
			return false
		}
	}
	return false
}

func (d *linuxProxyDriver) isKDESession() bool {
	desktops := strings.Split(d.getenv("XDG_CURRENT_DESKTOP"), ":")
	for _, item := range desktops {
		switch strings.ToUpper(strings.TrimSpace(item)) {
		case "KDE", "TRINITY":
			return true
		}
	}
	return false
}

func (d *linuxProxyDriver) kioslavercPath() string {
	if cfg := strings.TrimSpace(d.getenv("XDG_CONFIG_HOME")); cfg != "" {
		return filepath.Join(cfg, "kioslaverc")
	}
	if home, err := d.homeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "kioslaverc")
	}
	return "kioslaverc"
}

func (d *linuxProxyDriver) Supported() error {
	t := d.detectTools()
	if t.gsettings == "" && t.kwrite == "" {
		return fmt.Errorf("%w: neither gsettings (org.gnome.system.proxy) nor KDE kwriteconfig is available in this session", ErrUnsupported)
	}
	return nil
}

func (d *linuxProxyDriver) ReadState() (ProxyState, error) {
	t := d.detectTools()
	if t.gsettings == "" && t.kwrite == "" {
		return ProxyState{}, fmt.Errorf("%w: no supported Linux desktop proxy backend", ErrUnsupported)
	}
	if t.kreadconfig != "" {
		return d.readKDE(t)
	}
	return d.readGNOME(t)
}

func (d *linuxProxyDriver) WriteState(state ProxyState) error {
	t := d.detectTools()
	if t.gsettings == "" && t.kwrite == "" {
		return fmt.Errorf("%w: no supported Linux desktop proxy backend", ErrUnsupported)
	}
	state = state.Normalize()
	var errs []error
	if t.gsettings != "" {
		if err := d.writeGNOME(t, state); err != nil {
			errs = append(errs, err)
		}
	}
	if t.kwrite != "" {
		if err := d.writeKDE(t, state); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (d *linuxProxyDriver) ReadMechanismStates() (map[string]ProxyState, error) {
	t := d.detectTools()
	if t.gsettings == "" && t.kwrite == "" {
		return nil, fmt.Errorf("%w: no supported Linux desktop proxy backend", ErrUnsupported)
	}
	states := make(map[string]ProxyState, 2)
	if t.gsettings != "" {
		st, err := d.readGNOME(t)
		if err != nil {
			return nil, fmt.Errorf("gnome: %w", err)
		}
		states[linuxProxyMechanismGNOME] = st
	}
	if t.kreadconfig != "" {
		st, err := d.readKDE(t)
		if err != nil {
			return nil, fmt.Errorf("kde: %w", err)
		}
		states[linuxProxyMechanismKDE] = st
	}
	return states, nil
}

func (d *linuxProxyDriver) WriteMechanismState(mechanism string, state ProxyState) error {
	t := d.detectTools()
	state = state.Normalize()
	switch mechanism {
	case linuxProxyMechanismGNOME:
		if t.gsettings == "" {
			return fmt.Errorf("%w: GNOME gsettings proxy backend unavailable", ErrUnsupported)
		}
		return d.writeGNOME(t, state)
	case linuxProxyMechanismKDE:
		if t.kwrite == "" {
			return fmt.Errorf("%w: KDE kwriteconfig proxy backend unavailable", ErrUnsupported)
		}
		return d.writeKDE(t, state)
	default:
		return fmt.Errorf("%w: unknown Linux proxy mechanism %q", ErrUnsupported, mechanism)
	}
}

func (d *linuxProxyDriver) readGNOME(t linuxProxyTools) (ProxyState, error) {
	getStr := func(schema, key string) (string, error) {
		out, err := d.run(t.gsettings, "get", schema, key)
		if err != nil {
			return "", err
		}
		return unquoteGVariantString(string(out)), nil
	}
	getInt := func(schema, key string) (int, error) {
		out, err := d.run(t.gsettings, "get", schema, key)
		if err != nil {
			return 0, err
		}
		s := strings.TrimSpace(string(out))
		// Strip optional GVariant type prefix such as "int32 8080" or "uint32 8080".
		if fields := strings.Fields(s); len(fields) > 0 {
			s = fields[len(fields)-1]
		}
		return strconv.Atoi(s)
	}

	modeStr, err := getStr("org.gnome.system.proxy", "mode")
	if err != nil {
		return ProxyState{}, err
	}
	pacURL, err := getStr("org.gnome.system.proxy", "autoconfig-url")
	if err != nil {
		return ProxyState{}, err
	}
	ignoreRaw, err := d.run(t.gsettings, "get", "org.gnome.system.proxy", "ignore-hosts")
	if err != nil {
		return ProxyState{}, err
	}

	readEP := func(proto string) (ProxyEndpoint, error) {
		schema := "org.gnome.system.proxy." + proto
		host, err := getStr(schema, "host")
		if err != nil {
			return ProxyEndpoint{}, err
		}
		port, err := getInt(schema, "port")
		if err != nil {
			return ProxyEndpoint{}, err
		}
		if host == "" && port == 0 {
			return ProxyEndpoint{}, nil
		}
		return ProxyEndpoint{Host: host, Port: port}, nil
	}

	httpEP, err := readEP("http")
	if err != nil {
		return ProxyState{}, err
	}
	httpsEP, err := readEP("https")
	if err != nil {
		return ProxyState{}, err
	}
	ftpEP, err := readEP("ftp")
	if err != nil {
		return ProxyState{}, err
	}
	socksEP, err := readEP("socks")
	if err != nil {
		return ProxyState{}, err
	}

	st := ProxyState{
		HTTP:   httpEP,
		HTTPS:  httpsEP,
		FTP:    ftpEP,
		SOCKS:  socksEP,
		Bypass: parseGVariantStringArray(string(ignoreRaw)),
		PACURL: pacURL,
	}
	switch strings.ToLower(modeStr) {
	case "manual":
		st.Enabled = true
		st.Mode = ProxyModeManual
	case "auto":
		st.Enabled = true
		if st.PACURL != "" {
			st.Mode = ProxyModePAC
		} else {
			st.Mode = ProxyModeAuto
			st.AutoDetect = true
		}
	default:
		st.Enabled = false
		st.Mode = ProxyModeNone
	}
	return st.Normalize(), nil
}

func (d *linuxProxyDriver) writeGNOME(t linuxProxyTools, state ProxyState) error {
	set := func(schema, key, value string) error {
		_, err := d.run(t.gsettings, "set", schema, key, value)
		return err
	}
	var errs []error
	writeEP := func(proto string, ep ProxyEndpoint) {
		schema := "org.gnome.system.proxy." + proto
		if err := set(schema, "host", ep.Host); err != nil {
			errs = append(errs, err)
		}
		if err := set(schema, "port", strconv.Itoa(ep.Port)); err != nil {
			errs = append(errs, err)
		}
	}

	writeEP("http", state.HTTP)
	writeEP("https", state.HTTPS)
	writeEP("ftp", state.FTP)
	writeEP("socks", state.SOCKS)

	if err := set("org.gnome.system.proxy", "autoconfig-url", state.PACURL); err != nil {
		errs = append(errs, err)
	}
	if err := set("org.gnome.system.proxy", "ignore-hosts", formatGVariantStringArray(state.Bypass)); err != nil {
		errs = append(errs, err)
	}

	gnomeMode := "none"
	switch state.Mode {
	case ProxyModeManual:
		gnomeMode = "manual"
	case ProxyModePAC, ProxyModeAuto:
		gnomeMode = "auto"
	}
	if err := set("org.gnome.system.proxy", "mode", gnomeMode); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (d *linuxProxyDriver) readKDE(t linuxProxyTools) (ProxyState, error) {
	readKey := func(key string) (string, error) {
		out, err := d.run(t.kreadconfig, "--file", t.kioslaverc, "--group", "Proxy Settings", "--key", key)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}

	proxyTypeStr, err := readKey("ProxyType")
	if err != nil {
		return ProxyState{}, err
	}
	proxyType, _ := strconv.Atoi(proxyTypeStr)

	httpStr, err := readKey("httpProxy")
	if err != nil {
		return ProxyState{}, err
	}
	httpsStr, err := readKey("httpsProxy")
	if err != nil {
		return ProxyState{}, err
	}
	ftpStr, err := readKey("ftpProxy")
	if err != nil {
		return ProxyState{}, err
	}
	socksStr, err := readKey("socksProxy")
	if err != nil {
		return ProxyState{}, err
	}
	noProxyStr, err := readKey("NoProxyFor")
	if err != nil {
		return ProxyState{}, err
	}
	pacStr, err := readKey("Proxy Config Script")
	if err != nil {
		return ProxyState{}, err
	}

	var bypass []string
	if noProxyStr != "" {
		for _, item := range strings.Split(noProxyStr, ",") {
			item = strings.TrimSpace(item)
			if item != "" {
				bypass = append(bypass, item)
			}
		}
	}

	st := ProxyState{
		HTTP:   parseKDEProxyValue(httpStr),
		HTTPS:  parseKDEProxyValue(httpsStr),
		FTP:    parseKDEProxyValue(ftpStr),
		SOCKS:  parseKDEProxyValue(socksStr),
		Bypass: bypass,
		PACURL: pacStr,
	}
	switch proxyType {
	case 1:
		st.Enabled = true
		st.Mode = ProxyModeManual
	case 2:
		st.Enabled = true
		st.Mode = ProxyModePAC
	case 3:
		st.Enabled = true
		st.Mode = ProxyModeAuto
		st.AutoDetect = true
	default:
		st.Enabled = false
		st.Mode = ProxyModeNone
	}
	return st.Normalize(), nil
}

func (d *linuxProxyDriver) writeKDE(t linuxProxyTools, state ProxyState) error {
	writeKey := func(key, value string) error {
		_, err := d.run(t.kwrite, "--file", t.kioslaverc, "--group", "Proxy Settings", "--key", key, "--", value)
		return err
	}

	var errs []error
	if err := writeKey("httpProxy", formatKDEProxyValue("http", state.HTTP)); err != nil {
		errs = append(errs, err)
	}
	if err := writeKey("httpsProxy", formatKDEProxyValue("http", state.HTTPS)); err != nil {
		errs = append(errs, err)
	}
	if err := writeKey("ftpProxy", formatKDEProxyValue("http", state.FTP)); err != nil {
		errs = append(errs, err)
	}
	if err := writeKey("socksProxy", formatKDEProxyValue("socks", state.SOCKS)); err != nil {
		errs = append(errs, err)
	}
	if err := writeKey("NoProxyFor", strings.Join(state.Bypass, ",")); err != nil {
		errs = append(errs, err)
	}
	if err := writeKey("Proxy Config Script", state.PACURL); err != nil {
		errs = append(errs, err)
	}

	kdeType := "0"
	switch state.Mode {
	case ProxyModeManual:
		kdeType = "1"
	case ProxyModePAC:
		kdeType = "2"
	case ProxyModeAuto:
		kdeType = "3"
	}
	if err := writeKey("ProxyType", kdeType); err != nil {
		errs = append(errs, err)
	}

	if t.dbusSend != "" {
		if _, err := d.run(t.dbusSend, "--type=signal", "/KIO/Scheduler", "org.kde.KIO.Scheduler.reparseSlaveConfiguration", "string:"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func formatKDEProxyValue(scheme string, ep ProxyEndpoint) string {
	if ep.IsZero() {
		return ""
	}
	host := strings.TrimSpace(ep.Host)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s://%s %d", scheme, host, ep.Port)
}

func parseKDEProxyValue(raw string) ProxyEndpoint {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ProxyEndpoint{}
	}
	if idx := strings.Index(raw, "://"); idx >= 0 {
		raw = raw[idx+3:]
	}
	// KDE stores either "host port" or "host:port".
	if fields := strings.Fields(raw); len(fields) == 2 {
		host := strings.TrimSuffix(strings.TrimPrefix(fields[0], "["), "]")
		port, err := strconv.Atoi(fields[1])
		if err == nil && port > 0 && port <= 65535 {
			return ProxyEndpoint{Host: host, Port: port}
		}
	}
	if host, portStr, err := net.SplitHostPort(raw); err == nil {
		if port, perr := strconv.Atoi(portStr); perr == nil && port > 0 && port <= 65535 {
			return ProxyEndpoint{Host: host, Port: port}
		}
	}
	return ProxyEndpoint{}
}

func unquoteGVariantString(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = s[1 : len(s)-1]
		s = strings.ReplaceAll(s, `\'`, `'`)
		s = strings.ReplaceAll(s, `\\`, `\`)
	}
	return s
}

func parseGVariantStringArray(raw string) []string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "@as")
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '\'' {
			if inQuote {
				out = append(out, cur.String())
				cur.Reset()
				inQuote = false
			} else {
				inQuote = true
			}
			continue
		}
		if inQuote {
			cur.WriteByte(c)
		}
	}
	return out
}

func formatGVariantStringArray(items []string) string {
	if len(items) == 0 {
		return "@as []"
	}
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		escaped := strings.ReplaceAll(item, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `'`, `\'`)
		quoted = append(quoted, "'"+escaped+"'")
	}
	if len(quoted) == 0 {
		return "@as []"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
