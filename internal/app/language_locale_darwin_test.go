//go:build darwin

package app

import (
	"strings"
	"testing"
)

func TestDarwinPreferredLanguagesReadable(t *testing.T) {
	langs := systemPreferredLanguages()
	if len(langs) == 0 {
		t.Fatal("system reported no preferred languages")
	}
	for _, tag := range langs {
		if strings.TrimSpace(tag) == "" || strings.ContainsAny(tag, "\x00\n") {
			t.Fatalf("bad language tag %q in %q", tag, langs)
		}
	}
	got := MatchLanguage(langs)
	if got != LanguageChinese && got != LanguageEnglish {
		t.Fatalf("preferred languages %q resolved to %q", langs, got)
	}
	t.Logf("preferred languages %q -> %s", langs, got)
}
