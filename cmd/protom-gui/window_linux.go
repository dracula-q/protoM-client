//go:build linux && !android

package main

import (
	"fmt"

	"gioui.org/app"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

type platformWindowHandle struct {
	parentWindow string
	hwnd         uintptr
}

func capturePlatformWindowHandle(ev app.ViewEvent) platformWindowHandle {
	if xev, ok := ev.(app.X11ViewEvent); ok && xev.Window != 0 {
		return platformWindowHandle{
			parentWindow: fmt.Sprintf("x11:%x", xev.Window),
		}
	}
	// On Wayland/Niri without zxdg_exporter_v2, XDG Portal spec expects empty parent_window.
	return platformWindowHandle{}
}

func applyPlatformWindowTheme(_ platformWindowHandle, _ theme.Palette) {}
