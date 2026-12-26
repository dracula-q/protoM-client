//go:build linux && !android

package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
)

const (
	xdgPortalBusName       = "org.freedesktop.portal.Desktop"
	xdgPortalObjectPath    = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	xdgFileChooserIface    = "org.freedesktop.portal.FileChooser"
	xdgOpenURIIface        = "org.freedesktop.portal.OpenURI"
	xdgPortalRequestIface  = "org.freedesktop.portal.Request"
	xdgPortalOpenFileCall  = xdgFileChooserIface + ".OpenFile"
	xdgPortalSaveFileCall  = xdgFileChooserIface + ".SaveFile"
	xdgPortalOpenDirCall   = xdgOpenURIIface + ".OpenDirectory"
	xdgPortalCloseReqCall  = xdgPortalRequestIface + ".Close"
)

var (
	portalTokenSeq       atomic.Uint64
	errPortalUnavailable = errors.New("platform: xdg-desktop-portal unavailable")
)

type portalFilterRule struct {
	Type    uint32 // 0 = glob pattern, 1 = MIME type
	Pattern string
}

type portalFilter struct {
	Name  string
	Rules []portalFilterRule
}

type linuxFileDialogDeps struct {
	portalOpen func(ctx context.Context, parentWindow, title string, filters []FileFilter) (string, error)
	portalSave func(ctx context.Context, parentWindow string, opts SaveFileDialogOptions) (string, error)
	lookPath   func(file string) (string, error)
	runCmd     func(ctx context.Context, bin string, args ...string) ([]byte, int, error)
	getenv     func(key string) string
}

func defaultLinuxFileDialogDeps() linuxFileDialogDeps {
	return linuxFileDialogDeps{
		portalOpen: openViaXDGDesktopPortal,
		portalSave: saveViaXDGDesktopPortal,
		lookPath:   exec.LookPath,
		getenv:     os.Getenv,
		runCmd: func(ctx context.Context, bin string, args ...string) ([]byte, int, error) {
			cmd := exec.CommandContext(ctx, bin, args...)
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = nil
			err := cmd.Run()
			if err == nil {
				return stdout.Bytes(), 0, nil
			}
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				return stdout.Bytes(), exitErr.ExitCode(), err
			}
			return nil, -1, err
		},
	}
}

func openPlatformFileDialog(ctx context.Context, opts FileDialogOptions) (string, error) {
	return openLinuxFileDialogWithDeps(ctx, opts, defaultLinuxFileDialogDeps())
}

func openLinuxFileDialogWithDeps(ctx context.Context, opts FileDialogOptions, deps linuxFileDialogDeps) (string, error) {
	parentWin := resolveLinuxParentWindow(opts.ParentWindow, deps.getenv)

	if deps.portalOpen != nil {
		path, err := deps.portalOpen(ctx, parentWin, opts.Title, opts.Filters)
		if err == nil {
			return path, nil
		}
		// User cancellation or context cancellation MUST NOT trigger a second fallback dialog!
		if errors.Is(err, ErrDialogCancelled) || errors.Is(err, context.Canceled) {
			return "", ErrDialogCancelled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		// Otherwise xdg-desktop-portal is unavailable; fall through to zenity/kdialog.
	}

	if !hasLinuxGraphicalSession(deps.getenv) {
		return "", ErrFileDialogUnavailable
	}

	// Safe native fallback 1: zenity (GTK / GNOME / Wayland / Niri / X11).
	if zenityBin, err := deps.lookPath("zenity"); err == nil && zenityBin != "" {
		args := buildZenityArgs(opts.Title, opts.Filters)
		out, code, cerr := deps.runCmd(ctx, zenityBin, args...)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		if cerr == nil && code == 0 {
			p := trimTrailingNewlines(string(out))
			if p == "" {
				return "", ErrDialogCancelled
			}
			return p, nil
		}
		// Zenity returns 1 on Cancel and 5 on timeout/close.
		if code == 1 || code == 5 {
			return "", ErrDialogCancelled
		}
	}

	// Safe native fallback 2: kdialog (KDE Plasma / Qt).
	if kdialogBin, err := deps.lookPath("kdialog"); err == nil && kdialogBin != "" {
		args := buildKDialogArgs(opts.Title, opts.Filters)
		out, code, cerr := deps.runCmd(ctx, kdialogBin, args...)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		if cerr == nil && code == 0 {
			p := trimTrailingNewlines(string(out))
			if p == "" {
				return "", ErrDialogCancelled
			}
			return p, nil
		}
		if code == 1 {
			return "", ErrDialogCancelled
		}
	}

	return "", ErrFileDialogUnavailable
}

func hasLinuxGraphicalSession(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return strings.TrimSpace(getenv("WAYLAND_DISPLAY")) != "" ||
		strings.TrimSpace(getenv("DISPLAY")) != ""
}

// resolveLinuxParentWindow normalizes an explicit XDG Portal parent_window identifier
// ("wayland:<handle>" or "x11:<xid_hex>") or derives an X11 XID when running under X11.
// On Wayland/Niri (WAYLAND_DISPLAY set), when no exported zxdg_exporter_v2 handle is
// supplied, "" is passed per the XDG Desktop Portal spec (never passing an XWayland XID).
func resolveLinuxParentWindow(explicit string, getenv func(string) string) string {
	raw := sanitizeSingleLine(strings.TrimSpace(explicit))
	if raw != "" {
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "wayland:") {
			handle := strings.TrimSpace(raw[len("wayland:"):])
			if handle != "" {
				return "wayland:" + handle
			}
			return ""
		}
		if strings.HasPrefix(lower, "x11:") {
			if hexID, ok := normalizeX11WindowHex(raw[len("x11:"):]); ok {
				return "x11:" + hexID
			}
			return ""
		}
		return ""
	}

	if getenv == nil {
		return ""
	}
	if strings.TrimSpace(getenv("WAYLAND_DISPLAY")) != "" ||
		strings.EqualFold(strings.TrimSpace(getenv("XDG_SESSION_TYPE")), "wayland") {
		return ""
	}
	if strings.TrimSpace(getenv("DISPLAY")) != "" {
		if hexID, ok := normalizeX11WindowHex(getenv("WINDOWID")); ok {
			return "x11:" + hexID
		}
	}
	return ""
}

