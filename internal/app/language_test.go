package app

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLanguagePreferences(t *testing.T) {
	path := prefsPathFor(t.TempDir())
	for _, language := range languages {
		a := &App{prefs: defaultPrefs(), prefsPath: path}
		p := a.Prefs()
		p.Language = language
		if err := a.UpdatePrefs(p); err != nil {
			t.Fatal(err)
		}
		reloaded := &App{prefsPath: path}
		reloaded.loadPrefs()
		if reloaded.Prefs().Language != language {
			t.Fatalf("language %q was not persisted", language)
		}
		want := language
		if want == LanguageSystem {
			want = ""
		}
		if reloaded.Prefs().NativeLanguage() != want {
			t.Fatal("wrong native language override")
		}
	}
	for _, body := range []string{`{"lightMode":true}`, `{"language":"fr","lightMode":true}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		a := &App{prefsPath: path}
		a.loadPrefs()
		if p := a.Prefs(); p.Language != LanguageSystem || !p.LightMode {
			t.Fatalf("migration lost settings: %+v", p)
		}
		p := a.Prefs()
		p.Language = "invalid"
		if err := a.UpdatePrefs(p); err == nil || a.Prefs().Language != LanguageSystem {
			t.Fatal("invalid language published")
		}
	}
}

func TestSystemLanguageDrivesTrayMenu(t *testing.T) {
	setSystemLanguagesForTest(func() []string { return []string{"zh-Hans-CN", "en-US"} })
	t.Cleanup(func() {
		setSystemLanguagesForTest(nil)
		SetLocaleFunc(func() string { return LanguageChinese })
	})
	a := &App{prefs: defaultPrefs()}
	ConfigureLanguages(a.Prefs())
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "show-window").Label; label != "显示窗口" {
		t.Fatalf("Chinese system tray = %q", label)
	}
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "quit").Label; label != "退出 Gopurr" {
		t.Fatalf("Chinese system quit = %q", label)
	}

	// The menu is built when it opens, so a later system-language change applies.
	setSystemLanguagesForTest(func() []string { return []string{"en-GB"} })
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "show-window").Label; label != "Show Window" {
		t.Fatalf("English system tray = %q", label)
	}
	setSystemLanguagesForTest(func() []string { return []string{"zh-Hant-TW"} })
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "show-window").Label; label != "Show Window" {
		t.Fatalf("Traditional Chinese tray = %q", label)
	}
	setSystemLanguagesForTest(func() []string { return nil })
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "quit").Label; label != "Quit Gopurr" {
		t.Fatalf("missing system languages tray = %q", label)
	}

	// An explicit choice still overrides the system list.
	prefs := a.Prefs()
	prefs.Language = LanguageChinese
	ConfigureLanguages(prefs)
	setSystemLanguagesForTest(func() []string { return []string{"en-US"} })
	if label := findTrayItem(t, a.trayItems(false, nil, func() {}), "show-window").Label; label != "显示窗口" {
		t.Fatalf("explicit Chinese tray = %q", label)
	}
}

func TestLocaleEnvTag(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"zh_CN.UTF-8", "zh_CN"},
		{"zh_CN.UTF-8@latin", "zh_CN"},
		{"en_GB", "en_GB"},
		{" C ", ""},
		{"C.UTF-8", ""},
		{"POSIX", ""},
		{"", ""},
	} {
		if got := localeEnvTag(tc.in); got != tc.want {
			t.Fatalf("localeEnvTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	getenv := func(key string) string {
		switch key {
		case "LC_ALL":
			return "C"
		case "LC_MESSAGES":
			return "zh_CN.UTF-8"
		default:
			return "en_US.UTF-8"
		}
	}
	if got := languageTagsFromEnv(getenv); len(got) != 1 || got[0] != "zh_CN" {
		t.Fatalf("languageTagsFromEnv = %q", got)
	}
}

func TestLanguageMatching(t *testing.T) {
	for _, tc := range []struct {
		preferred []string
		want      string
	}{
		{[]string{"zh-CN"}, LanguageChinese},
		{[]string{"zh-SG"}, LanguageChinese},
		{[]string{"en-GB"}, LanguageEnglish},
		{[]string{"ja-JP"}, LanguageEnglish},
		{[]string{"zh-TW"}, LanguageEnglish},
		{[]string{"de-DE", "zh-CN"}, LanguageChinese},
		{nil, LanguageEnglish},
	} {
		got := MatchLanguage(tc.preferred)
		if got == "" {
			got = LanguageEnglish
		}
		if got != tc.want {
			t.Fatalf("%v: got %q, want %q", tc.preferred, got, tc.want)
		}
	}
}

func TestTranslationCatalogCoverage(t *testing.T) {
	// Every literal marked for translation must have an English fallback, and
	// printf arguments must retain their types and order in each translation.
	englishJSON, err := os.ReadFile("../localize/en.json")
	if err != nil {
		t.Fatal(err)
	}
	var englishMessages map[string]string
	if err := json.Unmarshal(englishJSON, &englishMessages); err != nil {
		t.Fatal(err)
	}
	verbs := regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || id.Name != "tr" || len(call.Args) != 1 {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			key, _ := strconv.Unquote(lit.Value)
			if _, ok := englishMessages[key]; !ok {
				t.Errorf("%s: missing English translation for %q", path, key)
			}
			return true
		})
	}
	var entries map[string]string
	if err := json.Unmarshal(englishJSON, &entries); err != nil {
		t.Fatal(err)
	}
	for source, english := range entries {
		if strings.Join(verbs.FindAllString(source, -1), ",") != strings.Join(verbs.FindAllString(english, -1), ",") {
			t.Errorf("printf placeholders differ: %q -> %q", source, english)
		}
	}
}

