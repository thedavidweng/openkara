package phone

import (
	"context"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
)

type lyricsStub struct{ lines []model.LyricLine }

func (l lyricsStub) Lyrics(context.Context, string, *uint64) (model.LyricsDocument, error) {
	return model.LyricsDocument{SongID: "song1", Lines: l.lines}, nil
}
func (lyricsStub) SetOffset(context.Context, string, int64) error { return nil }
func (lyricsStub) Version() uint64                                { return 1 }

type romanizerStub struct{ release chan struct{} }

func (r romanizerStub) RomanizeLines(lines []string, _ string) ([]string, error) {
	<-r.release
	out := make([]string, len(lines))
	for i := range lines {
		out[i] = "generated"
	}
	return out, nil
}

func TestPhonesGetGeneratedPronunciation(t *testing.T) {
	stored := []model.LyricLine{{Text: "你好"}, {Text: "世界", Roman: ptr("shì jiè")}, {Text: "hello"}}
	engine := romanizerStub{release: make(chan struct{})}
	backend := NewBackend(&browseLibraryStub{}, nil, lyricsStub{stored}, nil, engine)
	cache := &derivedLyricsCache{}
	romans := func() [3]string {
		lines := cache.get(context.Background(), backend, "song1").Lines
		return [3]string{lines[0].Roman, lines[1].Roman, lines[2].Roman}
	}
	if got := romans(); got != [3]string{"", "shì jiè", ""} {
		t.Fatalf("before generation = %q", got)
	}
	close(engine.release)
	waitForCondition(t, 2*time.Second, "generated pronunciation", func() bool {
		return romans() == [3]string{"generated", "shì jiè", ""}
	})
	if stored[0].Roman != nil {
		t.Fatal("generated pronunciation leaked into the shared lyrics")
	}
}

func TestPhoneMicrophoneChangesReachTheDesktop(t *testing.T) {
	mic := audio.NewMicMonitor()
	defer mic.Close()
	var got model.MicrophoneState
	mic.SetStateHook(func(state model.MicrophoneState) { got = state })
	backend := NewBackend(nil, nil, nil, mic, nil)
	if err := backend.SetMicrophoneLevels(context.Background(), 2.5, 0.6); err != nil {
		t.Fatal(err)
	}
	if got.Gain != 2.5 || got.Reverb != 0.6 {
		t.Fatalf("desktop got gain %v, reverb %v", got.Gain, got.Reverb)
	}
}
