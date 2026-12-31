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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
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
	// A report saves the index after the service has answered, which must not
	// happen while the test removes its folder.
	f.t.Cleanup(func() { waitForReports(f.t, service) })
	return service
}

func waitForReports(t *testing.T, service *Service) {
	t.Helper()
	reporting := func() bool {
		service.offline.mu.Lock()
		defer service.offline.mu.Unlock()
		for _, library := range service.offline.libraries {
			if library.reporting {
				return true
			}
		}
		return false
	}
	for deadline := time.Now().Add(5 * time.Second); reporting(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("a report never ended")
			return
		}
	}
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
	waitForReports(t, service)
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

type slowCredentialsStore struct {
	inner credentials.Store
	delay time.Duration
	onSet func()
	onGet func()
	onDel func()
}

func (s *slowCredentialsStore) Get(service, account string) (string, error) {
	if s.onGet != nil {
		s.onGet()
	}
	time.Sleep(s.delay)
	return s.inner.Get(service, account)
}

func (s *slowCredentialsStore) Set(service, account, secret string) error {
	if s.onSet != nil {
		s.onSet()
	}
	time.Sleep(s.delay)
	return s.inner.Set(service, account, secret)
}

func (s *slowCredentialsStore) Delete(service, account string) error {
	if s.onDel != nil {
		s.onDel()
	}
	time.Sleep(s.delay)
	return s.inner.Delete(service, account)
}

func TestObservePlaybackStaysFastDuringOfflineIO(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 4<<20) // 4 MiB to exercise real AES-GCM sealing/opening
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	t.Cleanup(media.Close)

	baseSecrets := credentials.NewMemoryStore()
	src := &offlineSource{media: media.URL, reports: make(chan string, 16)}
	root := t.TempDir()

	// Seed track "1" quickly so "songs" has a playable downloaded track.
	seedSvc, err := New(Options{DataRoot: root, Source: src, Credentials: baseSecrets, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	idle := make(chan model.OfflineStatus, 16)
	busy := false
	seedSvc.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
		if busy && status.Total == 0 {
			idle <- status
		}
		busy = status.Total != 0
	}})
	session := offlineSession("me", 10, time.Now().Add(time.Hour))
	seedSvc.ObserveSession(session)
	if left, err := seedSvc.DownloadOffline("songs", []string{"1"}); err != nil || left != 0 {
		t.Fatalf("seed download: %d %v", left, err)
	}
	receive(t, idle)
	_ = seedSvc.Close()

	// Now start a fresh service with slow keychain, slow writes, and slow reads.
	keychainInFlight := make(chan struct{}, 4)
	slowCreds := &slowCredentialsStore{
		inner: baseSecrets,
		delay: 60 * time.Millisecond,
		onSet: func() {
			select {
			case keychainInFlight <- struct{}{}:
			default:
			}
		},
	}
	service, err := New(Options{DataRoot: root, Source: src, Credentials: slowCreds, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	idle2 := make(chan model.OfflineStatus, 32)
	idleOther := make(chan model.OfflineStatus, 32)
	var busy2, busyOther atomic.Bool
	service.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
		// Verify OfflineChanged is invoked without holding s.offline.mu.
		if _, err := service.OfflineStatus(status.SourceID); err != nil {
			t.Errorf("OfflineStatus inside OfflineChanged failed: %v", err)
		}
		switch status.SourceID {
		case "songs":
			if busy2.Load() && status.Total == 0 {
				idle2 <- status
			}
			busy2.Store(status.Total != 0)
		case "other":
			if busyOther.Load() && status.Total == 0 {
				idleOther <- status
			}
			busyOther.Store(status.Total != 0)
		}
	}})

	// Open "songs" and "other" sessions before starting contention.
	service.ObserveSession(session)
	otherSession := model.StreamingSession{
		SourceID:  "other",
		SignedIn:  true,
		AccountID: "me",
		Offline:   &model.OfflineRights{Limit: 10},
	}
	service.ObserveSession(otherSession)

	writeInFlight := make(chan struct{}, 8)
	readInFlight := make(chan struct{}, 8)
	service.offline.testWriteFile = func(path string, contents []byte) error {
		if strings.HasSuffix(path, ".song") {
			select {
			case writeInFlight <- struct{}{}:
			default:
			}
			time.Sleep(60 * time.Millisecond)
		}
		return config.WriteFileAtomically(path, contents)
	}
	service.offline.testReadFile = func(path string) ([]byte, error) {
		if strings.HasSuffix(path, ".song") {
			select {
			case readInFlight <- struct{}{}:
			default:
			}
			time.Sleep(60 * time.Millisecond)
		}
		return os.ReadFile(path)
	}

	// Start concurrent slow fetchOffline write on "songs", slow keychain Set on "other",
	// and slow offlineMedia read on "songs".
	if left, err := service.DownloadOffline("songs", []string{"2"}); err != nil || left != 0 {
		t.Fatalf("download songs/2: %d %v", left, err)
	}
	if left, err := service.DownloadOffline("other", []string{"1"}); err != nil || left != 0 {
		t.Fatalf("download other/1: %d %v", left, err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, ok, err := service.offlineMedia("songs", "1"); err != nil || !ok {
			t.Errorf("offlineMedia: ok=%v err=%v", ok, err)
		}
	}()

	// Wait until all three slow I/O paths are actively executing.
	receive(t, writeInFlight)
	receive(t, readInFlight)
	receive(t, keychainInFlight)

	// Run ObservePlayback ticks (including crossing ReportAfterMS=3000ms to trigger
	// async play persistence) while all slow I/O is in flight.
	songID := model.StreamingQueueID("songs", "1")
	const samples = 60
	durations := make([]time.Duration, 0, samples)
	for i := range samples {
		ev := model.PlaybackPositionEvent{
			MS:       uint64(i * 100),
			Snapshot: model.PlaybackSnapshot{SongID: &songID},
		}
		start := time.Now()
		service.ObservePlayback(ev)
		durations = append(durations, time.Since(start))
	}
	slices.Sort(durations)
	p99 := durations[(len(durations)*99)/100]
	if p99 >= time.Millisecond {
		t.Fatalf("ObservePlayback p99 latency = %v, want < 1ms (max=%v)", p99, durations[len(durations)-1])
	}

	wg.Wait()
	receive(t, idle2)
	receive(t, idleOther)
}

