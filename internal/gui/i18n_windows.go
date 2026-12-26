//go:build windows

package gui

import "golang.org/x/sys/windows"

// platformUILanguages returns the user's preferred Windows UI languages as
// BCP-47 names (e.g. "ru-RU", "en-US").
func platformUILanguages() []string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return langs
}
