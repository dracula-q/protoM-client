//go:build windows

package platform

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmUser            = 0x0400
	wmTrayCallback    = wmUser + 1
	wmTrayUpdateState = wmUser + 2
	wmLButtonUp       = 0x0202
	wmLButtonDblClk   = 0x0203
	wmRButtonUp       = 0x0205
	wmContextMenu     = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfChecked   = 0x00000008
	mfPopup     = 0x00000010
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	dibRGBColors = 0
	biRGB        = 0
)

var (
	modShell32Tray            = windows.NewLazySystemDLL("shell32.dll")
	modGdi32Tray              = windows.NewLazySystemDLL("gdi32.dll")
	procShellNotifyIconW      = modShell32Tray.NewProc("Shell_NotifyIconW")
	procCreatePopupMenu       = modUser32Power.NewProc("CreatePopupMenu")
	procAppendMenuW           = modUser32Power.NewProc("AppendMenuW")
	procTrackPopupMenuEx      = modUser32Power.NewProc("TrackPopupMenuEx")
	procDestroyMenu           = modUser32Power.NewProc("DestroyMenu")
	procGetCursorPos          = modUser32Power.NewProc("GetCursorPos")
	procSetForegroundWindow   = modUser32Power.NewProc("SetForegroundWindow")
	procRegisterWindowMessage = modUser32Power.NewProc("RegisterWindowMessageW")
	procCreateIconIndirect    = modUser32Power.NewProc("CreateIconIndirect")
	procDestroyIcon           = modUser32Power.NewProc("DestroyIcon")
	procCreateDIBSection      = modGdi32Tray.NewProc("CreateDIBSection")
	procCreateBitmap          = modGdi32Tray.NewProc("CreateBitmap")
	procDeleteObject          = modGdi32Tray.NewProc("DeleteObject")

	trayClassOnce     sync.Once
	trayClassErr      error
	taskbarCreatedMsg uint32
	trayWndTable      sync.Map // hwnd uintptr -> *windowsTrayBackend
)

type notifyIconDataW struct {
	CbSize           uint32
	Hwnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeoutOrVer    uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     windows.Handle
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  windows.Handle
	HbmColor windows.Handle
}

type windowsTrayBackend struct {
	cfg   TrayConfig
	hwnd  windows.Handle
	hIcon windows.Handle

	mu        sync.RWMutex
	state     TrayState
	done      chan struct{}
	closeOnce sync.Once
}

func newPlatformTray(cfg TrayConfig) (platformTrayBackend, error) {
	b := &windowsTrayBackend{
		cfg:   cfg,
		state: cfg.InitialState.Normalize(),
		done:  make(chan struct{}),
	}
	ready := make(chan error, 1)
	go b.runLoop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return b, nil
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if taskbarCreatedMsg != 0 && msg == taskbarCreatedMsg {
		if raw, ok := trayWndTable.Load(hwnd); ok {
			b := raw.(*windowsTrayBackend)
			b.addOrUpdateIcon(nimAdd)
		}
		return 0
	}
	switch msg {
	case wmTrayCallback:
		raw, ok := trayWndTable.Load(hwnd)
		if !ok {
			return 0
		}
		b := raw.(*windowsTrayBackend)
		switch uint32(lParam) {
		case wmLButtonUp, wmLButtonDblClk:
			dispatchTrayMenuAction(b.cfg, trayMenuShow)
		case wmRButtonUp, wmContextMenu:
			b.showContextMenu()
		}
		return 0
	case wmTrayUpdateState:
		if raw, ok := trayWndTable.Load(hwnd); ok {
			b := raw.(*windowsTrayBackend)
			b.addOrUpdateIcon(nimModify)
		}
		return 0
	case wmCloseMsg:
		if raw, ok := trayWndTable.Load(hwnd); ok {
			b := raw.(*windowsTrayBackend)
			b.removeIcon()
		}
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroyMsg:
		trayWndTable.Delete(hwnd)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (b *windowsTrayBackend) runLoop(ready chan<- error) {
	defer close(b.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInst := windows.Handle(hInstRaw)

	className, err := windows.UTF16PtrFromString("protoMTrayWindowClass")
	if err != nil {
		ready <- err
		return
	}
	trayClassOnce.Do(func() {
		if msgName, merr := windows.UTF16PtrFromString("TaskbarCreated"); merr == nil {
			r, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(msgName)))
			taskbarCreatedMsg = uint32(r)
		}
		wc := wndClassExW{
			Size:      uint32(unsafe.Sizeof(wndClassExW{})),
			WndProc:   windows.NewCallback(trayWndProc),
			Instance:  hInst,
			ClassName: className,
		}
		r, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if r == 0 && !errorsIsClassExists(callErr) {
			trayClassErr = callErr
		}
	})
	if trayClassErr != nil {
		ready <- fmt.Errorf("platform: register Win32 tray class: %w", trayClassErr)
		return
	}

	hwndRaw, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		0, 0,
		uintptr(hInst),
		0,
	)
	if hwndRaw == 0 {
		ready <- fmt.Errorf("platform: CreateWindowExW for tray: %w", callErr)
		return
	}
	b.hwnd = windows.Handle(hwndRaw)
	trayWndTable.Store(hwndRaw, b)
	defer trayWndTable.Delete(hwndRaw)

	if err := b.addOrUpdateIcon(nimAdd); err != nil {
		b.removeIcon()
		_, _, _ = procDestroyWindow.Call(hwndRaw)
		ready <- err
		return
	}
	ready <- nil

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (b *windowsTrayBackend) addOrUpdateIcon(action uint32) error {
	b.mu.RLock()
	st := b.state
	b.mu.RUnlock()

	newIcon := createWinTrayIcon(st.Status)
	oldIcon := b.hIcon
	if newIcon != 0 {
		b.hIcon = newIcon
	}

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = b.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifTip
	if b.hIcon != 0 {
		nid.UFlags |= nifIcon
		nid.HIcon = b.hIcon
	}
	nid.UCallbackMessage = wmTrayCallback

	tip := b.cfg.Title + " — " + st.StatusLine()
	if tipUTF16, err := windows.UTF16FromString(tip); err == nil {
		n := copy(nid.SzTip[:len(nid.SzTip)-1], tipUTF16)
		nid.SzTip[n] = 0
	}

	r, _, callErr := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid)))
	if oldIcon != 0 && newIcon != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(oldIcon))
	}
	if r == 0 {
		return fmt.Errorf("platform: Shell_NotifyIconW(%d): %w", action, callErr)
	}
	return nil
}

