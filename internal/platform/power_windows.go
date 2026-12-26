//go:build windows

package platform

import (
	"context"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmPowerBroadcast    = 0x0218
	wmCloseMsg          = 0x0010
	wmDestroyMsg        = 0x0002
	pbtAPMResumeSuspend = 0x0007
	pbtAPMResumeAuto    = 0x0012
)

var (
	modUser32Power       = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW = modUser32Power.NewProc("RegisterClassExW")
	procCreateWindowExW  = modUser32Power.NewProc("CreateWindowExW")
	procDefWindowProcW   = modUser32Power.NewProc("DefWindowProcW")
	procDestroyWindow    = modUser32Power.NewProc("DestroyWindow")
	procGetMessageW      = modUser32Power.NewProc("GetMessageW")
	procTranslateMessage = modUser32Power.NewProc("TranslateMessage")
	procDispatchMessageW = modUser32Power.NewProc("DispatchMessageW")
	procPostMessageW     = modUser32Power.NewProc("PostMessageW")
	procPostQuitMessage  = modUser32Power.NewProc("PostQuitMessage")
	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")

	powerClassOnce sync.Once
	powerClassErr  error
	powerWndTable  sync.Map // hwnd uintptr -> func()
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	Hwnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

func powerWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmPowerBroadcast:
		if wParam == pbtAPMResumeAuto || wParam == pbtAPMResumeSuspend {
			if cb, ok := powerWndTable.Load(hwnd); ok {
				go cb.(func())()
			}
		}
		return 1
	case wmCloseMsg:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroyMsg:
		powerWndTable.Delete(hwnd)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func watchPlatformSleepResume(ctx context.Context, onWake func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInst := windows.Handle(hInstRaw)

	className, err := windows.UTF16PtrFromString("protoMPowerMonitorClass")
	if err != nil {
		return
	}
	powerClassOnce.Do(func() {
		wc := wndClassExW{
			Size:      uint32(unsafe.Sizeof(wndClassExW{})),
			WndProc:   windows.NewCallback(powerWndProc),
			Instance:  hInst,
			ClassName: className,
		}
		r, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if r == 0 && !errorsIsClassExists(callErr) {
			powerClassErr = callErr
		}
	})
	if powerClassErr != nil {
		return
	}

	// Top-level hidden window receives WM_POWERBROADCAST (HWND_MESSAGE windows do not).
	hwndRaw, _, _ := procCreateWindowExW.Call(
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
		return
	}
	powerWndTable.Store(hwndRaw, onWake)
	defer powerWndTable.Delete(hwndRaw)

	stop := context.AfterFunc(ctx, func() {
		_, _, _ = procPostMessageW.Call(hwndRaw, wmCloseMsg, 0, 0)
	})
	defer stop()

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

func errorsIsClassExists(err error) bool {
	if errno, ok := err.(windows.Errno); ok {
		return errno == windows.ERROR_CLASS_ALREADY_EXISTS
	}
	return false
}
