package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	mygoi18n "github.com/egoist/mygo/i18n"
)

//go:embed locales/*.json
var localeFS embed.FS

type Locale struct {
	Code       string `json:"code"`
	NativeName string `json:"native_name"`
}

var nativeNames = map[string]string{
	"de": "Deutsch", "en": "English", "es": "Español", "fr": "Français",
	"id": "Bahasa Indonesia", "it": "Italiano", "ja": "日本語", "ko": "한국어",
	"nl": "Nederlands", "pl": "Polski", "pt-BR": "Português (Brasil)", "ru": "Русский",
	"th": "ไทย", "tr": "Türkçe", "vi": "Tiếng Việt", "zh-CN": "简体中文", "zh-TW": "繁體中文",
}

type Translator struct {
	mu       sync.RWMutex
	locale   string
	catalogs map[string]map[string]any
}

func New(locale string) (*Translator, error) {
	catalogs, err := loadCatalogs()
	if err != nil {
		return nil, err
	}
	t := &Translator{locale: "en", catalogs: catalogs}
	if _, ok := catalogs[locale]; ok {
		t.locale = locale
	}
	return t, nil
}

func Must(locale string) *Translator {
	t, err := New(locale)
	if err != nil {
		panic(err)
	}
	return t
}

func loadCatalogs() (map[string]map[string]any, error) {
	entries, err := fs.ReadDir(localeFS, "locales")
	if err != nil {
		return nil, err
	}
	catalogs := make(map[string]map[string]any, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		code := strings.TrimSuffix(entry.Name(), ".json")
		data, err := localeFS.ReadFile("locales/" + entry.Name())
		if err != nil {
			return nil, err
		}
		var catalog map[string]any
		if err := json.Unmarshal(data, &catalog); err != nil {
			return nil, fmt.Errorf("locale %s: %w", code, err)
		}
		catalogs[code] = catalog
	}
	if _, ok := catalogs["en"]; !ok {
		return nil, fmt.Errorf("required English locale is missing")
	}
	return catalogs, nil
}

func (t *Translator) Locale() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.locale
}

func (t *Translator) SetLocale(code string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.catalogs[code]; !ok {
		return false
	}
	t.locale = code
	return true
}

func (t *Translator) SupportedLocales() []Locale {
	t.mu.RLock()
	defer t.mu.RUnlock()
	codes := make([]string, 0, len(t.catalogs))
	for code := range t.catalogs {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	locales := make([]Locale, 0, len(codes))
	for _, code := range codes {
		name := nativeNames[code]
		if name == "" {
			name = code
		}
		locales = append(locales, Locale{Code: code, NativeName: name})
	}
	return locales
}

func (t *Translator) T(key string, vars ...map[string]any) string {
	return mygoi18n.Say(func(string) string { return t.translate(key, vars...) })
}

func (t *Translator) translate(key string, vars ...map[string]any) string {
	t.mu.RLock()
	locale := t.locale
	catalogs := t.catalogs
	t.mu.RUnlock()
	value, ok := lookup(catalogs[locale], key)
	if !ok && locale != "en" {
		value, ok = lookup(catalogs["en"], key)
	}
	if !ok {
		return key
	}
	return interpolate(value, mergeVars(vars...))
}

// TCount translates a count-aware string using the CLDR plural category of
// the active locale. Count-aware catalog keys follow i18next's suffixes:
// zero, one, two, few, many and other.
func (t *Translator) TCount(key string, count int, vars ...map[string]any) string {
	return mygoi18n.Say(func(string) string { return t.translateCount(key, count, vars...) })
}

func (t *Translator) translateCount(key string, count int, vars ...map[string]any) string {
	t.mu.RLock()
	locale := t.locale
	catalogs := t.catalogs
	t.mu.RUnlock()
	category := pluralCategory(locale, count)
	merged := mergeVars(vars...)
	merged["count"] = count
	for _, candidate := range []string{key + "_" + category, key + "_other", key} {
		if value, ok := lookup(catalogs[locale], candidate); ok {
			return interpolate(value, merged)
		}
		if locale != "en" {
			if value, ok := lookup(catalogs["en"], candidate); ok {
				return interpolate(value, merged)
			}
		}
	}
	return key
}

func mergeVars(vars ...map[string]any) map[string]any {
	merged := make(map[string]any)
	for _, m := range vars {
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

func pluralCategory(locale string, count int) string {
	operands, _ := mygoi18n.NewOperands(count)
	return mygoi18n.PluralCategory(locale, operands).String()
}

func lookup(catalog map[string]any, key string) (string, bool) {
	var current any = catalog
	for _, part := range strings.Split(key, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		current, ok = object[part]
		if !ok {
			return "", false
		}
	}
	value, ok := current.(string)
	return value, ok
}

func interpolate(template string, vars map[string]any) string {
	return replaceVariables(template, func(name string) (string, bool) {
		value, ok := vars[name]
		if !ok {
			return "", false
		}
		return fmt.Sprint(value), true
	})
}

func replaceVariables(template string, resolve func(string) (string, bool)) string {
	var out strings.Builder
	remaining := template
	for {
		start := strings.Index(remaining, "{{")
		if start < 0 {
			out.WriteString(remaining)
			break
		}
		out.WriteString(remaining[:start])
		rest := remaining[start+2:]
		end := strings.Index(rest, "}}")
		if end < 0 {
			out.WriteString(remaining[start:])
			break
		}
		name := strings.TrimSpace(rest[:end])
		if value, ok := resolve(name); ok {
			out.WriteString(value)
		} else {
			out.WriteString("{{" + rest[:end] + "}}")
		}
		remaining = rest[end+2:]
	}
	return out.String()
}
