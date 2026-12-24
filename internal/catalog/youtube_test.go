package catalog

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestParseYouTubeURLs(t *testing.T) {
	watch, err := ParseYouTubeURL("https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	if err != nil || watch.VideoID != "dQw4w9WgXcQ" {
		t.Fatalf("bad watch %+v %v", watch, err)
	}
	watch, err = ParseYouTubeURL("https://youtu.be/dQw4w9WgXcQ")
	if err != nil || watch.VideoID != "dQw4w9WgXcQ" {
		t.Fatalf("bad short %+v %v", watch, err)
	}
	for _, rawurl := range []string{"https://www.youtube.com/shorts/dQw4w9WgXcQ", "https://www.youtube.com/live/dQw4w9WgXcQ"} {
		watch, err = ParseYouTubeURL(rawurl)
		if err != nil || watch.VideoID != "dQw4w9WgXcQ" {
			t.Fatalf("bad %s %+v %v", rawurl, watch, err)
		}
	}
	playlist, err := ParseYouTubeURL("https://music.youtube.com/playlist?list=PLabc")
	if err != nil || playlist.PlaylistID != "PLabc" {
		t.Fatalf("bad playlist %+v %v", playlist, err)
	}
	for _, rawurl := range []string{"https://example.com/watch?v=x", "https://www.youtube.com/embed/x", "not a url"} {
		if _, err := ParseYouTubeURL(rawurl); err == nil {
			t.Fatalf("%s should be invalid", rawurl)
		}
	}
}

func TestResolveYouTubeWatchAndPlaylistWithoutPlayerAPI(t *testing.T) {
	pages := map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ": `<title>Never &amp; Ever - YouTube</title>"ownerChannelName":"Rick"`,
		"https://www.youtube.com/playlist?list=PLabc": `"videoId":"aaaaaaaaaaa" "videoId":"bbbbbbbbbbb"`,
	}
	service, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{handlers: map[string]func(any) (any, error){}}, YouTubeFetch: func(ctx context.Context, rawurl string) (string, error) {
		if strings.Contains(rawurl, "/player") || strings.Contains(rawurl, "/youtubei/") {
			return "", errors.New("player API used")
		}
		page, ok := pages[rawurl]
		if !ok {
			return "", errors.New("missing page")
		}
		return page, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := service.ResolveYouTube(context.Background(), "https://youtu.be/dQw4w9WgXcQ")
	if err != nil || len(watch.Items) != 1 || watch.Items[0].ID != "yt:dQw4w9WgXcQ" || watch.Items[0].Title != "Never & Ever" || watch.Items[0].Channel != "Rick" {
		t.Fatalf("bad watch resolution %+v err=%v", watch, err)
	}
	playlist, err := service.ResolveYouTube(context.Background(), "https://www.youtube.com/playlist?list=PLabc")
	if err != nil || len(playlist.Items) != 2 {
		t.Fatalf("bad playlist resolution %+v err=%v", playlist, err)
	}
	invalid, err := service.ResolveYouTube(context.Background(), "https://example.com/watch?v=x")
	if err != nil || invalid.Unavailable == nil || *invalid.Unavailable != model.VideoInvalidURL {
		t.Fatalf("bad invalid resolution %+v err=%v", invalid, err)
	}
}

func TestYouTubeAgeRestrictionTyped(t *testing.T) {
	service, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{handlers: map[string]func(any) (any, error){}}, YouTubeFetch: func(ctx context.Context, rawurl string) (string, error) {
		return `"status":"LOGIN_REQUIRED" confirm your age`, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := service.ResolveYouTube(context.Background(), "https://www.youtube.com/watch?v=agegatevid1")
	if err != nil || resolution.Unavailable == nil || *resolution.Unavailable != model.VideoAgeRestricted {
		t.Fatalf("bad age resolution %+v err=%v", resolution, err)
	}
}