func TestWipeAndAccountSwitchDuringFetchOfflineLeavesNoOrphans(t *testing.T) {
	cases := []struct {
		name      string
		blockFile string
		trigger   func(s *Service)
	}{
		{
			name:      "account switch during song write",
			blockFile: ".song",
			trigger: func(s *Service) {
				s.ObserveSession(offlineSession("other", 5, time.Now().Add(time.Hour)))
			},
		},
		{
			name:      "source removed during lyrics write",
			blockFile: ".lyrics",
			trigger: func(s *Service) {
				s.SourceRemoved("songs")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newOfflineFixture(t)
			service := f.start()
			defer service.Close()

			service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))

			enteredWrite := make(chan struct{}, 1)
			releaseWrite := make(chan struct{})
			var once sync.Once
			service.offline.testWriteFile = func(path string, contents []byte) error {
				if strings.HasSuffix(path, tc.blockFile) {
					once.Do(func() {
						enteredWrite <- struct{}{}
						<-releaseWrite
					})
				}
				return config.WriteFileAtomically(path, contents)
			}

			if left, err := service.DownloadOffline("songs", []string{"1"}); err != nil || left != 0 {
				t.Fatalf("DownloadOffline: %d %v", left, err)
			}

			// Wait until fetchOffline is actively writing the target file outside s.offline.mu.
			receive(t, enteredWrite)

			// Trigger wipe / account switch concurrently while file I/O is in flight.
			tc.trigger(service)

			// Let the in-flight write complete and reach fetchOffline's commit phase.
			close(releaseWrite)

			// Wait for the download runner to exit completely.
			isRunning := func() bool {
				service.offline.mu.Lock()
				defer service.offline.mu.Unlock()
				lib := service.offline.libraries["songs"]
				return lib != nil && lib.running
			}
			for deadline := time.Now().Add(5 * time.Second); isRunning(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("download runner never exited")
				}
			}

			status, err := service.OfflineStatus("songs")
			if err != nil {
				t.Fatalf("OfflineStatus: %v", err)
			}
			if status.Downloaded != 0 || len(status.Songs) != 0 {
				t.Fatalf("resurrected songs after %s: %+v", tc.name, status)
			}

			dir := filepath.Join(f.root, "offline-songs", offlineName("songs"))
			files, err := filepath.Glob(filepath.Join(dir, "*"))
			if err != nil {
				t.Fatalf("glob: %v", err)
			}
			if len(files) != 0 {
				t.Fatalf("orphaned files left on disk after %s: %v", tc.name, files)
			}

			// Restarting the service from disk must also see zero songs.
			restarted := f.start()
			defer restarted.Close()
			if status, err := restarted.OfflineStatus("songs"); err != nil || status.Downloaded != 0 {
				t.Fatalf("restarted status after %s: %+v %v", tc.name, status, err)
			}
		})
	}
}

