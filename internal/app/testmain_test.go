package app

import (
	"os"
	"testing"

	"gopurr/internal/localize"
)

// Existing interaction and render fixtures explicitly use Chinese, independent
// of the host's preferred languages. Language tests override this per test.
func TestMain(m *testing.M) {
	localize.SetLanguageSource(currentLocale)
	SetLocaleFunc(func() string { return LanguageChinese })
	// Keep mainGate serialization under go test so async completions never race each other.
	os.Exit(m.Run())
}
