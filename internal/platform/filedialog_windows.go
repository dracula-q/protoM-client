//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ofnOverwritePrompt = 0x00000002
	ofnHideReadOnly    = 0x00000004
	ofnNoChangeDir     = 0x00000008
	ofnPathMustExist   = 0x00000800
	ofnFileMustExist   = 0x00001000
	ofnExplorer        = 0x00080000
	ofnDontAddToRecent = 0x02000000

	winFileDialogBufChars = 32768
)

var (
	modComdlg32              = windows.NewLazySystemDLL("comdlg32.dll")
	procGetOpenFileNameW     = modComdlg32.NewProc("GetOpenFileNameW")
	procGetSaveFileNameW     = modComdlg32.NewProc("GetSaveFileNameW")
	procCommDlgExtendedError = modComdlg32.NewProc("CommDlgExtendedError")
)

// openFileNameW matches the Win32 OPENFILENAMEW structure layout (commdlg.h).
type openFileNameW struct {
	LStructSize       uint32
	HwndOwner         windows.Handle
	HInstance         windows.Handle
	LpstrFilter       *uint16
	LpstrCustomFilter *uint16
	NMaxCustFilter    uint32
	NFilterIndex      uint32
	LpstrFile         *uint16
	NMaxFile          uint32
	LpstrFileTitle    *uint16
	NMaxFileTitle     uint32
	LpstrInitialDir   *uint16
	LpstrTitle        *uint16
	Flags             uint32
	NFileOffset       uint16
	NFileExtension    uint16
	LpstrDefExt       *uint16
	LCustData         uintptr
	LpfnHook          uintptr
	LpTemplateName    *uint16
	PvReserved        unsafe.Pointer
	DwReserved        uint32
	FlagsEx           uint32
}

func openPlatformFileDialog(ctx context.Context, opts FileDialogOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return "", ErrDialogCancelled
		}
		return "", err
	}

	type dialogResult struct {
		path string
		err  error
	}
	resCh := make(chan dialogResult, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		fileBuf := make([]uint16, winFileDialogBufChars)
		filterBuf := buildWin32FilterUTF16(opts.Filters)
		titleUTF16, err := windows.UTF16PtrFromString(opts.Title)
		if err != nil {
			resCh <- dialogResult{err: errors.New("platform: invalid dialog title")}
			return
		}

		ofn := openFileNameW{
			LStructSize:  uint32(unsafe.Sizeof(openFileNameW{})),
			HwndOwner:    windows.Handle(opts.ParentHWND),
			LpstrFilter:  &filterBuf[0],
			NFilterIndex: 1,
			LpstrFile:    &fileBuf[0],
			NMaxFile:     uint32(len(fileBuf)),
			LpstrTitle:   titleUTF16,
			Flags:        ofnExplorer | ofnFileMustExist | ofnPathMustExist | ofnNoChangeDir | ofnHideReadOnly | ofnDontAddToRecent,
		}

		ret, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
		runtime.KeepAlive(fileBuf)
		runtime.KeepAlive(filterBuf)
		runtime.KeepAlive(titleUTF16)
		runtime.KeepAlive(&ofn)

		if ret == 0 {
			extErr, _, _ := procCommDlgExtendedError.Call()
			if extErr == 0 {
				resCh <- dialogResult{err: ErrDialogCancelled}
				return
			}
			resCh <- dialogResult{err: fmt.Errorf("platform: GetOpenFileNameW failed (code 0x%x)", uint32(extErr))}
			return
		}

		selected := windows.UTF16ToString(fileBuf)
		if strings.TrimSpace(selected) == "" {
			resCh <- dialogResult{err: ErrDialogCancelled}
			return
		}
		resCh <- dialogResult{path: selected}
	}()

	select {
	case res := <-resCh:
		return res.path, res.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", ErrDialogCancelled
		}
		return "", ctx.Err()
	}
}

