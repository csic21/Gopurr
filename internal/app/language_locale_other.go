//go:build !darwin && !windows

package app

import "os"

func systemPreferredLanguages() []string {
	return languageTagsFromEnv(os.Getenv)
}
