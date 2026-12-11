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
		"Node-based", "app registration", "integrity record", "database entries",
		"ONNX", "XNNPACK", "SIMD", "WebGPU", "copy the debug info",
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
				if strings.Contains(value, phrase) {
					t.Errorf("%s %s contains implementation talk %q: %q", locale, key, phrase, value)
				}
			}
		}
	}
}
