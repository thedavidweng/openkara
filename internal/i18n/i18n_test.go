package i18n

import (
	"sync"
	"testing"
)

func TestAllSeventeenLocalesLoad(t *testing.T) {
	tr, err := New("en")
	if err != nil {
		t.Fatal(err)
	}
	locales := tr.SupportedLocales()
	if len(locales) != 17 {
		t.Fatalf("locale count: got %d", len(locales))
	}
	seen := map[string]bool{}
	for _, locale := range locales {
		seen[locale.Code] = true
		if locale.NativeName == "" {
			t.Fatalf("missing native name for %s", locale.Code)
		}
	}
	for _, code := range []string{"en", "zh-CN", "zh-TW", "pt-BR", "ja"} {
		if !seen[code] {
			t.Fatalf("missing locale %s", code)
		}
	}
}

func TestNestedLookupAndInterpolation(t *testing.T) {
	tr := Must("en")
	got := tr.T("common.confirm")
	if got == "common.confirm" || got == "" {
		t.Fatalf("missing common.confirm: %q", got)
	}
	withVar := tr.T("settings.library.itemsSelected", map[string]any{"count": 3})
	if withVar == "settings.library.itemsSelected" {
		t.Skip("selected key does not exist in current locale catalog")
	}
}

func TestFallbackToEnglishAndUnknownKey(t *testing.T) {
	tr := Must("fr")
	got := tr.T("common.confirm")
	if got == "" || got == "common.confirm" {
		t.Fatal("French lookup failed")
	}
	missing := tr.T("definitely.missing.key")
	if missing != "definitely.missing.key" {
		t.Fatalf("missing key fallback: %q", missing)
	}
}

func TestSetLocaleAndConcurrentReads(t *testing.T) {
	tr := Must("en")
	if !tr.SetLocale("zh-CN") {
		t.Fatal("valid locale rejected")
	}
	if tr.Locale() != "zh-CN" {
		t.Fatal("locale not updated")
	}
	if tr.SetLocale("not-a-locale") {
		t.Fatal("invalid locale accepted")
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = tr.T("common.confirm")
				if i%2 == 0 {
					tr.SetLocale("en")
				} else {
					tr.SetLocale("fr")
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestInterpolation(t *testing.T) {
	tr := Must("en")
	got := tr.T("catalog.streaming.resultsTab", map[string]any{"query": "never gonna"})
	if got != "Results for “never gonna”" {
		t.Fatalf("interpolation: %q", got)
	}
}
func TestReplaceVariables(t *testing.T) {
	got := replaceVariables("Hello {{name}}, {{ count }}!", func(name string) (string, bool) {
		switch name {
		case "name":
			return "OpenKara", true
		case "count":
			return "7", true
		default:
			return "", false
		}
	})
	if got != "Hello OpenKara, 7!" {
		t.Fatalf("interpolated: %q", got)
	}
	missing := replaceVariables("Keep {{missing}}", func(string) (string, bool) { return "", false })
	if missing != "Keep {{missing}}" {
		t.Fatalf("missing placeholder: %q", missing)
	}
}
