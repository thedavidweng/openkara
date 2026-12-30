package i18n

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

var pluralKey = regexp.MustCompile(`^(.*)_(zero|one|two|few|many|other)$`)
var placeholderPattern = regexp.MustCompile(`\{\{[^{}]+\}\}`)

var englishInvariantKeys = map[string]bool{
	"catalog.streaming.playlists":                  true,
	"catalog.streaming.sections.charts":            true,
	"catalog.streaming.sections.genres":            true,
	"catalog.streaming.duet":                       true,
	"app.name":                                     true,
	"settings.library.remoteLibraryDisplayName":    true,
	"settings.onlineSources.youtube":               true,
	"settings.apple.appleID":                       true,
	"setup.remoteProvider.dropbox.title":           true,
	"setup.remoteProvider.googleDrive.title":       true,
	"setup.remoteProvider.webdav.title":            true,
	"settings.library.icloudDrive":                 true,
	"settings.about.licenseName":                   true,
	"settings.integrity.assetTypeCdg":              true,
	"playlist.section":                             true,
	"settings.executionProvider.cpu":               true,
	"settings.executionProvider.xnnpack":           true,
	"settings.modelVariant.htdemucs":               true,
	"settings.runtime.label":                       true,
	"settings.runtime.runtime":                     true,
	"settings.runtime.version":                     true,
	"settings.runtime.updatePolicy.manual":         true,
	"settings.stemMode.fourStem":                   true,
	"settings.stemMode.twoStem":                    true,
	"songProperties.sha256":                        true,
	"songProperties.mediaGZip":                     true,
	"songProperties.channelsMono":                  true,
	"songProperties.channelsStereo":                true,
	"youtube.pastePlaceholder":                     true,
	"settings.streaming.registries.urlPlaceholder": true,
	"sidebar.widthValue":                           true,
	"settings.eq.gainValue":                        true,
	"settings.eq.minimumGain":                      true,
	"settings.eq.neutralGain":                      true,
	"settings.eq.maximumGain":                      true,
	"settings.eq.band60":                           true,
	"settings.eq.band230":                          true,
	"settings.eq.band910":                          true,
	"settings.eq.band3600":                         true,
	"settings.eq.band14000":                        true,
	"lyrics.fontSizeExtraSmall":                    true,
	"lyrics.style_karaoke":                         true,
	"lyrics.fontSizeSmall":                         true,
	"lyrics.fontSizeMedium":                        true,
	"lyrics.fontSizeLarge":                         true,
	"lyrics.fontSizeExtraLarge":                    true,
	"lyrics.fontSizeDecreaseShort":                 true,
	"lyrics.fontSizeIncreaseShort":                 true,
}

var localePluralCategories = map[string][]string{
	"zh-CN": {"other"}, "zh-TW": {"other"}, "ja": {"other"}, "ko": {"other"}, "th": {"other"}, "vi": {"other"}, "id": {"other"},
	"en": {"one", "other"}, "de": {"one", "other"}, "nl": {"one", "other"}, "tr": {"one", "other"},
	"es": {"one", "many", "other"}, "pt-BR": {"one", "many", "other"}, "fr": {"one", "many", "other"}, "it": {"one", "many", "other"},
	"ru": {"one", "few", "many", "other"}, "pl": {"one", "few", "many", "other"},
}

func splitPluralKeys(flat map[string]string, en map[string]string) (map[string]string, map[string]map[string]string) {
	normal := map[string]string{}
	plurals := map[string]map[string]string{}
	for key, value := range flat {
		parts := pluralKey.FindStringSubmatch(key)
		if parts == nil || en[parts[1]+"_other"] == "" {
			normal[key] = value
			continue
		}
		if plurals[parts[1]] == nil {
			plurals[parts[1]] = map[string]string{}
		}
		plurals[parts[1]][parts[2]] = value
	}
	return normal, plurals
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func missingKeys(want, got map[string]string) []string {
	var missing []string
	for key := range want {
		if _, ok := got[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return missing
}

func sameCategories(got map[string]string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, category := range want {
		if got[category] == "" {
			return false
		}
	}
	return true
}

func englishInvariant(key string) bool {
	return strings.HasPrefix(key, "languageNames.") || englishInvariantKeys[key]
}

func placeholderSourceKey(key string, en map[string]string) string {
	if en[key] != "" {
		return key
	}
	parts := pluralKey.FindStringSubmatch(key)
	if parts == nil {
		return key
	}
	return parts[1] + "_other"
}

func placeholdersEqual(english, translated string) bool {
	enPlaceholders := placeholderPattern.FindAllString(english, -1)
	translatedPlaceholders := placeholderPattern.FindAllString(translated, -1)
	sort.Strings(enPlaceholders)
	sort.Strings(translatedPlaceholders)
	return strings.Join(enPlaceholders, "\x00") == strings.Join(translatedPlaceholders, "\x00")
}

func limitedList(keys []string) string {
	if len(keys) <= 8 {
		return strings.Join(keys, ", ")
	}
	return strings.Join(keys[:8], ", ") + ", …"
}

func TestLocaleParityWithEnglish(t *testing.T) {
	catalogs, err := loadCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	en := flattenedStrings(catalogs["en"], "", nil)
	enNormal, enPlurals := splitPluralKeys(en, en)
	for locale, catalog := range catalogs {
		if locale == "en" {
			continue
		}
		flat := flattenedStrings(catalog, "", nil)
		normal, plurals := splitPluralKeys(flat, en)
		if missing := missingKeys(enNormal, normal); len(missing) != 0 {
			t.Errorf("%s missing %d keys: %s", locale, len(missing), limitedList(missing))
		}
		if extra := missingKeys(normal, enNormal); len(extra) != 0 {
			t.Errorf("%s has %d extra keys: %s", locale, len(extra), limitedList(extra))
		}
		for base := range enPlurals {
			if !sameCategories(plurals[base], localePluralCategories[locale]) {
				t.Errorf("%s plural forms for %s: got %v, want categories %v", locale, base, sortedKeys(plurals[base]), localePluralCategories[locale])
			}
		}
		for _, key := range sortedKeys(flat) {
			value := flat[key]
			sourceKey := placeholderSourceKey(key, en)
			if !placeholdersEqual(en[sourceKey], value) {
				t.Errorf("%s %s placeholders do not match English", locale, key)
			}
			english := en[key]
			if english == "" {
				english = en[sourceKey]
			}
			if value == english && !englishInvariant(key) {
				t.Errorf("%s %s is still English: %q", locale, key, value)
			}
		}
	}
}
