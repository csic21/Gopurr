//go:build windows

package app

import "golang.org/x/sys/windows"

// A Windows GUI process does not get the UI language from LANG. The tray
// follows the user's preferred UI languages, then the system list.
func systemPreferredLanguages() []string {
	if langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME); err == nil && len(langs) > 0 {
		return langs
	}
	langs, err := windows.GetSystemPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return langs
}