type interceptOfflineSource struct {
	inner *offlineSource
	on    func(ctx context.Context, method string, params any) error
}

func (s *interceptOfflineSource) CallSource(ctx context.Context, sourceID, method string, params, out any) error {
	if s.on != nil {
		if err := s.on(ctx, method, params); err != nil {
			return err
		}
	}
	return s.inner.CallSource(ctx, sourceID, method, params, out)
}

func TestOfflineDownloadsRunConcurrently(t *testing.T) {
	f := newOfflineFixture(t)
	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		reached     = make(chan struct{})
		release     = make(chan struct{})
		reachedOnce sync.Once
	)
	src := &interceptOfflineSource{
		inner: f.source,
		on: func(ctx context.Context, method string, _ any) error {
			if method != "tracks.get" {
				return nil
			}
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur == offlineMaxConcurrency {
				reachedOnce.Do(func() { close(reached) })
			}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	service, err := New(Options{DataRoot: f.root, Source: src, Credentials: f.secrets, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	idle := make(chan model.OfflineStatus, 8)
	var busy atomic.Bool
	service.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
		if busy.Load() && status.Total == 0 {
			idle <- status
		}
		busy.Store(status.Total != 0)
	}})
	service.ObserveSession(offlineSession("me", 10, time.Now().Add(time.Hour)))

	ids := []string{"1", "2", "3", "4", "5", "6"}
	if left, err := service.DownloadOffline("songs", ids); err != nil || left != 0 {
		t.Fatalf("DownloadOffline: %d %v", left, err)
	}

	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatalf("did not reach %d concurrent downloads (max=%d)", offlineMaxConcurrency, maxInFlight.Load())
	}

	status, err := service.OfflineStatus("songs")
	if err != nil {
		t.Fatalf("OfflineStatus: %v", err)
	}
	downloading, queued := 0, 0
	for _, state := range status.Songs {
		switch state {
		case model.OfflineSongDownloading:
			downloading++
		case model.OfflineSongQueued:
			queued++
		}
	}
	if downloading != offlineMaxConcurrency {
		t.Fatalf("downloading = %d, want %d (status=%+v)", downloading, offlineMaxConcurrency, status)
	}
	if queued != len(ids)-offlineMaxConcurrency {
		t.Fatalf("queued = %d, want %d (status=%+v)", queued, len(ids)-offlineMaxConcurrency, status)
	}

	close(release)
	finalStatus := receive(t, idle)
	if finalStatus.Downloaded != len(ids) {
		t.Fatalf("downloaded = %d, want %d", finalStatus.Downloaded, len(ids))
	}
	if got := maxInFlight.Load(); got != offlineMaxConcurrency {
		t.Fatalf("max concurrent downloads = %d, want %d", got, offlineMaxConcurrency)
	}
}

