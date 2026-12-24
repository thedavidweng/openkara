package i18n

import (
	"strings"
	"testing"
)

func flattenedStrings(value any, prefix string, out map[string]string) map[string]string {
	if out == nil {
		out = map[string]string{}
	}
	object, ok := value.(map[string]any)
	if !ok {
		if text, ok := value.(string); ok {
			out[prefix] = text
		}
		return out
	}
	for key, child := range object {
		next := key
		if prefix != "" {
			next = prefix + "." + key
		}
		flattenedStrings(child, next, out)
	}
	return out
}

func TestMicrophoneExclusiveFallbackCopyExists(t *testing.T) {
	catalogs, err := loadCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	for locale, catalog := range catalogs {
		if flattenedStrings(catalog, "", nil)["settings.microphone.exclusiveFallback"] == "" {
			t.Errorf("%s missing microphone shared-mode copy", locale)
		}
	}
}

func TestUserFacingCopyAvoidsImplementationTalk(t *testing.T) {
	catalogs, err := loadCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	required := []string{
		"settings.streaming.replacementNotice.body",
		"settings.streaming.registries.addBody",
		"settings.library.googleDriveBundledDescription",
		"settings.library.dropboxBundledDescription",
		"settings.integrity.confirmCleanupMessage",
		"settings.confirmDeleteRuntime.message",
		"settings.executionProvider.xnnpackPlain",
		"bootstrap.outdatedModel",
		"bootstrap.outdatedModelHint",
		"errors.modelUnavailableMessage",
		"errors.runtimePostDownloadTimeoutMessage",
	}
	bannedPhrases := []string{
		"Node-based", "copy the debug info",
	}
	for locale, catalog := range catalogs {
		flat := flattenedStrings(catalog, "", nil)
		for _, key := range required {
			if flat[key] == "" {
				t.Errorf("%s missing copy key %s", locale, key)
			}
		}
		for _, key := range []string{"setup.remoteProvider.availableNow", "setup.remoteProvider.plannedLater"} {
			if _, ok := flat[key]; ok {
				t.Errorf("%s still has obsolete key %s", locale, key)
			}
		}
		for key, value := range flat {
			if !strings.HasPrefix(key, "settings.runtime.") && !strings.HasPrefix(key, "settings.dangerZone.") && !strings.HasPrefix(key, "settings.confirmDeleteRuntime.") && !strings.HasPrefix(key, "bootstrap.") && !strings.HasPrefix(key, "settings.executionProvider.") && !strings.HasPrefix(key, "settings.streaming.") && !strings.HasPrefix(key, "settings.library.") && !strings.HasPrefix(key, "settings.integrity.") && !strings.HasPrefix(key, "errors.") {
				continue
			}
			for _, phrase := range bannedPhrases {
				if key == "settings.streaming.replacementNotice.body" && phrase == "Node-based" {
					continue
				}
				if strings.Contains(value, phrase) {
					t.Errorf("%s %s contains implementation talk %q: %q", locale, key, phrase, value)
				}
			}
		}
	}
}

func TestPhoneRemoteCopyIsPluralAndPlain(t *testing.T) {
	catalogs, err := loadCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	categories := map[string][]string{
		"zh-CN": {"other"}, "zh-TW": {"other"}, "ja": {"other"}, "ko": {"other"}, "th": {"other"}, "vi": {"other"}, "id": {"other"},
		"en": {"one", "other"}, "de": {"one", "other"}, "nl": {"one", "other"}, "tr": {"one", "other"},
		"es": {"one", "many", "other"}, "pt-BR": {"one", "many", "other"}, "fr": {"one", "many", "other"}, "it": {"one", "many", "other"},
		"ru": {"one", "few", "many", "other"}, "pl": {"one", "few", "many", "other"},
	}
	for locale, required := range categories {
		flat := flattenedStrings(catalogs[locale], "", nil)
		keys := []string{
			"settings.phoneRemote.statusWaiting",
			"settings.microphone.phoneScan",
			"settings.microphone.phoneName",
			"settings.microphone.phoneCertHint",
			"settings.microphone.phoneNetworkHint",
			"settings.microphone.phoneCertShort",
			"settings.phoneRemote.trouble",
			"settings.phoneRemote.newQR",
			"settings.phoneRemote.newQRHint",
			"settings.phoneRemote.newQRDone",
			"settings.phoneRemote.newQRFailed",
		}
		for _, category := range required {
			keys = append(keys, "settings.phoneRemote.statusConnected_"+category)
		}
		for _, key := range keys {
			value := flat[key]
			if value == "" {
				t.Errorf("%s missing %s", locale, key)
			}
			if strings.Contains(value, "—") {
				t.Errorf("%s %s contains an em dash: %q", locale, key, value)
			}
		}
	}
}
