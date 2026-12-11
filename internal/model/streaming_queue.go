package model

import (
	"net/url"
	"strings"
)

const streamingQueuePrefix = "stream:"

func streamingURIByteUnescaped(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.!~*'()", rune(b))
}

func escapeStreamingRemoteID(value string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if streamingURIByteUnescaped(b) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String()
}

func validStreamingSourceID(id string) bool {
	if len(id) == 0 || len(id) > 64 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

// StreamingQueueID is the stable playback identity of a streaming track that
// has no library song. The remote ID is escaped because source track IDs are
// opaque strings and may contain separators.
func StreamingQueueID(sourceID, remoteTrackID string) string {
	return streamingQueuePrefix + sourceID + ":" + escapeStreamingRemoteID(remoteTrackID)
}

// ParseStreamingQueueID reverses StreamingQueueID.
func ParseStreamingQueueID(id string) (sourceID, remoteTrackID string, ok bool) {
	rest, found := strings.CutPrefix(id, streamingQueuePrefix)
	if !found {
		return "", "", false
	}
	sourceID, escaped, found := strings.Cut(rest, ":")
	if !found || !validStreamingSourceID(sourceID) || escaped == "" {
		return "", "", false
	}
	remoteTrackID, err := url.PathUnescape(escaped)
	if err != nil || remoteTrackID == "" {
		return "", "", false
	}
	return sourceID, remoteTrackID, true
}
