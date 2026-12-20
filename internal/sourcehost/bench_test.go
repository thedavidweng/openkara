package sourcehost

import (
	"context"
	"fmt"
	"testing"
)

func benchRedactorSecrets(r *sourceRedactor, count int) {
	secrets := make([]string, count)
	for i := range secrets {
		secrets[i] = fmt.Sprintf("secret-token-%04d-padding", i)
	}
	r.remember(secrets...)
}

func BenchmarkRedactorRedactString_256Secrets(b *testing.B) {
	r := newSourceRedactor()
	benchRedactorSecrets(r, 256)
	value := "user message with no secret material in it at all, just plain text"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.redactString(value)
	}
}

func BenchmarkRedactorSanitizeFields_Nested(b *testing.B) {
	r := newSourceRedactor()
	benchRedactorSecrets(r, 256)
	fields := map[string]any{
		"query": "some search text",
		"nested": map[string]any{
			"items": []any{"alpha", "beta", "gamma"},
			"meta":  map[string]any{"note": "plain text without secrets"},
		},
		"count": 3,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.sanitizeFields(fields)
	}
}

func BenchmarkRedactURLs_PlainText(b *testing.B) {
	text := "plain log text without any links, repeated several times over for length padding"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		redactURLs(text)
	}
}

func benchHostWithSource(b *testing.B) (*Host, func()) {
	b.Helper()
	fixture := startRegistry(b, pluginSource, nil)
	h := newTestHost(b)
	installFixture(b, h, fixture)
	return h, fixture.server.Close
}

func BenchmarkHostCallSource_NoOp(b *testing.B) {
	h, cleanup := benchHostWithSource(b)
	defer cleanup()
	ctx := context.Background()
	var out struct {
		Value int `json:"value"`
	}
	params := map[string]any{"value": 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := h.CallSource(ctx, "fixture", "ping", params, &out); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRuntimeInstanceLocked_ExistingSource(b *testing.B) {
	h, cleanup := benchHostWithSource(b)
	defer cleanup()
	ctx := context.Background()
	if _, err := h.runtimeInstanceLocked(ctx, "fixture"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		inst, err := h.runtimeInstanceLocked(ctx, "fixture")
		if err != nil {
			b.Fatal(err)
		}
		_ = inst
	}
}
