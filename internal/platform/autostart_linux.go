//go:build linux && !android

package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func linuxAutostartPath(appID string) (string, error) {
	cfgDir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if cfgDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("platform: determine home directory for autostart: %w", err)
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return filepath.Join(cfgDir, "autostart", appID+".desktop"), nil
}

func setPlatformAutostart(opts AutostartOptions, enabled bool) error {
	path, err := linuxAutostartPath(opts.AppID)
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("platform: remove autostart entry %s: %w", path, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("platform: create autostart directory: %w", err)
	}
	content := formatDesktopEntry(opts)
	if err := atomicWriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("platform: write autostart entry %s: %w", path, err)
	}
	return nil
}

func isPlatformAutostartEnabled(appID string) (bool, error) {
	path, err := linuxAutostartPath(appID)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.EqualFold(trimmed, "Hidden=true") || strings.EqualFold(trimmed, "X-GNOME-Autostart-enabled=false") {
			return false, nil
		}
	}
	return true, nil
}
