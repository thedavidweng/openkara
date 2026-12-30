package apple

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Media references are the opaque strings the Apple Music plugin returns in
// native media results. They identify what to play, never how: no tokens, no
// URLs, no account secrets. Account routing comes from the open request.
//
//	v1:catalog:1440857781   a catalog song (salable Adam ID)
//	v1:library:i.abc123     a library song, resolved through its catalog pairing
//	v1:upload:<uuid>        an unencrypted uploaded library song
const refPrefix = "v1:"

var (
	catalogIDPattern = regexp.MustCompile(`^[1-9]\d{0,19}$`)
	libraryIDPattern = regexp.MustCompile(`^i\.[A-Za-z0-9][A-Za-z0-9._-]{0,126}$`)
	uploadIDPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{7,127}$`)
)

type mediaKind string

const (
	kindCatalog mediaKind = "catalog"
	kindLibrary mediaKind = "library"
	kindUpload  mediaKind = "upload"
)

// FormatRef builds the opaque native media reference for one playable item.
func FormatRef(kind, id string) string {
	return refPrefix + kind + ":" + id
}

func parseRef(ref string) (mediaKind, string, error) {
	body, ok := strings.CutPrefix(ref, refPrefix)
	if !ok {
		return "", "", errors.New("apple: media reference is not v1")
	}
	kind, id, found := strings.Cut(body, ":")
	if !found || id == "" {
		return "", "", errors.New("apple: media reference has no id")
	}
	switch mediaKind(kind) {
	case kindCatalog:
		if !catalogIDPattern.MatchString(id) {
			return "", "", fmt.Errorf("apple: invalid catalog id in media reference")
		}
		return kindCatalog, id, nil
	case kindLibrary:
		if !libraryIDPattern.MatchString(id) {
			return "", "", fmt.Errorf("apple: invalid library id in media reference")
		}
		return kindLibrary, id, nil
	case kindUpload:
		if !uploadIDPattern.MatchString(id) {
			return "", "", fmt.Errorf("apple: invalid upload id in media reference")
		}
		return kindUpload, id, nil
	default:
		return "", "", fmt.Errorf("apple: unknown media reference kind %q", kind)
	}
}