// buildWin32FilterUTF16 builds a double-NUL-terminated UTF-16 filter list as
// required by OPENFILENAMEW.lpstrFilter ("Display Name\0*.json;*.txt\0\0").
func buildWin32FilterUTF16(filters []FileFilter) []uint16 {
	var buf []uint16
	appendZeroTerm := func(s string) {
		clean := strings.ReplaceAll(s, "\x00", "")
		buf = append(buf, utf16.Encode([]rune(clean))...)
		buf = append(buf, 0)
	}

	added := 0
	for _, f := range filters {
		var pats []string
		for _, p := range f.Patterns {
			clean := strings.TrimSpace(strings.ReplaceAll(p, "\x00", ""))
			if clean == "*" {
				clean = "*.*"
			}
			if clean != "" {
				pats = append(pats, clean)
			}
		}
		if len(pats) == 0 {
			continue
		}
		label := strings.TrimSpace(f.Name)
		if label == "" {
			label = strings.Join(pats, ";")
		}
		appendZeroTerm(label)
		appendZeroTerm(strings.Join(pats, ";"))
		added++
	}
	if added == 0 {
		appendZeroTerm("All files (*.*)")
		appendZeroTerm("*.*")
	}
	// Final terminating NUL for double-NUL list.
	buf = append(buf, 0)
	return buf
}

func savePlatformFileDialog(ctx context.Context, opts SaveFileDialogOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return "", ErrDialogCancelled
		}
		return "", err
	}

	type dialogResult struct {
		path string
		err  error
	}
	resCh := make(chan dialogResult, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		fileBuf := make([]uint16, winFileDialogBufChars)
		if opts.DefaultName != "" {
			enc := utf16.Encode([]rune(opts.DefaultName))
			n := min(len(enc), len(fileBuf)-1)
			copy(fileBuf[:n], enc[:n])
		}
		filterBuf := buildWin32FilterUTF16(opts.Filters)
		titleUTF16, err := windows.UTF16PtrFromString(opts.Title)
		if err != nil {
			resCh <- dialogResult{err: errors.New("platform: invalid dialog title")}
			return
		}
		var initDirUTF16 *uint16
		if opts.InitialDir != "" {
			if p, ierr := windows.UTF16PtrFromString(opts.InitialDir); ierr == nil {
				initDirUTF16 = p
			}
		}
		var defExtUTF16 *uint16
		if opts.DefaultExt != "" {
			if p, derr := windows.UTF16PtrFromString(opts.DefaultExt); derr == nil {
				defExtUTF16 = p
			}
		}

		ofn := openFileNameW{
			LStructSize:     uint32(unsafe.Sizeof(openFileNameW{})),
			HwndOwner:       windows.Handle(opts.ParentHWND),
			LpstrFilter:     &filterBuf[0],
			NFilterIndex:    1,
			LpstrFile:       &fileBuf[0],
			NMaxFile:        uint32(len(fileBuf)),
			LpstrInitialDir: initDirUTF16,
			LpstrTitle:      titleUTF16,
			LpstrDefExt:     defExtUTF16,
			Flags:           ofnExplorer | ofnOverwritePrompt | ofnPathMustExist | ofnNoChangeDir | ofnHideReadOnly | ofnDontAddToRecent,
		}

		ret, _, _ := procGetSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
		runtime.KeepAlive(fileBuf)
		runtime.KeepAlive(filterBuf)
		runtime.KeepAlive(titleUTF16)
		runtime.KeepAlive(initDirUTF16)
		runtime.KeepAlive(defExtUTF16)
		runtime.KeepAlive(&ofn)

		if ret == 0 {
			extErr, _, _ := procCommDlgExtendedError.Call()
			if extErr == 0 {
				resCh <- dialogResult{err: ErrDialogCancelled}
				return
			}
			resCh <- dialogResult{err: fmt.Errorf("platform: GetSaveFileNameW failed (code 0x%x)", uint32(extErr))}
			return
		}

		selected := windows.UTF16ToString(fileBuf)
		if strings.TrimSpace(selected) == "" {
			resCh <- dialogResult{err: ErrDialogCancelled}
			return
		}
		resCh <- dialogResult{path: selected}
	}()

	select {
	case res := <-resCh:
		return res.path, res.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", ErrDialogCancelled
		}
		return "", ctx.Err()
	}
}

func revealPlatformDirectory(_ context.Context, dir string) error {
	return exec.Command("explorer.exe", dir).Start()
}
