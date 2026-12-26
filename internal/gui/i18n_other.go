//go:build !windows

package gui

// platformUILanguages has no extra source beyond the POSIX locale environment
// on non-Windows platforms.
func platformUILanguages() []string { return nil }
