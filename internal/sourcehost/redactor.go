package sourcehost

import (
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type sourceRedactor struct {
	mu       sync.Mutex
	secrets  map[string]bool
	replacer atomic.Pointer[strings.Replacer]
	window   time.Time
	count    int
	warned   bool
}

func newSourceRedactor() *sourceRedactor {
	return &sourceRedactor{secrets: map[string]bool{}, window: time.Now()}
}

func (r *sourceRedactor) remember(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for _, value := range values {
		if len([]rune(value)) >= 4 && len(r.secrets) < 1024 {
			if !r.secrets[value] {
				r.secrets[value] = true
				changed = true
			}
		}
	}
	if changed {
		r.replacer.Store(nil)
	}
}

func (r *sourceRedactor) currentReplacer() *strings.Replacer {
	if replacer := r.replacer.Load(); replacer != nil {
		return replacer
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if replacer := r.replacer.Load(); replacer != nil {
		return replacer
	}
	secrets := make([]string, 0, len(r.secrets))
	for secret := range r.secrets {
		secrets = append(secrets, secret)
	}
	sort.Slice(secrets, func(i, j int) bool {
		if len(secrets[i]) != len(secrets[j]) {
			return len(secrets[i]) > len(secrets[j])
		}
		return secrets[i] < secrets[j]
	})
	pairs := make([]string, 0, len(secrets)*2)
	for _, secret := range secrets {
		pairs = append(pairs, secret, "[redacted]")
	}
	replacer := strings.NewReplacer(pairs...)
	r.replacer.Store(replacer)
	return replacer
}

func collectStrings(value any, out map[string]bool) {
	switch typed := value.(type) {
	case string:
		if typed != "" {
			out[typed] = true
		}
	case []any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case map[string]any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	}
}

func (r *sourceRedactor) rememberCredentials(value any) {
	object, ok := value.(map[string]any)
	if !ok {
		return
	}
	credentials, ok := object["credentials"]
	if !ok {
		return
	}
	secrets := map[string]bool{}
	collectStrings(credentials, secrets)
	list := make([]string, 0, len(secrets))
	for secret := range secrets {
		list = append(list, secret)
	}
	r.remember(list...)
}

func truncateLogText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func redactURLs(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	var output strings.Builder
	rest := text
	for {
		httpIndex := strings.Index(rest, "http://")
		httpsIndex := strings.Index(rest, "https://")
		start := -1
		switch {
		case httpsIndex >= 0 && (httpIndex < 0 || httpsIndex < httpIndex):
			start = httpsIndex
		case httpIndex >= 0:
			start = httpIndex
		}
		if start < 0 {
			output.WriteString(rest)
			break
		}
		end := len(rest)
		for index, char := range rest[start:] {
			if char <= ' ' || strings.ContainsRune("\"'<>`", char) {
				end = start + index
				break
			}
		}
		link := rest[start:end]
		output.WriteString(rest[:start])
		if cut := strings.IndexAny(link, "?#"); cut >= 0 {
			output.WriteString(link[:cut])
			output.WriteString("?[redacted]")
		} else {
			output.WriteString(link)
		}
		rest = rest[end:]
	}
	return output.String()
}

var sensitiveFieldParts = []string{"authorization", "cookie", "credential", "csrf", "key", "pass", "secret", "session", "sign", "token"}

func asciiLowercased(name string) string {
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			return strings.ToLower(name)
		}
		if c := name[i]; c >= 'A' && c <= 'Z' {
			lower := []byte(name)
			for j := i; j < len(lower); j++ {
				if c := lower[j]; c >= 'A' && c <= 'Z' {
					lower[j] = c + ('a' - 'A')
				}
			}
			return string(lower)
		}
	}
	return name
}

func sensitiveFieldName(name string) bool {
	lower := asciiLowercased(name)
	for _, part := range sensitiveFieldParts {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

func (r *sourceRedactor) redactString(value string) string {
	return redactURLs(r.currentReplacer().Replace(value))
}

func (r *sourceRedactor) sanitizeFields(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveFieldName(key) {
				out[key] = "[redacted]"
			} else {
				out[key] = r.sanitizeFields(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = r.sanitizeFields(item)
		}
		return out
	case string:
		return r.redactString(typed)
	default:
		return value
	}
}

func (r *sourceRedactor) allow() (bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if now.Sub(r.window) >= time.Minute {
		r.window, r.count, r.warned = now, 0, false
	}
	if r.count < 100 {
		r.count++
		return true, false
	}
	if !r.warned {
		r.warned = true
		return true, true
	}
	return false, false
}

func (r *sourceRedactor) record(sourceID, level, message string, fields any) {
	allowed, warning := r.allow()
	if !allowed {
		return
	}
	if warning {
		message = "Source log rate limit reached; later records in this minute are dropped."
		fields = nil
	}
	message = truncateLogText(r.redactString(message), 1024)
	fieldText := "{}"
	if fields != nil {
		if data, err := json.Marshal(r.sanitizeFields(fields)); err == nil {
			fieldText = truncateLogText(string(data), 4096)
		}
	}
	log.Printf("openkara::streaming_source source=%s level=%s message=%q fields=%s", sourceID, level, message, fieldText)
}
