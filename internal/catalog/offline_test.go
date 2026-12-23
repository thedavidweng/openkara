package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

type offlineSource struct {
	media   string
	down    atomic.Bool
	calls   atomic.Int32
	reports chan string
}

func (o *offlineSource) CallSource(_ context.Context, _, method string, params, out any) error {
	o.calls.Add(1)
	if o.down.Load() {
		return errors.New("network")
	}
	raw, _ := json.Marshal(params)
	var p struct {
		TrackID  string   `json:"track_id"`
		TrackIDs []string `json:"track_ids"`
		Purpose  string
		Cursor   *string
		Plays    []struct {
			TrackID  string    `json:"track_id"`
			PlayedAt time.Time `json:"played_at"`
		}
	}
	_ = json.Unmarshal(raw, &p)
	track := func(id string) string {
		return fmt.Sprintf(`{"id":%q,"title":"Song %s","artists":["Artist"],"artwork":{"url":"%s/cover.png"}}`, id, id, o.media)
	}
	var answer string
	switch method {
	case "tracks.get":
		answer = `{"items":[` + track(p.TrackIDs[0]) + `]}`
	case "liked_tracks":
		answer = `{"items":[` + track("1") + `],"next_cursor":"more"}`
		if p.Cursor != nil {
			answer = `{"items":[` + track("2") + `]}`
		}
	case "media.resolve":
		if p.Purpose != "offline" {
			return errors.New("asked for a stream")
		}
		if p.TrackID == "refused" {
			answer = `{"kind":"refusal","refusal":{"reason":"unavailable","message":"no"}}`
			break
		}
		answer = `{"kind":"multitrack","report_after_ms":3000,"container":{"format":"kit_mux_v1","url":"` + o.media + `/song.kit","duration_ms":60000},"stems":[{"id":"a","entry_id":2,"role":"accompaniment","file_extension":"ogg","size_bytes":3}]}`
	case "lyrics.get":
		answer = `{"lyrics":{"format":"lrc","text":"[00:01.00]secret words"}}`
	case "plays.report":
		for _, play := range p.Plays {
			if time.Since(play.PlayedAt).Abs() > time.Minute {
				return errors.New("wrong time")
			}
			o.reports <- play.TrackID
		}
		answer = `{}`
	default:
		return errors.New("unexpected method " + method)
	}
	return json.Unmarshal([]byte(answer), out)
}

type offlineFixture struct {
	t       *testing.T
	source  *offlineSource
	secrets credentials.Store
	root    string
	idle    chan model.OfflineStatus
	failed  chan struct{}
}

var offlineContainer = []byte("container bytes")

func newOfflineFixture(t *testing.T) *offlineFixture {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(offlineContainer) }))
	t.Cleanup(media.Close)
	return &offlineFixture{t: t, source: &offlineSource{media: media.URL, reports: make(chan string, 9)}, secrets: credentials.NewMemoryStore(), root: t.TempDir(), idle: make(chan model.OfflineStatus, 99), failed: make(chan struct{}, 9)}
}

// start opens the service as a new launch of the app does.
func (f *offlineFixture) start() *Service {
	service, err := New(Options{DataRoot: f.root, Source: f.source, Credentials: f.secrets, AllowLoopbackHTTP: true})
	if err != nil {
		f.t.Fatal(err)
	}
	busy := false
	service.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
		if busy && status.Total == 0 {
			f.idle <- status
		}
		busy = status.Total != 0
	}, OfflineFailed: func() { f.failed <- struct{}{} }})
	return service
}

func receive[T any](t *testing.T, from chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("nothing happened")
		panic("unreachable")
	}
}

func offlineSession(account string, limit int, until time.Time) model.StreamingSession {
	return model.StreamingSession{SourceID: "songs", SignedIn: true, AccountID: account, Offline: &model.OfflineRights{Limit: limit, ValidUntil: &until}}
}

func (f *offlineFixture) download(service *Service, ids ...string) model.OfflineStatus {
	f.t.Helper()
	if left, err := service.DownloadOffline("songs", ids); err != nil || left != 0 {
		f.t.Fatalf("download: %d left, %v", left, err)
	}
	return receive(f.t, f.idle)
}

func playable(service *Service, id string) bool {
	preview, err := service.Preview(context.Background(), "songs", id)
	return err == nil && preview.Multitrack != nil && bytes.Equal(preview.Multitrack.Local, offlineContainer)
}

func TestDownloadedSongPlaysWithoutTheService(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))
	if status := f.download(service, "1"); status.Downloaded != 1 || status.Songs["1"] != model.OfflineSongDownloaded {
		t.Fatalf("status: %+v", status)
	}

	f.source.down.Store(true)
	service = f.start()
	if !playable(service, "1") || playable(service, "2") {
		t.Fatal("only the downloaded song should play")
	}
	if lyrics, err := service.Lyrics(context.Background(), "songs", "1"); err != nil || !strings.Contains(lyrics, "secret words") {
		t.Fatalf("lyrics: %q %v", lyrics, err)
	}
	tracks, err := service.OfflineTracks("songs", "SONG 1")
	if err != nil || len(tracks) != 1 || len(service.CachedArtwork(*tracks[0].CoverURL)) == 0 {
		t.Fatalf("tracks: %+v %v", tracks, err)
	}
	files, _ := filepath.Glob(filepath.Join(f.root, "offline-songs", offlineName("songs"), "*"))
	for _, file := range files {
		data, _ := os.ReadFile(file)
		if bytes.Contains(data, offlineContainer) || bytes.Contains(data, []byte("secret words")) || bytes.Contains(data, []byte("Song 1")) {
			t.Fatalf("%s is readable", filepath.Base(file))
		}
	}
	if len(files) != 3 {
		t.Fatalf("files: %v", files)
	}
}