func TestFetchOfflineParallelizesMediaLyricsAndArtwork(t *testing.T) {
	t.Run("media lyrics and artwork overlap", func(t *testing.T) {
		var (
			arrived atomic.Int32
			allIn   = make(chan struct{})
			allOnce sync.Once
		)
		waitBarrier := func(ctx context.Context) error {
			if arrived.Add(1) == 3 {
				allOnce.Do(func() { close(allIn) })
			}
			select {
			case <-allIn:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
				return errors.New("timed out waiting for parallel media, lyrics, and artwork")
			}
		}

		media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/cover.png") {
				if err := waitBarrier(r.Context()); err != nil {
					http.Error(w, err.Error(), http.StatusRequestTimeout)
					return
				}
			}
			_, _ = w.Write(offlineContainer)
		}))
		t.Cleanup(media.Close)

		base := &offlineSource{media: media.URL, reports: make(chan string, 4)}
		src := &interceptOfflineSource{
			inner: base,
			on: func(ctx context.Context, method string, _ any) error {
				if method == "media.resolve" || method == "lyrics.get" {
					return waitBarrier(ctx)
				}
				return nil
			},
		}

		service, err := New(Options{DataRoot: t.TempDir(), Source: src, Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		defer service.Close()

		idle := make(chan model.OfflineStatus, 4)
		var busy atomic.Bool
		service.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
			if busy.Load() && status.Total == 0 {
				idle <- status
			}
			busy.Store(status.Total != 0)
		}})
		service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))
		if left, err := service.DownloadOffline("songs", []string{"1"}); err != nil || left != 0 {
			t.Fatalf("DownloadOffline: %d %v", left, err)
		}
		status := receive(t, idle)
		if status.Downloaded != 1 {
			t.Fatalf("downloaded = %d, want 1", status.Downloaded)
		}
		if arrived.Load() != 3 {
			t.Fatalf("arrived = %d, want 3", arrived.Load())
		}
	})

	t.Run("artwork error is ignored", func(t *testing.T) {
		media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/cover.png") {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(offlineContainer)
		}))
		t.Cleanup(media.Close)

		f := &offlineFixture{
			t:       t,
			source:  &offlineSource{media: media.URL, reports: make(chan string, 4)},
			secrets: credentials.NewMemoryStore(),
			root:    t.TempDir(),
			idle:    make(chan model.OfflineStatus, 8),
			failed:  make(chan struct{}, 4),
		}
		service := f.start()
		defer service.Close()
		service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))
		status := f.download(service, "1")
		if status.Downloaded != 1 {
			t.Fatalf("downloaded = %d, want 1", status.Downloaded)
		}
		select {
		case <-f.failed:
			t.Fatal("artwork failure should not fail download")
		default:
		}
	})

	t.Run("lyrics error cancels in-flight media fetch", func(t *testing.T) {
		mediaStarted := make(chan struct{}, 1)
		mediaCanceled := make(chan struct{}, 1)
		media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/song.kit") {
				select {
				case mediaStarted <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				select {
				case mediaCanceled <- struct{}{}:
				default:
				}
				return
			}
			_, _ = w.Write(offlineContainer)
		}))
		t.Cleanup(media.Close)

		base := &offlineSource{media: media.URL, reports: make(chan string, 4)}
		src := &interceptOfflineSource{
			inner: base,
			on: func(ctx context.Context, method string, _ any) error {
				if method == "lyrics.get" {
					select {
					case <-mediaStarted:
					case <-ctx.Done():
						return ctx.Err()
					}
					return errors.New("lyrics failed")
				}
				return nil
			},
		}

		service, err := New(Options{DataRoot: t.TempDir(), Source: src, Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		defer service.Close()

		service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))
		lib, err := service.offline.open(service, "songs")
		if err != nil {
			t.Fatal(err)
		}
		err = service.fetchOffline(context.Background(), lib, "1")
		if err == nil || !strings.Contains(err.Error(), "lyrics failed") {
			t.Fatalf("fetchOffline err = %v, want lyrics failed", err)
		}
		receive(t, mediaCanceled)
	})
}

func TestOfflineIndexWritesAreCoalesced(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	defer service.Close()

	service.ObserveSession(offlineSession("me", 20, time.Now().Add(time.Hour)))

	var indexWrites atomic.Int32
	service.offline.testWriteFile = func(path string, contents []byte) error {
		if filepath.Base(path) == offlineIndexName {
			indexWrites.Add(1)
		}
		return config.WriteFileAtomically(path, contents)
	}

	const count = 10
	ids := make([]string, count)
	for i := range count {
		ids[i] = fmt.Sprintf("track-%d", i+1)
	}
	status := f.download(service, ids...)
	if status.Downloaded != count {
		t.Fatalf("downloaded = %d, want %d", status.Downloaded, count)
	}
	writes := indexWrites.Load()
	if writes == 0 || writes >= count {
		t.Fatalf("index writes = %d for %d songs, want 0 < writes < %d", writes, count, count)
	}

	// Verify durability across restart while source is down.
	f.source.down.Store(true)
	restarted := f.start()
	defer restarted.Close()
	for _, id := range ids {
		if !playable(restarted, id) {
			t.Fatalf("track %s not playable after restart", id)
		}
	}
}

func TestRunOfflineFinalFlushFailureTriggersOfflineFailed(t *testing.T) {
	f := newOfflineFixture(t)
	service := f.start()
	defer service.Close()

	service.ObserveSession(offlineSession("me", 5, time.Now().Add(time.Hour)))
	service.offline.testWriteFile = func(path string, contents []byte) error {
		if filepath.Base(path) == offlineIndexName {
			return errors.New("disk full")
		}
		return config.WriteFileAtomically(path, contents)
	}

	f.download(service, "1")
	receive(t, f.failed)
}

