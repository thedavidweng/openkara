package model

import (
	"net/url"
	"strings"
)

const streamingQueuePrefix = "stream:"

// StreamingQueueID is the stable playback identity of a streaming track that
// has no library song. The remote ID is escaped because source track IDs are
// opaque strings and may contain separators.
func StreamingQueueID(sourceID, remoteTrackID string) string {
	return streamingQueuePrefix + sourceID + ":" + url.PathEscape(remoteTrackID)
}

// ParseStreamingQueueID reverses StreamingQueueID.
func ParseStreamingQueueID(id string) (sourceID, remoteTrackID string, ok bool) {
	rest, found := strings.CutPrefix(id, streamingQueuePrefix)
	if !found {
		return "", "", false
	}
	sourceID, escaped, found := strings.Cut(rest, ":")
	if !found || sourceID == "" || escaped == "" {
		return "", "", false
	}
	remoteTrackID, err := url.PathUnescape(escaped)
	if err != nil || remoteTrackID == "" {
		return "", "", false
	}
	return sourceID, remoteTrackID, true
}
