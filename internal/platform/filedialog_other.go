//go:build (!linux || android) && !windows

package platform

import "context"

func openPlatformFileDialog(_ context.Context, _ FileDialogOptions) (string, error) {
	return "", ErrFileDialogUnavailable
}

func savePlatformFileDialog(_ context.Context, _ SaveFileDialogOptions) (string, error) {
	return "", ErrFileDialogUnavailable
}

func revealPlatformDirectory(_ context.Context, _ string) error {
	return ErrFileDialogUnavailable
}
