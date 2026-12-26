package main

import "gioui.org/app"

const appID = "dev.protom.client"

// init pins Gio's platform application identifier before any window exists.
// Gio's own package init fills ID from the executable basename when it is
// empty, so this must overwrite that fallback (the linker also receives the
// same value via -X gioui.org/app.ID=dev.protom.client in release builds).
func init() {
	app.ID = appID
}
