package windows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/model"
)

type conflictSource struct{ mediaURL string }

func (s conflictSource) CallSource(_ context.Context, _, method string, params any, out any) error {
	var payload any
	switch method {
	case "tracks.get":
		payload = map[string]any{"items": []map[string]any{pluginTrack("1", "First", "A"), pluginTrack("2", "Second", "B")}}
	case "media.resolve":
		id := params.(map[string]any)["track_id"]
		payload = map[string]any{"kind": "media", "media": map[string]any{"url": fmt.Sprintf("%s/%v", s.mediaURL, id), "file_extension": "bin"}}
	default:
		return fmt.Errorf("unexpected method %s", method)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

type hashingLibrary struct{ countingTrackLibrary }

func (l *hashingLibrary) ImportSongs(_ context.Context, paths []string, _ model.ImportSongsOptions) (model.ImportSongsResult, error) {
	var result model.ImportSongsResult
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return result, err
		}
		sum := sha256.Sum256(data)
		result.Imported = append(result.Imported, model.Song{Hash: hex.EncodeToString(sum[:])})
		result.ImportedPaths = append(result.ImportedPaths, path)
	}
	l.mu.Lock()
	l.songs = append(l.songs, result.Imported...)
	l.mu.Unlock()
	return result, nil
}

func TestImportConflictsAreAnsweredOneAfterAnother(t *testing.T) {
	var version atomic.Value
	version.Store("old")
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(version.Load().(string) + r.URL.Path))
	}))
	defer media.Close()
	service, err := catalog.New(catalog.Options{DataRoot: t.TempDir(), Source: conflictSource{media.URL}, Library: &hashingLibrary{}, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	ctx, ids := context.Background(), []string{"1", "2"}
	if _, err := service.ImportTracks(ctx, "source", ids); err != nil {
		t.Fatal(err)
	}
	version.Store("new")
	progress, err := service.ImportTracks(ctx, "source", ids)
	if err != nil || progress.Status != model.StreamingImportAwaitingDecision {
		t.Fatalf("re-import did not pause: %+v err=%v", progress, err)
	}

	store, poster := newTestStore(&app.Services{Catalog: service})
	tester := ui.NewTester(func() { StreamingImportBar(store) }, 800, 600)
	defer tester.Close()
	applyImportProgress(store, progress)
	answer := func(title string) {
		t.Helper()
		waitForTestCondition(t, "conflict for "+title+" was not shown", func() bool {
			poster.drain()
			tester.Advance(300 * time.Millisecond)
			return tester.HasText(title + " — " + map[string]string{"First": "A", "Second": "B"}[title] + " · bin")
		})
		if err := tester.Click("Replace existing"); err != nil {
			t.Fatalf("answer %s: %v; texts %q", title, err, tester.Texts())
		}
	}
	answer("First")
	answer("Second")
	waitForTestCondition(t, "import did not finish", func() bool {
		poster.drain()
		tester.Frame()
		state := store.StreamingImport.Peek()
		return !state.Active && len(state.Result.ImportedSongIDs) == 2
	})
	if toasts := store.Toasts.Peek(); len(toasts) != 0 {
		t.Fatalf("answering conflicts reported errors: %+v", toasts)
	}
}
