//go:build darwin

package app

import (
	"strings"
	"sync"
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

// The mesh status refresh localizes peer labels from a worker goroutine via
// localize.Text. systemPreferredLanguages pushes an autorelease pool on that
// goroutine's OS thread, so it must pin the thread for the whole CF
// sequence; a migrating goroutine segfaulted in objc_autoreleasePoolPop.
func TestSystemPreferredLanguagesFromWorkerGoroutines(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if langs := systemPreferredLanguages(); len(langs) > 32 {
					t.Errorf("preferred languages = %d, want at most 32", len(langs))
				}
			}
		}()
	}
	wg.Wait()
}
