package i18n

import (
	"sync"
	"testing"
)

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

func TestCountTranslationUsesLocalePluralCategories(t *testing.T) {
	cases := []struct {
		locale string
		count  int
		want   string
	}{
		{"en", 1, "On · 1 phone connected"},
		{"en", 2, "On · 2 phones connected"},
		{"zh-CN", 2, "已开启 · 已连接 2 部手机"},
		{"ru", 1, "Включено · подключён 1 телефон"},
		{"ru", 2, "Включено · подключено 2 телефона"},
		{"ru", 5, "Включено · подключено 5 телефонов"},
		{"pl", 2, "Włączony · połączono 2 telefony"},
		{"pl", 5, "Włączony · połączono 5 telefonów"},
	}
	for _, tc := range cases {
		tr := Must(tc.locale)
		if got := tr.TCount("settings.phoneRemote.statusConnected", tc.count); got != tc.want {
			t.Errorf("%s/%d = %q, want %q", tc.locale, tc.count, got, tc.want)
		}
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