func TestDownloadedSongFollowsTheAccount(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	valid := offlineSession("me", 5, time.Now().Add(time.Hour))
	service.ObserveSession(valid)
	f.download(service, "1")

	none := valid
	none.Offline = nil
	for name, session := range map[string]model.StreamingSession{
		"subscription ended":  offlineSession("me", 5, time.Now().Add(-time.Hour)),
		"no offline rights":   none,
		"signed out":          {SourceID: "songs"},
		"session was revoked": {SourceID: "songs", Expired: true},
	} {
		service.ObserveSession(session)
		if playable(service, "1") || playable(f.start(), "1") {
			t.Errorf("%s: the song still plays", name)
		}
		service.ObserveSession(valid)
		if !playable(service, "1") {
			t.Errorf("%s: the song did not come back", name)
		}
	}

	service.ObserveSession(offlineSession("other", 5, time.Now().Add(time.Hour)))
	service.ObserveSession(valid)
	if status, _ := service.OfflineStatus("songs"); status.Downloaded != 0 {
		t.Fatal("another account kept the songs")
	}
	f.download(service, "1")
	service.SourceRemoved("songs")
	if _, err := os.Stat(filepath.Join(f.root, "offline-songs", offlineName("songs"))); !os.IsNotExist(err) {
		t.Fatalf("files of a removed source: %v", err)
	}
	if _, err := f.secrets.Get(offlineCredentialService, "songs"); !errors.Is(err, credentials.ErrNotFound) {
		t.Fatalf("key of a removed source: %v", err)
	}
}

func TestDownloadsStayWithinTheLimit(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	if left, _ := service.DownloadOffline("songs", []string{"1"}); left != 1 {
		t.Fatal("downloaded without a session")
	}
	service.ObserveSession(offlineSession("me", 1, time.Now().Add(time.Hour)))
	if left, err := service.DownloadOfflineList(context.Background(), "songs", ""); err != nil || left != 1 {
		t.Fatalf("%d left, %v", left, err)
	}
	receive(t, f.idle)
	if err := service.RemoveOffline("songs", nil); err != nil {
		t.Fatal(err)
	}
	if status := f.download(service, "2"); status.Downloaded != 1 {
		t.Fatalf("status: %+v", status)
	}
}

func TestServiceDecidesOnDownloadsAfterTheSubscriptionEnds(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	service.ObserveSession(offlineSession("me", 5, time.Now().Add(-time.Hour)))
	if status := f.download(service, "refused", "1"); status.Downloaded != 1 {
		t.Fatalf("status: %+v", status)
	}
	receive(t, f.failed)
}

func TestRunOfDownloadsStopsWhenTheServiceFails(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	service.ObserveSession(offlineSession("me", 9, time.Now().Add(time.Hour)))
	if status := f.download(service, "refused", "1"); status.Downloaded != 1 {
		t.Fatalf("status: %+v", status)
	}
	receive(t, f.failed)
	f.source.down.Store(true)
	f.source.calls.Store(0)
	f.download(service, "2", "3", "4", "5", "6")
	receive(t, f.failed)
	if asked := f.source.calls.Load(); asked != offlineMaxFailures {
		t.Fatalf("asked the failing service %d times", asked)
	}
}

func TestPlaysOfDownloadedSongsReachTheService(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	session := offlineSession("me", 5, time.Now().Add(time.Hour))
	service.ObserveSession(session)
	f.download(service, "1")
	songID := model.StreamingQueueID("songs", "1")
	play := func(service *Service, positions ...uint64) {
		for _, ms := range positions {
			service.ObservePlayback(model.PlaybackPositionEvent{MS: ms, Snapshot: model.PlaybackSnapshot{SongID: &songID}})
		}
	}
	play(service, 0, 1000, 2000, 50000, 51000)
	if heard := receive(t, f.source.reports); heard != "1" {
		t.Fatalf("reported %q", heard)
	}
	waiting := func(service *Service) int {
		service.offline.mu.Lock()
		defer service.offline.mu.Unlock()
		return len(service.offline.libraries["songs"].index.Plays)
	}
	for deadline := time.Now().Add(5 * time.Second); waiting(service) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a reported play stayed")
		}
	}

	f.source.down.Store(true)
	service = f.start()
	play(service, 0, 1000, 40000)
	if waiting(service) != 0 {
		t.Fatal("a seek counted as a play")
	}
	play(service, 41000, 42000, 43000, 0, 1000, 2000, 3000)
	// The old launch must be done trying before the next one starts.
	reporting := func() bool {
		service.offline.mu.Lock()
		defer service.offline.mu.Unlock()
		return service.offline.libraries["songs"].reporting
	}
	for deadline := time.Now().Add(5 * time.Second); reporting(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a report never ended")
		}
	}
	if waiting(service) != 2 {
		t.Fatalf("%d plays wait for the service", waiting(service))
	}
	f.source.down.Store(false)
	f.start().ObserveSession(session)
	for range 2 {
		receive(t, f.source.reports)
	}
	select {
	case <-f.source.reports:
		t.Fatal("a play was reported twice")
	case <-time.After(50 * time.Millisecond):
	}
}