func normalizeX11WindowHex(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		val, err := strconv.ParseUint(s[2:], 16, 64)
		if err != nil || val == 0 {
			return "", false
		}
		return strconv.FormatUint(val, 16), true
	}
	if val, err := strconv.ParseUint(s, 10, 64); err == nil && val > 0 {
		return strconv.FormatUint(val, 16), true
	}
	if val, err := strconv.ParseUint(s, 16, 64); err == nil && val > 0 {
		return strconv.FormatUint(val, 16), true
	}
	return "", false
}

func sanitizeDBusSenderForPortal(uniqueName string) string {
	s := strings.TrimPrefix(strings.TrimSpace(uniqueName), ":")
	return strings.ReplaceAll(s, ".", "_")
}

func buildPortalFilters(filters []FileFilter) []portalFilter {
	var out []portalFilter
	for _, f := range filters {
		var rules []portalFilterRule
		for _, pat := range f.Patterns {
			if pat != "" {
				rules = append(rules, portalFilterRule{Type: 0, Pattern: pat})
			}
		}
		if len(rules) > 0 {
			out = append(out, portalFilter{Name: f.Name, Rules: rules})
		}
	}
	return out
}

func openViaXDGDesktopPortal(ctx context.Context, parentWindow, title string, filters []FileFilter) (string, error) {
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errPortalUnavailable, err)
	}
	defer conn.Close()

	token := fmt.Sprintf("protom_fc_%d_%d", os.Getpid(), portalTokenSeq.Add(1))
	var expectedHandle dbus.ObjectPath
	if names := conn.Names(); len(names) > 0 {
		if sender := sanitizeDBusSenderForPortal(names[0]); sender != "" {
			expectedHandle = dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
		}
	}

	// Register signal listener BEFORE calling OpenFile so fast responses cannot race.
	if err := conn.AddMatchSignal(
		dbus.WithMatchInterface(xdgPortalRequestIface),
		dbus.WithMatchMember("Response"),
	); err != nil {
		return "", fmt.Errorf("%w: add signal match: %v", errPortalUnavailable, err)
	}
	sigCh := make(chan *dbus.Signal, 8)
	conn.Signal(sigCh)
	defer conn.RemoveSignal(sigCh)

	options := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(token),
		"modal":        dbus.MakeVariant(true),
		"multiple":     dbus.MakeVariant(false),
	}
	if pf := buildPortalFilters(filters); len(pf) > 0 {
		options["filters"] = dbus.MakeVariant(pf)
	}

	var returnedHandle dbus.ObjectPath
	obj := conn.Object(xdgPortalBusName, xdgPortalObjectPath)
	if err := obj.CallWithContext(ctx, xdgPortalOpenFileCall, 0, parentWindow, title, options).Store(&returnedHandle); err != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %v", errPortalUnavailable, err)
	}

	for {
		select {
		case <-ctx.Done():
			if returnedHandle != "" {
				_ = conn.Object(xdgPortalBusName, returnedHandle).Call(xdgPortalCloseReqCall, 0).Err
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()

		case sig, ok := <-sigCh:
			if !ok {
				return "", errPortalUnavailable
			}
			if sig == nil || sig.Name != xdgPortalRequestIface+".Response" {
				continue
			}
			if sig.Path != returnedHandle && (expectedHandle == "" || sig.Path != expectedHandle) {
				continue
			}
			return parsePortalResponseSignal(sig.Body)
		}
	}
}

