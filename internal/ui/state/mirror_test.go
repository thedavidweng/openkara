package state

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestMirrorStoreKeepsProvidedLyrics(t *testing.T) {
	store := NewMirrorStore()
	songID := "song"
	doc := &model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{{TimeMS: 0, Text: "line"}}}
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, TransportGeneration: 1, State: model.PlaybackPlaying})
	store.Lyrics.Set(doc)
	store.PlaybackPositionMS.Set(10)
	if store.Lyrics.Peek() != doc {
		t.Fatal("mirror store cleared the provided lyrics")
	}
	if store.PlaybackPositionMS.Peek() != 10 {
		t.Fatalf("position=%d, want 10", store.PlaybackPositionMS.Peek())
	}
}
