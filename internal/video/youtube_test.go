package video

import (
	"strings"
	"testing"
)

func TestNormalizeWatchURLAcceptsPublicVideoForms(t *testing.T) {
	for _, raw := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&list=PL123",
		"https://m.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ?t=12",
	} {
		got, err := NormalizeWatchURL(raw)
		if err != nil {
			t.Fatalf("%s rejected: %v", raw, err)
		}
		if got != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
			t.Fatalf("%s normalized to %q", raw, got)
		}
	}
}

func TestNormalizeWatchURLRejectsNonWatchAndUnsafeURLs(t *testing.T) {
	for _, raw := range []string{
		"", "not a url",
		"http://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://evil-youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/",
		"https://www.youtube.com/watch",
		"https://www.youtube.com/watch?v=",
		"https://www.youtube.com/watch?v=bad+id",
		"https://www.youtube.com/embed/dQw4w9WgXcQ",
		"https://www.youtube.com/playlist?list=PL123",
		"https://youtu.be/",
		"https://www.youtube.com/youtubei/v1/player?prettyPrint=false",
		"https://www.youtube.com/player?video=dQw4w9WgXcQ",
	} {
		if got, err := NormalizeWatchURL(raw); err == nil {
			t.Fatalf("%s accepted as %q", raw, got)
		}
	}
}

func TestWatchURLForQueueID(t *testing.T) {
	got, err := WatchURLForQueueID("yt:dQw4w9WgXcQ")
	if err != nil || got != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("watch URL = %q, %v", got, err)
	}
	if _, err := WatchURLForQueueID("yt:bad id"); err == nil {
		t.Fatal("invalid queue video id accepted")
	}
	if _, err := WatchURLForQueueID("dQw4w9WgXcQ"); err == nil {
		t.Fatal("queue id without yt prefix accepted")
	}
}

func TestWatchScriptsMatchPublicWatchTransport(t *testing.T) {
	play := youtubeWatchScript(watchActionPlay, "", 0, 0)
	if !strings.Contains(play, "#movie_player video") || strings.Contains(play, "/player") {
		t.Fatalf("play script uses the wrong player surface: %s", play)
	}
	seek := youtubeWatchScript(watchActionSeek, "", 1500, 0)
	if !strings.Contains(seek, "video.currentTime = 1.5") {
		t.Fatalf("seek script does not seek in seconds: %s", seek)
	}
	volume := youtubeWatchScript(watchActionVolume, "", 0, 1.4)
	if !strings.Contains(volume, "video.volume = 1") || !strings.Contains(volume, "setVolume(100)") {
		t.Fatalf("volume script does not clamp to one: %s", volume)
	}
	muted := youtubeWatchScript(watchActionVolume, "", 0, -1)
	if !strings.Contains(muted, "video.muted = true") {
		t.Fatalf("zero volume does not mute: %s", muted)
	}
	navigate, err := navigateScript("https://youtu.be/dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(navigate, "https://www.youtube.com/watch?v=dQw4w9WgXcQ") || strings.Contains(navigate, "/player") {
		t.Fatalf("navigate script does not use a canonical watch URL: %s", navigate)
	}
	if _, err := navigateScript("https://example.com/watch?v=dQw4w9WgXcQ"); err == nil {
		t.Fatal("foreign navigate URL accepted")
	}
}

func TestDecodeWatchMediaState(t *testing.T) {
	state := decodeWatchMediaState(`{"ended":true,"paused":false,"current_time_ms":1234,"duration_ms":5678}`)
	if !state.Ended || state.Paused || state.CurrentTimeMS != 1234 || state.DurationMS == nil || *state.DurationMS != 5678 {
		t.Fatalf("decoded state = %+v", state)
	}
	if state := decodeWatchMediaState(`not json`); !state.Paused || state.Ended || state.CurrentTimeMS != 0 || state.DurationMS != nil {
		t.Fatalf("malformed state is not the safe idle state: %+v", state)
	}
}
