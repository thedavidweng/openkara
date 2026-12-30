package sourcehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	MaxExtensionBytes    = 16 << 10
	maxIdentityValueLen  = 256
	maxIdentitiesPerItem = 32
)

var (
	reverseDNSKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}(\.[a-z0-9][a-z0-9-]{0,62}){2,}$`)

	standardIdentityKinds = map[string]bool{
		"catalog":  true,
		"library":  true,
		"upload":   true,
		"purchase": true,
		"isrc":     true,
	}

	forbiddenExtensionKeyWords = []string{
		"token",
		"cookie",
		"password",
		"secret",
		"authorization",
		"drm_key",
		"license_url",
		"signed_url",
		"private_key",
	}

	forbiddenExtensionValueFragments = []string{
		"media-user-token",
		"music-user-token",
		"x-apple-music-user-token",
		"x-amz-signature=",
		"x-amz-credential=",
		"authorization:",
		"set-cookie:",
		"-----begin ",
		"openkara-stream://",
	}
)

func ValidReverseDNSKey(key string) bool {
	return len(key) <= 128 && reverseDNSKeyPattern.MatchString(key)
}

func containsControlBytes(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func containsForbiddenSecretText(s string) bool {
	lower := strings.ToLower(s)
	for _, frag := range forbiddenExtensionValueFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func validateExtensionValue(v any, depth int) error {
	if depth > 8 {
		return errors.New("extension nesting exceeds limit")
	}
	switch val := v.(type) {
	case nil, bool, float64:
		return nil
	case string:
		if containsControlBytes(val) || containsForbiddenSecretText(val) {
			return errors.New("extension value contains disallowed control bytes or credentials")
		}
		if strings.Contains(strings.ToLower(val), "https://") || strings.Contains(strings.ToLower(val), "http://") {
			if strings.Contains(val, "?") {
				return errors.New("extension value must not contain signed or parameterized URLs")
			}
		}
		return nil
	case []any:
		for _, item := range val {
			if err := validateExtensionValue(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for k, item := range val {
			lowerKey := strings.ToLower(k)
			for _, forbidden := range forbiddenExtensionKeyWords {
				if strings.Contains(lowerKey, forbidden) {
					return fmt.Errorf("extension key %q must not carry credentials or keys", k)
				}
			}
			if err := validateExtensionValue(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("unsupported extension value")
	}
}

// ValidateExtensions enforces reverse-DNS namespace keys, a 16 KiB total cap,
// valid JSON, and rejects embedded credentials, tokens, keys, or signed URLs.
func ValidateExtensions(ext map[string]json.RawMessage) error {
	if len(ext) == 0 {
		return nil
	}
	totalBytes := 0
	for ns, raw := range ext {
		if !ValidReverseDNSKey(ns) {
			return fmt.Errorf("invalid extension namespace %q", ns)
		}
		if !json.Valid(raw) {
			return fmt.Errorf("invalid JSON in extension %q", ns)
		}
		totalBytes += len(ns) + len(raw)
		if totalBytes > MaxExtensionBytes {
			return fmt.Errorf("extensions exceed %d byte limit", MaxExtensionBytes)
		}
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return fmt.Errorf("invalid JSON in extension %q: %w", ns, err)
		}
		if err := validateExtensionValue(parsed, 0); err != nil {
			return fmt.Errorf("extension %q: %w", ns, err)
		}
	}
	return nil
}

// ValidateTrackIdentities checks structured track identities for bounded size,
// valid kinds, and absence of URLs or credentials.
func ValidateTrackIdentities(identities []model.TrackIdentity) error {
	if len(identities) > maxIdentitiesPerItem {
		return fmt.Errorf("too many track identities (%d > %d)", len(identities), maxIdentitiesPerItem)
	}
	for _, id := range identities {
		if !standardIdentityKinds[id.Kind] && !ValidReverseDNSKey(id.Kind) {
			return fmt.Errorf("invalid track identity kind %q", id.Kind)
		}
		if id.Value == "" || len(id.Value) > maxIdentityValueLen || containsControlBytes(id.Value) {
			return errors.New("invalid track identity value")
		}
		lower := strings.ToLower(id.Value)
		if strings.Contains(lower, "://") || containsForbiddenSecretText(id.Value) {
			return errors.New("track identity must not contain URLs or credentials")
		}
		if id.Storefront != nil && (len(*id.Storefront) > 32 || containsControlBytes(*id.Storefront)) {
			return errors.New("invalid track identity storefront")
		}
		if id.AccountID != nil && (len(*id.AccountID) > 128 || containsControlBytes(*id.AccountID)) {
			return errors.New("invalid track identity account_id")
		}
	}
	return nil
}