func (b *windowsTrayBackend) removeIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = b.hwnd
	nid.UID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	if b.hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(b.hIcon))
		b.hIcon = 0
	}
}

func (b *windowsTrayBackend) showContextMenu() {
	b.mu.RLock()
	st := b.state
	b.mu.RUnlock()

	root := BuildTrayMenu(st)
	hMenu := buildWinPopupMenu(root.Children)
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(uintptr(hMenu))

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(b.hwnd))

	cmd, _, _ := procTrackPopupMenuEx.Call(
		uintptr(hMenu),
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		uintptr(b.hwnd),
		0,
	)
	if cmd != 0 {
		dispatchTrayMenuAction(b.cfg, int32(cmd))
	}
}

func buildWinPopupMenu(items []TrayMenuNode) windows.Handle {
	hMenuRaw, _, _ := procCreatePopupMenu.Call()
	if hMenuRaw == 0 {
		return 0
	}
	for _, it := range items {
		if it.Separator {
			_, _, _ = procAppendMenuW.Call(hMenuRaw, mfSeparator, 0, 0)
			continue
		}
		labelPtr, err := windows.UTF16PtrFromString(it.Label)
		if err != nil {
			continue
		}
		if len(it.Children) > 0 {
			sub := buildWinPopupMenu(it.Children)
			if sub == 0 {
				continue
			}
			_, _, _ = procAppendMenuW.Call(hMenuRaw, mfPopup|mfString, uintptr(sub), uintptr(unsafe.Pointer(labelPtr)))
			continue
		}
		flags := uintptr(mfString)
		if !it.Enabled {
			flags |= mfGrayed | mfDisabled
		}
		if it.Checked {
			flags |= mfChecked
		}
		_, _, _ = procAppendMenuW.Call(hMenuRaw, flags, uintptr(it.ID), uintptr(unsafe.Pointer(labelPtr)))
	}
	return windows.Handle(hMenuRaw)
}

func createWinTrayIcon(status TrayStatus) windows.Handle {
	const size = 32
	_, _, bgra := RenderTrayIconBGRA(status, size)

	var bmi bitmapInfo
	bmi.BmiHeader = bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       size,
		BiHeight:      -size, // negative height = top-down DIB
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	var bits unsafe.Pointer
	hColorRaw, _, _ := procCreateDIBSection.Call(
		0,
		uintptr(unsafe.Pointer(&bmi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hColorRaw == 0 || bits == nil {
		if hColorRaw != 0 {
			_, _, _ = procDeleteObject.Call(hColorRaw)
		}
		return 0
	}
	defer procDeleteObject.Call(hColorRaw)

	dst := unsafe.Slice((*byte)(bits), len(bgra))
	copy(dst, bgra)

	// 1-bit monochrome mask bitmap (all zeros = alpha channel from 32-bit color bitmap governs).
	var maskBits [size * size / 8]byte
	hMaskRaw, _, _ := procCreateBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&maskBits[0])))
	runtime.KeepAlive(&maskBits)
	if hMaskRaw == 0 {
		return 0
	}
	defer procDeleteObject.Call(hMaskRaw)

	ii := iconInfo{
		FIcon:    1,
		HbmMask:  windows.Handle(hMaskRaw),
		HbmColor: windows.Handle(hColorRaw),
	}
	hIconRaw, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return windows.Handle(hIconRaw)
}

func (b *windowsTrayBackend) update(state TrayState) {
	b.mu.Lock()
	b.state = state
	hwnd := b.hwnd
	b.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmTrayUpdateState, 0, 0)
	}
}

func (b *windowsTrayBackend) close() error {
	b.closeOnce.Do(func() {
		if b.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(b.hwnd), wmCloseMsg, 0, 0)
		}
		<-b.done
	})
	return nil
}
