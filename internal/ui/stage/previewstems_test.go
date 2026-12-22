package stage

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestStemMixerControlsMultitrackPreview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stem.wav")
	writeStageTestWAV(t, path)
	stem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	size := uint32(len(stem))
	container := []byte{0x01, 0xce, 0xd7, 3}
	for id := byte(1); id <= 3; id++ {
		container = binary.BigEndian.AppendUint32(append(container, id), size)
	}
	for id := byte(1); id <= 3; id++ {
		container = binary.BigEndian.AppendUint32(append(container, id), size)
		container = append(binary.BigEndian.AppendUint32(container, 0), stem...)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(container) }))
	defer server.Close()
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{}, audio.WithPlayerFactory(factory), audio.WithStreamingMediaClientProvider(audio.StreamingMediaClientProviderFunc(func(string) (*http.Client, error) { return server.Client(), nil })))
	defer engine.Close()
	singer := "Freddie"
	if err := engine.PlayStream(context.Background(), model.StreamingPreview{SourceID: "source", RemoteTrackID: "track", Title: "Duet", DurationMs: 12000, Multitrack: &model.ResolvedMultitrack{
		Container: model.PreviewContainer{Format: "kit_mux_v1", URL: server.URL},
		Stems: []model.PreviewStemSpec{
			{ID: "accompaniment", EntryID: 1, Role: model.PreviewStemRoleAccompaniment, FileExtension: "wav", SizeBytes: uint64(size)},
			{ID: "lead_vocal_0", EntryID: 2, Role: model.PreviewStemRoleLeadVocal, Label: &singer, FileExtension: "wav", SizeBytes: uint64(size)},
			{ID: "backing_vocal", EntryID: 3, Role: model.PreviewStemRoleBackingVocal, FileExtension: "wav", SizeBytes: uint64(size)},
		},
	}}); err != nil {
		t.Fatal(err)
	}
	store, poster := newStageTestStore(&app.Services{Audio: engine})
	snapshot, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	store.ApplyPlaybackSnapshot(snapshot)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Spacer()
			PlaybackBar(store)
		})
	}, 1100, 480)
	defer tt.Close()
	if err := tt.Click("Vocals & Accompaniment"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	level := func(id string) func() bool {
		return func() bool { return previewStemLevel(store.Playback.Peek(), id) <= 0.001 }
	}
	if err := tt.Click("Mute Lead vocal (Freddie)"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, level("lead_vocal_0"))
	if level("accompaniment")() || level("backing_vocal")() {
		t.Fatal("muting the lead vocal changed another stem")
	}
	tt.Frame()
	if err := tt.Click("Unmute Lead vocal (Freddie)"); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, poster, func() bool { return previewStemLevel(store.Playback.Peek(), "lead_vocal_0") == 1 })

	slider, ok := tt.AccessByRole(ui.RoleSlider, "Backing vocals")
	if !ok {
		t.Fatal("backing vocal slider missing")
	}
	b := slider.Bounds
	target := ui.Point{X: b.X + b.W/4, Y: b.Y + b.H/2}
	tt.ClickAt(target)
	waitForCondition(t, poster, func() bool { return previewStemLevel(store.Playback.Peek(), "backing_vocal") < 0.4 })
}
