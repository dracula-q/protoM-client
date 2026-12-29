//go:build linux && !android

package desktopshared

import (
	"crypto/sha256"
	"os"
	"path/filepath"
)

// Set by the Linux packager when the GUI and its headless companion are built
// together. This is a release-pair check, not an authorization credential.
var bundledHelperSHA256 string

func releaseHelperSource(exe, expected string, hashFile func(string) (string, error)) string {
	if filepath.Base(exe) == "protom-desktop" || len(expected) != 2*sha256.Size {
		return exe
	}
	sibling := filepath.Join(filepath.Dir(exe), "protom-desktop")
	fi, err := os.Lstat(sibling)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return exe
	}
	if got, err := hashFile(sibling); err == nil && got == expected {
		return sibling
	}
	// The single-binary updater may have replaced only the GUI. Its headless
	// installer subcommand is dispatched before UI startup; never execute an
	// unrelated neighbor to probe which switches it supports.
	return exe
}
