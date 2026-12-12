package catalog

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func playableTrack(source, id, title string, duration uint64) model.StreamingTrack {
	return model.StreamingTrack{SourceID: source, RemoteTrackID: id, Title: title, Artist: "Jay Chou", DurationMS: &duration}
}

func playableIDs(tracks []model.StreamingTrack) []string {
	out := make([]string, len(tracks))
	for i, track := range tracks {
		out[i] = track.RemoteTrackID
	}
	return out
}

func TestRankPlayableCandidatesMatchesTauriOrdering(t *testing.T) {
	original := playableTrack("a", "original", "Sunny Day", 180000)
	similar := playableTrack("b", "similar", "Sunny Days", 180000)
	far := playableTrack("b", "far", "Sunny Day", 182000)
	near := playableTrack("b", "near", "Sunny Day", 180500)
	live := playableTrack("b", "live", "Sunny Day (Live)", 180000)
	unrelated := playableTrack("b", "unrelated", "Rainy Night", 180000)
	got := rankPlayableCandidates(original, []model.StreamingTrack{similar, far, live, unrelated, near})
	want := []string{"near", "far", "similar", "live"}
	if len(got) != len(want) {
		t.Fatalf("ranked ids %v, want %v", playableIDs(got), want)
	}
	for i := range want {
		if got[i].RemoteTrackID != want[i] {
			t.Fatalf("ranked ids %v, want %v", playableIDs(got), want)
		}
	}
}

func TestRankPlayableCandidatesHonorsISRCAndDurationCutoff(t *testing.T) {
	original := playableTrack("a", "original", "Sunny Day", 180000)
	isrc := "TWA010000001"
	original.ISRC = &isrc
	isrcMatch := playableTrack("b", "isrc", "晴天", 200000)
	isrcMatch.ISRC = &isrc
	exact := playableTrack("b", "exact", "Sunny Day", 180000)
	outside := playableTrack("b", "outside", "Sunny Day", 183001)
	unknown := playableTrack("b", "unknown", "Sunny Day", 180000)
	unknown.DurationMS = nil
	got := rankPlayableCandidates(original, []model.StreamingTrack{exact, outside, unknown, isrcMatch})
	want := []string{"isrc", "exact", "unknown"}
	if len(got) != len(want) {
		t.Fatalf("ranked ids %v, want %v", playableIDs(got), want)
	}
	for i := range want {
		if got[i].RemoteTrackID != want[i] {
			t.Fatalf("ranked ids %v, want %v", playableIDs(got), want)
		}
	}
}

func TestFindPlayableMatchesSearchesOtherSourcesAndRanks(t *testing.T) {
	duration := uint64(180000)
	nearDuration := uint64(180500)
	source := &fakeSource{handlers: map[string]func(any) (any, error){}}
	source.handlers["search"] = func(params any) (any, error) {
		return map[string]any{"items": []map[string]any{{"id": "original", "title": "Sunny Day", "artists": []string{"Jay Chou"}, "duration_ms": duration}}, "next_cursor": nil}, nil
	}
	manifest := func(id string) *model.SourceManifest {
		return &model.SourceManifest{SourceID: id, Capabilities: []string{"search", "import"}}
	}
	host := fakeHost{sources: []model.StreamingSource{
		{SourceID: "broken", Enabled: true, Running: true, State: model.SourceReady, Manifest: manifest("broken")},
		{SourceID: "other", Enabled: true, Running: true, State: model.SourceReady, Manifest: manifest("other")},
	}}
	appData := t.TempDir()
	cfg, err := config.Open(appData)
	if err != nil {
		t.Fatal(err)
	}
	libraryRoot := t.TempDir()
	db, err := cache.Open(filepath.Join(libraryRoot, cache.LibraryDatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{ID: "library", Kind: model.LibraryKindLocal, RootPath: libraryRoot}}
		c.ActiveLibraryID = &c.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}
	service, err := New(Options{DataRoot: t.TempDir(), Source: source, Host: host, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := service.Search(context.Background(), "broken", "Sunny Day", nil); err != nil {
		t.Fatal(err)
	}
	source.handlers["search"] = func(params any) (any, error) {
		return map[string]any{"items": []map[string]any{
			{"id": "far", "title": "Sunny Day", "artists": []string{"Jay Chou"}, "duration_ms": uint64(182000)},
			{"id": "near", "title": "Sunny Day", "artists": []string{"Jay Chou"}, "duration_ms": nearDuration},
		}, "next_cursor": nil}, nil
	}
	matches, err := service.FindPlayableMatches(context.Background(), "broken", "original")
	if err != nil {
		t.Fatal(err)
	}
	if matches.Remembered != nil || len(matches.Candidates) != 2 || matches.Candidates[0].RemoteTrackID != "near" || matches.Candidates[1].RemoteTrackID != "far" {
		t.Fatalf("matches = %+v", matches)
	}
	if err := service.RememberPlayableMatch(context.Background(), "broken", "original", "broken", "near"); err == nil {
		t.Fatal("same-source playable match was accepted")
	}
	if err := service.RememberPlayableMatch(context.Background(), "broken", "original", "other", "near"); err != nil {
		t.Fatal(err)
	}
	remembered, err := service.FindPlayableMatches(context.Background(), "broken", "original")
	if err != nil {
		t.Fatal(err)
	}
	if remembered.Remembered == nil || remembered.Remembered.SourceID != "other" || remembered.Remembered.RemoteTrackID != "near" || len(remembered.Candidates) != 0 {
		t.Fatalf("remembered match = %+v", remembered)
	}
}

func TestTrackMetadataCacheEvictsOldestAtTauriCapacity(t *testing.T) {
	service, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{handlers: map[string]func(any) (any, error){}}})
	if err != nil {
		t.Fatal(err)
	}
	tracks := make([]model.StreamingTrack, 0, trackMetadataCapacity+1)
	for i := 0; i <= trackMetadataCapacity; i++ {
		id := string(rune(i))
		tracks = append(tracks, model.StreamingTrack{SourceID: "source", RemoteTrackID: id, Title: id})
	}
	service.cacheTrackMetadata("source", tracks)
	service.mu.Lock()
	first, firstOK := service.trackCache[key("source", string(rune(0)))]
	last, lastOK := service.trackCache[key("source", string(rune(trackMetadataCapacity)))]
	service.mu.Unlock()
	if firstOK || !lastOK || last.RemoteTrackID != string(rune(trackMetadataCapacity)) || len(service.trackCache) != trackMetadataCapacity {
		t.Fatalf("cache size=%d first=%+v/%v last=%+v/%v", len(service.trackCache), first, firstOK, last, lastOK)
	}
}