func parsePortalResponseSignal(body []any) (string, error) {
	if len(body) < 2 {
		return "", fmt.Errorf("%w: malformed portal response signal", errPortalUnavailable)
	}
	code, ok := body[0].(uint32)
	if !ok {
		return "", fmt.Errorf("%w: unexpected portal response code type", errPortalUnavailable)
	}
	// XDG Portal Request::Response codes:
	// 0 = Success, 1 = User cancelled, 2 = User interaction ended otherwise.
	if code == 1 || code == 2 {
		return "", ErrDialogCancelled
	}
	if code != 0 {
		return "", fmt.Errorf("%w: portal returned status %d", errPortalUnavailable, code)
	}

	results, ok := body[1].(map[string]dbus.Variant)
	if !ok {
		return "", fmt.Errorf("%w: invalid portal results dictionary", errPortalUnavailable)
	}
	urisVar, exists := results["uris"]
	if !exists {
		return "", ErrDialogCancelled
	}
	var uris []string
	if err := urisVar.Store(&uris); err != nil {
		if list, ok := urisVar.Value().([]string); ok {
			uris = list
		} else {
			return "", fmt.Errorf("%w: decode portal uris", errPortalUnavailable)
		}
	}
	if len(uris) == 0 || strings.TrimSpace(uris[0]) == "" {
		return "", ErrDialogCancelled
	}
	return DecodeFileURI(uris[0])
}

func buildZenityArgs(title string, filters []FileFilter) []string {
	args := []string{"--file-selection", "--title=" + title}
	for _, f := range filters {
		if len(f.Patterns) > 0 {
			args = append(args, "--file-filter="+f.Name+" | "+strings.Join(f.Patterns, " "))
		}
	}
	return args
}

func buildKDialogArgs(title string, filters []FileFilter) []string {
	var parts []string
	for _, f := range filters {
		if len(f.Patterns) > 0 {
			parts = append(parts, f.Name+" ("+strings.Join(f.Patterns, " ")+")")
		}
	}
	filterExpr := strings.Join(parts, "\n")
	args := []string{"--getopenfilename", "."}
	if filterExpr != "" {
		args = append(args, filterExpr)
	}
	args = append(args, "--title", title)
	return args
}

// trimTrailingNewlines strips ONLY trailing CR/LF emitted by zenity/kdialog stdout
// without stripping intentional leading or trailing spaces in filenames.
func trimTrailingNewlines(s string) string {
	return strings.TrimRight(s, "\r\n")
}

func savePlatformFileDialog(ctx context.Context, opts SaveFileDialogOptions) (string, error) {
	return saveLinuxFileDialogWithDeps(ctx, opts, defaultLinuxFileDialogDeps())
}

