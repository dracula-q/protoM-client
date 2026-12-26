package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode"
)

// MaxProfileFileBytes is the strict upper bound (2 MiB) enforced both before
// and during profile/rule-set file reads from native OS file dialogs.
const MaxProfileFileBytes int64 = 2 * 1024 * 1024

var (
	// ErrDialogCancelled is returned when the user closes or cancels the file picker.
	// Callers MUST treat this as a benign no-op and preserve any unsaved editor draft.
	ErrDialogCancelled = errors.New("platform: file dialog cancelled")

	// ErrFileTooLarge is returned when a chosen file exceeds MaxBytes / MaxProfileFileBytes.
	ErrFileTooLarge = errors.New("platform: selected file exceeds maximum allowed size")

	// ErrFileDialogUnavailable is returned when no native OS file dialog backend is reachable.
	ErrFileDialogUnavailable = errors.New("platform: native file dialog is unavailable")

	// ErrExportPermission is returned when writing an exported file fails due to filesystem permissions.
	ErrExportPermission = errors.New("platform: permission denied writing file")

	// ErrExportNoSpace is returned when writing an exported file fails due to insufficient disk space.
	ErrExportNoSpace = errors.New("platform: insufficient disk space")
)

// SaveFileDialogOptions configures SaveFileDialog (U4).
type SaveFileDialogOptions struct {
	Title        string
	DefaultName  string
	InitialDir   string
	DefaultExt   string // e.g. "json" (without leading dot)
	Filters      []FileFilter
	ParentWindow string  // Linux XDG Portal parent_window ("wayland:<handle>" or "x11:<xid_hex>")
	ParentHWND   uintptr // Windows owner HWND
}

// DefaultDiagnosticSaveFilters returns the standard JSON save filters for diagnostic reports.
func DefaultDiagnosticSaveFilters() []FileFilter {
	return []FileFilter{
		{
			Name:     "JSON files (*.json)",
			Patterns: []string{"*.json"},
		},
		{
			Name:     "All files (*)",
			Patterns: []string{"*"},
		},
	}
}

func effectiveSaveDialogTitle(title string) string {
	t := sanitizeSingleLine(strings.TrimSpace(title))
	if t == "" {
		return "Save Diagnostic Report"
	}
	return t
}

