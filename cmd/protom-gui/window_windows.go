//go:build windows

package main

import (
	"image/color"
	"unsafe"

	"gioui.org/app"
	"golang.org/x/sys/windows"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

var (
	dwmapiDLL                 = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapiDLL.NewProc("DwmSetWindowAttribute")
)

const (
	dwmwaUseImmersiveDarkMode    = 20
	dwmwaUseImmersiveDarkModeOld = 19
	dwmwaWindowCornerPreference  = 33
	dwmwaBorderColor             = 34
	dwmwaCaptionColor            = 35
	dwmwcpRound                  = 2
)

type platformWindowHandle struct {
	parentWindow string
	hwnd         uintptr
}

func capturePlatformWindowHandle(ev app.ViewEvent) platformWindowHandle {
	wev, ok := ev.(app.Win32ViewEvent)
	if !ok || wev.HWND == 0 {
		return platformWindowHandle{}
	}
	return platformWindowHandle{hwnd: wev.HWND}
}

func nrgbaToColorRef(c color.NRGBA) uint32 {
	// Win32 COLORREF layout is 0x00BBGGRR.
	return uint32(c.B)<<16 | uint32(c.G)<<8 | uint32(c.R)
}

func applyPlatformWindowTheme(h platformWindowHandle, pal theme.Palette) {
	if h.hwnd == 0 {
		return
	}
	if err := procDwmSetWindowAttribute.Find(); err != nil {
		return
	}
	var dark int32 = 1
	if pal.IsLight {
		dark = 0
	}
	_, _, _ = procDwmSetWindowAttribute.Call(
		h.hwnd,
		dwmwaUseImmersiveDarkMode,
		uintptr(unsafe.Pointer(&dark)),
		unsafe.Sizeof(dark),
	)
	_, _, _ = procDwmSetWindowAttribute.Call(
		h.hwnd,
		dwmwaUseImmersiveDarkModeOld,
		uintptr(unsafe.Pointer(&dark)),
		unsafe.Sizeof(dark),
	)
	var corner int32 = dwmwcpRound
	_, _, _ = procDwmSetWindowAttribute.Call(
		h.hwnd,
		dwmwaWindowCornerPreference,
		uintptr(unsafe.Pointer(&corner)),
		unsafe.Sizeof(corner),
	)
	captionCol := nrgbaToColorRef(pal.Bg)
	_, _, _ = procDwmSetWindowAttribute.Call(
		h.hwnd,
		dwmwaCaptionColor,
		uintptr(unsafe.Pointer(&captionCol)),
		unsafe.Sizeof(captionCol),
	)
	borderCol := nrgbaToColorRef(pal.Line)
	_, _, _ = procDwmSetWindowAttribute.Call(
		h.hwnd,
		dwmwaBorderColor,
		uintptr(unsafe.Pointer(&borderCol)),
		unsafe.Sizeof(borderCol),
	)
}
