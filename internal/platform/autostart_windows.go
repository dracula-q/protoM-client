//go:build windows

package platform

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const windowsRunRegistryPath = `Software\Microsoft\Windows\CurrentVersion\Run`

func setPlatformAutostart(opts AutostartOptions, enabled bool) error {
	if !enabled {
		k, err := registry.OpenKey(registry.CURRENT_USER, windowsRunRegistryPath, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("platform: open HKCU Run key: %w", err)
		}
		defer k.Close()
		if err := k.DeleteValue(opts.AppID); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("platform: delete autostart registry value %q: %w", opts.AppID, err)
		}
		return nil
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, windowsRunRegistryPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("platform: open/create HKCU Run key: %w", err)
	}
	defer k.Close()

	cmdLine := formatWindowsRunCommand(opts.ExecPath, opts.Args)
	if err := k.SetStringValue(opts.AppID, cmdLine); err != nil {
		return fmt.Errorf("platform: set autostart registry value %q: %w", opts.AppID, err)
	}
	return nil
}

func isPlatformAutostartEnabled(appID string) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsRunRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("platform: open HKCU Run key: %w", err)
	}
	defer k.Close()

	val, _, err := k.GetStringValue(appID)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(val) != "", nil
}