func effectiveSaveDefaultName(name string) string {
	clean := sanitizeSingleLine(strings.TrimSpace(name))
	clean = filepath.Base(clean)
	if clean == "" || clean == "." || clean == "/" || clean == `\` {
		return "protom-diag.json"
	}
	return clean
}

// SaveFileDialog invokes the native OS Save-As dialog (XDG Desktop Portal SaveFile
// with zenity/kdialog fallback on Linux; Win32 GetSaveFileNameW with Unicode and
// overwrite confirmation on Windows) and returns the selected filesystem path.
// User cancellation returns ("", ErrDialogCancelled) without creating any file.
func SaveFileDialog(ctx context.Context, opts SaveFileDialogOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return "", ErrDialogCancelled
		}
		return "", err
	}
	opts.Title = effectiveSaveDialogTitle(opts.Title)
	opts.DefaultName = effectiveSaveDefaultName(opts.DefaultName)
	opts.DefaultExt = strings.TrimPrefix(sanitizeSingleLine(strings.TrimSpace(opts.DefaultExt)), ".")
	if len(opts.Filters) == 0 {
		opts.Filters = DefaultDiagnosticSaveFilters()
	} else {
		opts.Filters = effectiveDialogFilters(opts.Filters)
	}
	if dir := strings.TrimSpace(opts.InitialDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			opts.InitialDir = dir
		} else {
			opts.InitialDir = ""
		}
	}
	selectedPath, err := savePlatformFileDialog(ctx, opts)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(selectedPath) == "" {
		return "", ErrDialogCancelled
	}
	return selectedPath, nil
}

// WriteFileAtomicSecure writes data atomically to targetPath with 0600 permissions.
// If writing fails (permission denied, disk full, read-only directory), any existing
// file at targetPath remains completely untouched and temporary files are removed.
// Returned errors NEVER quote filesystem paths.
func WriteFileAtomicSecure(targetPath string, data []byte) error {
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return errors.New("platform: empty target file path")
	}
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".protom-export-*.tmp")
	if err != nil {
		return classifyExportWriteErr(err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if runtime.GOOS != "windows" {
		if cerr := tmp.Chmod(0o600); cerr != nil {
			_ = tmp.Close()
			return classifyExportWriteErr(cerr)
		}
	}
	if _, werr := tmp.Write(data); werr != nil {
		_ = tmp.Close()
		return classifyExportWriteErr(werr)
	}
	if serr := tmp.Sync(); serr != nil {
		_ = tmp.Close()
		return classifyExportWriteErr(serr)
	}
	if cerr := tmp.Close(); cerr != nil {
		return classifyExportWriteErr(cerr)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o600)
	}
	if rerr := os.Rename(tmpPath, targetPath); rerr != nil {
		return classifyExportWriteErr(rerr)
	}
	cleanup = false
	return nil
}

func classifyExportWriteErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EROFS) {
		return ErrExportPermission
	}
	if errors.Is(err, syscall.ENOSPC) {
		return ErrExportNoSpace
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "no space") || strings.Contains(low, "disk full") || strings.Contains(low, "not enough space") {
		return ErrExportNoSpace
	}
	if strings.Contains(low, "permission denied") || strings.Contains(low, "access is denied") || strings.Contains(low, "read-only") {
		return ErrExportPermission
	}
	return errors.New("platform: failed to write exported file")
}

// RevealDirectory opens dir in the desktop OS file manager (Linux portal/xdg-open,
// Windows explorer.exe). Safe no-op error if unavailable.
func RevealDirectory(ctx context.Context, dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("platform: empty directory")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("platform: directory not accessible")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return revealPlatformDirectory(ctx, dir)
}

// FileFilter describes a file type filter shown in the native OS open-file dialog.
type FileFilter struct {
	Name     string
	Patterns []string
}

// FileDialogOptions configures OpenProfileFileDialog.
type FileDialogOptions struct {
	Title        string
	Filters      []FileFilter
	ParentWindow string  // Linux XDG Portal parent_window ("wayland:<handle>" or "x11:<xid_hex>")
	ParentHWND   uintptr // Windows owner HWND
	MaxBytes     int64   // Defaults to MaxProfileFileBytes (2 MiB) when <= 0; capped at MaxProfileFileBytes
}

// DefaultProfileFileFilters returns the standard file filters for protoM imports and rule sets.
func DefaultProfileFileFilters() []FileFilter {
	return []FileFilter{
		{
			Name:     "protoM profiles & lists (*.json, *.txt, *.conf)",
			Patterns: []string{"*.json", "*.txt", "*.conf", "*.list", "*.protom"},
		},
		{
			Name:     "All files (*)",
			Patterns: []string{"*"},
		},
	}
}

func effectiveMaxFileBytes(limit int64) int64 {
	if limit <= 0 || limit > MaxProfileFileBytes {
		return MaxProfileFileBytes
	}
	return limit
}

func effectiveDialogTitle(title string) string {
	t := sanitizeSingleLine(strings.TrimSpace(title))
	if t == "" {
		return "Open protoM File"
	}
	return t
}

func effectiveDialogFilters(filters []FileFilter) []FileFilter {
	if len(filters) == 0 {
		return DefaultProfileFileFilters()
	}
	var out []FileFilter
	for _, f := range filters {
		name := sanitizeSingleLine(strings.TrimSpace(f.Name))
		var pats []string
		for _, p := range f.Patterns {
			clean := sanitizeSingleLine(strings.TrimSpace(p))
			if clean != "" {
				pats = append(pats, clean)
			}
		}
		if len(pats) == 0 {
			continue
		}
		if name == "" {
			name = strings.Join(pats, ", ")
		}
		out = append(out, FileFilter{Name: name, Patterns: pats})
	}
	if len(out) == 0 {
		return DefaultProfileFileFilters()
	}
	return out
}

func sanitizeSingleLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// OpenProfileFileDialog invokes the native OS open-file dialog (XDG Desktop Portal
// with zenity/kdialog fallback on Linux; Win32 GetOpenFileNameW with Unicode on Windows),
// enforces the 2 MiB size limit before and during reading, and returns the raw file
// bytes alongside a sanitized base filename (never exposing full filesystem paths in errors).
//
// If the user cancels the dialog, (nil, "", ErrDialogCancelled) is returned.
func OpenProfileFileDialog(ctx context.Context, opts FileDialogOptions) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, "", ErrDialogCancelled
		}
		return nil, "", err
	}

	opts.Title = effectiveDialogTitle(opts.Title)
	opts.Filters = effectiveDialogFilters(opts.Filters)
	maxBytes := effectiveMaxFileBytes(opts.MaxBytes)
	opts.MaxBytes = maxBytes

	selectedPath, err := openPlatformFileDialog(ctx, opts)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(selectedPath) == "" {
		return nil, "", ErrDialogCancelled
	}
	return readBoundedSelectedFile(selectedPath, maxBytes)
}

// readBoundedSelectedFile checks size on the opened file descriptor before reading
// and enforces maxBytes during reading so oversized or streaming files cannot exhaust RAM.
// Error messages never quote full filesystem paths or file contents.
func readBoundedSelectedFile(path string, maxBytes int64) ([]byte, string, error) {
	maxBytes = effectiveMaxFileBytes(maxBytes)

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", errors.New("platform: selected file does not exist")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, "", errors.New("platform: permission denied opening selected file")
		}
		return nil, "", errors.New("platform: failed to open selected file")
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, "", errors.New("platform: failed to inspect selected file")
	}
	if info.IsDir() {
		return nil, "", errors.New("platform: selected path is a directory, not a file")
	}
	if info.Mode().IsRegular() && info.Size() > maxBytes {
		return nil, "", fmt.Errorf("%w (limit %d bytes)", ErrFileTooLarge, maxBytes)
	}

	lr := io.LimitReader(f, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		clear(data)
		return nil, "", errors.New("platform: failed reading selected file")
	}
	if int64(len(data)) > maxBytes {
		clear(data)
		return nil, "", fmt.Errorf("%w (limit %d bytes)", ErrFileTooLarge, maxBytes)
	}

	baseName := sanitizeSingleLine(filepath.Base(path))
	if baseName == "." || baseName == "/" || baseName == `\` {
		baseName = ""
	}
	return data, baseName, nil
}

// DecodeFileURI converts a local file:// URI (with percent-encoded UTF-8 / Cyrillic,
// spaces, '+', '#', etc.) into a native OS filesystem path. Non-file schemes and
// non-local remote authorities are rejected.
func DecodeFileURI(rawURI string) (string, error) {
	return decodeFileURIForOS(rawURI, runtime.GOOS)
}

func decodeFileURIForOS(rawURI, goos string) (string, error) {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return "", errors.New("platform: empty file URI")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("platform: malformed file URI")
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return "", fmt.Errorf("platform: unsupported URI scheme %q", sanitizeSingleLine(u.Scheme))
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", errors.New("platform: remote file URI host is not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("platform: unexpected query or fragment in file URI")
	}

	escapedPath := u.EscapedPath()
	if escapedPath == "" {
		escapedPath = u.Path
	}
	unescaped, err := url.PathUnescape(escapedPath)
	if err != nil || unescaped == "" {
		return "", errors.New("platform: invalid percent-encoding in file URI")
	}
	if strings.IndexByte(unescaped, 0) >= 0 {
		return "", errors.New("platform: NUL byte in decoded file URI")
	}

	if goos == "windows" {
		// file:///C:/Users/... -> C:\Users\...
		if len(unescaped) >= 3 && unescaped[0] == '/' && unescaped[2] == ':' {
			unescaped = unescaped[1:]
		}
		unescaped = strings.ReplaceAll(unescaped, "/", `\`)
	} else {
		if !strings.HasPrefix(unescaped, "/") {
			return "", errors.New("platform: local file URI must be an absolute path")
		}
	}
	return unescaped, nil
}
