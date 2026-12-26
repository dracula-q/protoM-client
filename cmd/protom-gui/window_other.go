//go:build (!linux || android) && !windows

package main

import (
	"gioui.org/app"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

type platformWindowHandle struct {
	parentWindow string
	hwnd         uintptr
}

func capturePlatformWindowHandle(_ app.ViewEvent) platformWindowHandle {
	return platformWindowHandle{}
}

func applyPlatformWindowTheme(_ platformWindowHandle, _ theme.Palette) {}