func TestCancelOfflineDownloadsCancelsConcurrentWorkers(t *testing.T) {
	f := newOfflineFixture(t)
	var (
		inFlight    atomic.Int32
		reached     = make(chan struct{})
		reachedOnce sync.Once
	)
	src := &interceptOfflineSource{
		inner: f.source,
		on: func(ctx context.Context, method string, _ any) error {
			if method != "tracks.get" {
				return nil
			}
			if inFlight.Add(1) == offlineMaxConcurrency {
				reachedOnce.Do(func() { close(reached) })
			}
			defer inFlight.Add(-1)
			<-ctx.Done()
			return ctx.Err()
		},
	}

	service, err := New(Options{DataRoot: f.root, Source: src, Credentials: f.secrets, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	failed := make(chan struct{}, 4)
	service.SetHooks(Hooks{
		OfflineFailed: func() { failed <- struct{}{} },
	})
	service.ObserveSession(offlineSession("me", 10, time.Now().Add(time.Hour)))

	if left, err := service.DownloadOffline("songs", []string{"1", "2", "3", "4", "5", "6"}); err != nil || left != 0 {
		t.Fatalf("DownloadOffline: %d %v", left, err)
	}
	receive(t, reached)

	if err := service.CancelOfflineDownloads("songs"); err != nil {
		t.Fatalf("CancelOfflineDownloads: %v", err)
	}
	isRunning := func() bool {
		service.offline.mu.Lock()
		defer service.offline.mu.Unlock()
		lib := service.offline.libraries["songs"]
		return lib != nil && lib.running
	}
	for deadline := time.Now().Add(5 * time.Second); isRunning(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("download runner never exited after cancel")
		}
	}
	status, err := service.OfflineStatus("songs")
	if err != nil {
		t.Fatalf("OfflineStatus: %v", err)
	}
	if status.Downloaded != 0 || len(status.Songs) != 0 {
		t.Fatalf("status after cancel: %+v", status)
	}
	if got := inFlight.Load(); got != 0 {
		t.Fatalf("in-flight workers after cancel = %d, want 0", got)
	}
	select {
	case <-failed:
		t.Fatal("cancel should not trigger OfflineFailed")
	default:
	}
}

func BenchmarkOfflineBulkDownload(b *testing.B) {
	const (
		trackCount = 9
		rpcLatency = 15 * time.Millisecond
	)
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(rpcLatency)
		_, _ = w.Write(offlineContainer)
	}))
	b.Cleanup(media.Close)

	ids := make([]string, trackCount)
	for i := range trackCount {
		ids[i] = fmt.Sprintf("bench-%d", i+1)
	}

	b.ResetTimer()
	var totalIndexWrites atomic.Int64
	for range b.N {
		base := &offlineSource{media: media.URL, reports: make(chan string, 16)}
		src := &interceptOfflineSource{
			inner: base,
			on: func(ctx context.Context, _ string, _ any) error {
				timer := time.NewTimer(rpcLatency)
				defer timer.Stop()
				select {
				case <-timer.C:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}
		service, err := New(Options{DataRoot: b.TempDir(), Source: src, Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
		if err != nil {
			b.Fatal(err)
		}
		idle := make(chan model.OfflineStatus, 8)
		var busy atomic.Bool
		service.SetHooks(Hooks{OfflineChanged: func(status model.OfflineStatus) {
			if busy.Load() && status.Total == 0 {
				idle <- status
			}
			busy.Store(status.Total != 0)
		}})
		service.ObserveSession(offlineSession("me", trackCount+1, time.Now().Add(time.Hour)))
		service.offline.testWriteFile = func(path string, contents []byte) error {
			if filepath.Base(path) == offlineIndexName {
				totalIndexWrites.Add(1)
			}
			return config.WriteFileAtomically(path, contents)
		}
		if left, err := service.DownloadOffline("songs", ids); err != nil || left != 0 {
			b.Fatalf("DownloadOffline: %d %v", left, err)
		}
		select {
		case status := <-idle:
			if status.Downloaded != trackCount {
				b.Fatalf("downloaded = %d, want %d", status.Downloaded, trackCount)
			}
		case <-time.After(10 * time.Second):
			b.Fatal("timed out waiting for bulk download")
		}
		_ = service.Close()
	}
	b.ReportMetric(float64(totalIndexWrites.Load())/float64(b.N), "index_writes/op")
}
