package model

import "testing"

func TestStreamingQueueIDRoundTripEscapesRemoteID(t *testing.T) {
	id := StreamingQueueID("alpha", "same:/id%雪")
	if id != "stream:alpha:same%3A%2Fid%25%E9%9B%AA" {
		t.Fatalf("streaming queue id = %q", id)
	}
	sourceID, remoteID, ok := ParseStreamingQueueID(id)
	if !ok || sourceID != "alpha" || remoteID != "same:/id%雪" {
		t.Fatalf("round trip = %q, %q, %v", sourceID, remoteID, ok)
	}
	for _, invalid := range []string{"library-song", "stream:alpha:%ZZ", "stream:Alpha:42", "stream::42"} {
		if _, _, ok := ParseStreamingQueueID(invalid); ok {
			t.Fatalf("%q parsed as a stream queue id", invalid)
		}
	}
}