func saveLinuxFileDialogWithDeps(ctx context.Context, opts SaveFileDialogOptions, deps linuxFileDialogDeps) (string, error) {
	parentWin := resolveLinuxParentWindow(opts.ParentWindow, deps.getenv)

	if deps.portalSave != nil {
		path, err := deps.portalSave(ctx, parentWin, opts)
		if err == nil {
			return path, nil
		}
		// User cancellation or context cancellation MUST NOT trigger a second fallback dialog!
		if errors.Is(err, ErrDialogCancelled) || errors.Is(err, context.Canceled) {
			return "", ErrDialogCancelled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
	}

	if !hasLinuxGraphicalSession(deps.getenv) {
		return "", ErrFileDialogUnavailable
	}

	// Fallback 1: zenity (GTK / Wayland / Niri / X11).
	if zenityBin, err := deps.lookPath("zenity"); err == nil && zenityBin != "" {
		args := buildZenitySaveArgs(opts)
		out, code, cerr := deps.runCmd(ctx, zenityBin, args...)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		if cerr == nil && code == 0 {
			p := trimTrailingNewlines(string(out))
			if p == "" {
				return "", ErrDialogCancelled
			}
			return p, nil
		}
		if code == 1 || code == 5 {
			return "", ErrDialogCancelled
		}
	}

	// Fallback 2: kdialog (KDE Plasma / Qt).
	if kdialogBin, err := deps.lookPath("kdialog"); err == nil && kdialogBin != "" {
		args := buildKDialogSaveArgs(opts)
		out, code, cerr := deps.runCmd(ctx, kdialogBin, args...)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		if cerr == nil && code == 0 {
			p := trimTrailingNewlines(string(out))
			if p == "" {
				return "", ErrDialogCancelled
			}
			return p, nil
		}
		if code == 1 {
			return "", ErrDialogCancelled
		}
	}

	return "", ErrFileDialogUnavailable
}

func saveViaXDGDesktopPortal(ctx context.Context, parentWindow string, opts SaveFileDialogOptions) (string, error) {
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errPortalUnavailable, err)
	}
	defer conn.Close()

	token := fmt.Sprintf("protom_save_%d_%d", os.Getpid(), portalTokenSeq.Add(1))
	var expectedHandle dbus.ObjectPath
	if names := conn.Names(); len(names) > 0 {
		if sender := sanitizeDBusSenderForPortal(names[0]); sender != "" {
			expectedHandle = dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
		}
	}

	if err := conn.AddMatchSignal(
		dbus.WithMatchInterface(xdgPortalRequestIface),
		dbus.WithMatchMember("Response"),
	); err != nil {
		return "", fmt.Errorf("%w: add signal match: %v", errPortalUnavailable, err)
	}
	sigCh := make(chan *dbus.Signal, 8)
	conn.Signal(sigCh)
	defer conn.RemoveSignal(sigCh)

	options := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(token),
		"modal":        dbus.MakeVariant(true),
		"current_name": dbus.MakeVariant(opts.DefaultName),
	}
	if opts.InitialDir != "" {
		// XDG Desktop Portal spec: current_folder is an 'ay' NUL-terminated path byte array.
		folderBytes := append([]byte(opts.InitialDir), 0)
		options["current_folder"] = dbus.MakeVariant(folderBytes)
	}
	if pf := buildPortalFilters(opts.Filters); len(pf) > 0 {
		options["filters"] = dbus.MakeVariant(pf)
	}

	var returnedHandle dbus.ObjectPath
	obj := conn.Object(xdgPortalBusName, xdgPortalObjectPath)
	if err := obj.CallWithContext(ctx, xdgPortalSaveFileCall, 0, parentWindow, opts.Title, options).Store(&returnedHandle); err != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %v", errPortalUnavailable, err)
	}

	for {
		select {
		case <-ctx.Done():
			if returnedHandle != "" {
				_ = conn.Object(xdgPortalBusName, returnedHandle).Call(xdgPortalCloseReqCall, 0).Err
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", ErrDialogCancelled
			}
			return "", ctx.Err()

		case sig, ok := <-sigCh:
			if !ok {
				return "", errPortalUnavailable
			}
			if sig == nil || sig.Name != xdgPortalRequestIface+".Response" {
				continue
			}
			if sig.Path != returnedHandle && (expectedHandle == "" || sig.Path != expectedHandle) {
				continue
			}
			return parsePortalResponseSignal(sig.Body)
		}
	}
}

func buildZenitySaveArgs(opts SaveFileDialogOptions) []string {
	args := []string{
		"--file-selection",
		"--save",
		"--confirm-overwrite",
		"--title=" + opts.Title,
	}
	target := opts.DefaultName
	if opts.InitialDir != "" {
		target = filepath.Join(opts.InitialDir, opts.DefaultName)
	}
	if target != "" {
		args = append(args, "--filename="+target)
	}
	for _, f := range opts.Filters {
		if len(f.Patterns) > 0 {
			args = append(args, "--file-filter="+f.Name+" | "+strings.Join(f.Patterns, " "))
		}
	}
	return args
}

func buildKDialogSaveArgs(opts SaveFileDialogOptions) []string {
	var parts []string
	for _, f := range opts.Filters {
		if len(f.Patterns) > 0 {
			parts = append(parts, f.Name+" ("+strings.Join(f.Patterns, " ")+")")
		}
	}
	filterExpr := strings.Join(parts, "\n")
	start := opts.DefaultName
	if opts.InitialDir != "" {
		start = filepath.Join(opts.InitialDir, opts.DefaultName)
	}
	if start == "" {
		start = "."
	}
	args := []string{"--getsavefilename", start}
	if filterExpr != "" {
		args = append(args, filterExpr)
	}
	args = append(args, "--title", opts.Title)
	return args
}

func revealPlatformDirectory(ctx context.Context, dir string) error {
	// Best effort: XDG Desktop Portal OpenURI.OpenDirectory first, then xdg-open.
	if conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx)); err == nil {
		defer conn.Close()
		if f, ferr := os.Open(dir); ferr == nil {
			defer f.Close()
			obj := conn.Object(xdgPortalBusName, xdgPortalObjectPath)
			call := obj.CallWithContext(ctx, xdgPortalOpenDirCall, 0, "", dbus.UnixFD(f.Fd()), map[string]dbus.Variant{})
			if call.Err == nil {
				return nil
			}
		}
	}
	if xdgOpen, err := exec.LookPath("xdg-open"); err == nil && xdgOpen != "" {
		cmd := exec.Command(xdgOpen, dir)
		return cmd.Start()
	}
	return errors.New("platform: no file manager launcher available")
}
