package catalog

import (
	"context"
	"fmt"
	"testing"
)

func TestImportAsksOnlyForUnknownTracksInBoundedBatches(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	source.handlers["search"] = func(any) (any, error) {
		return map[string]any{"items": []map[string]any{{"id": "0", "title": "Listed", "artists": []string{"Artist"}}}}, nil
	}
	if _, err := service.Search(ctx, "fixture", "listed", nil); err != nil {
		t.Fatal(err)
	}
	var batches []int
	source.handlers["tracks.get"] = func(params any) (any, error) {
		ids := params.(map[string]any)["track_ids"].([]string)
		batches = append(batches, len(ids))
		items := make([]map[string]any, len(ids))
		for i, id := range ids {
			items[i] = map[string]any{"id": id, "title": "Song " + id, "artists": []string{"Artist"}}
		}
		return map[string]any{"items": items, "missing_ids": []string{}}, nil
	}
	ids := make([]string, 251)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	tracks, err := service.importTracksDetails(ctx, "fixture", ids)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(batches) != "[100 100 50]" {
		t.Fatalf("tracks.get batches = %v", batches)
	}
	if len(tracks) != len(ids) || tracks[0].Title != "Listed" || tracks[250].RemoteTrackID != "250" {
		t.Fatalf("tracks out of order: %d, first %+v", len(tracks), tracks[0])
	}
}
