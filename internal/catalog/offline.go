package catalog

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	offlineCredentialService = "openkara-offline-songs"
	offlineIndexName         = "index"
	offlineMaxBytes          = 256 << 20
	offlinePlaysPerReport    = 100
	// offlineMaxFailures in a row stop a run: the service or the link is down.
	offlineMaxFailures = 3
)

type offlineSong struct {
	Track         model.StreamingTrack    `json:"track"`
	Artwork       *resourceDescriptor     `json:"artwork"`
	Stems         []model.PreviewStemSpec `json:"stems"`
	DurationMS    *uint64                 `json:"duration_ms"`
	ReportAfterMS uint64                  `json:"report_after_ms"`
	AddedAt       time.Time               `json:"added_at"`
}

type offlinePlay struct {
	TrackID  string    `json:"track_id"`
	PlayedAt time.Time `json:"played_at"`
}

type offlineIndex struct {
	AccountID string                 `json:"account_id"`
	SignedIn  bool                   `json:"signed_in"`
	Rights    *model.OfflineRights   `json:"rights"`
	Songs     map[string]offlineSong `json:"songs"`
	Plays     []offlinePlay          `json:"plays"`
	Events    []model.PlaybackEvent  `json:"events,omitempty"`
}

// usable reports whether the account may play its downloaded songs now.
func (i *offlineIndex) usable() bool {
	return i.SignedIn && i.Rights != nil && (i.Rights.ValidUntil == nil || time.Now().Before(*i.Rights.ValidUntil))
}

// offlineLibrary keeps the downloaded songs of one source. The files belong to
// one account and are sealed with a key from the system credential store.
type offlineLibrary struct {
	sourceID string
	dir      string
	seal     cipher.AEAD
	index    offlineIndex

	queue            []string
	current          string
	cancel           context.CancelFunc
	running          bool
	completed, total int
	reporting        bool
}

type offlineStore struct {
	mu        sync.Mutex
	root      string
	secrets   credentials.Store
	libraries map[string]*offlineLibrary
	listening offlineListening
}

// offlineListening measures how much of a downloaded song was heard.
type offlineListening struct {
	songID   string
	lastMS   uint64
	playedMS uint64
	reported bool
}

// offlineName turns an ID from a source into a name that is safe on disk.
func offlineName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func offlineFileName(kind, trackID string) string { return offlineName(trackID) + "." + kind }

func newOfflineSeal(secret []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (l *offlineLibrary) write(name string, data []byte) error {
	return config.WriteFileAtomically(filepath.Join(l.dir, name), l.seal.Seal(nil, nil, data, []byte(name)))
}

func (l *offlineLibrary) read(name string) ([]byte, error) {
	sealed, err := os.ReadFile(filepath.Join(l.dir, name))
	if err != nil {
		return nil, err
	}
	return l.seal.Open(nil, nil, sealed, []byte(name))
}

func (l *offlineLibrary) save() error {
	data, err := json.Marshal(l.index)
	if err != nil {
		return err
	}
	return l.write(offlineIndexName, data)
}

func (l *offlineLibrary) stop() {
	l.queue, l.total = nil, l.completed
	if l.cancel != nil {
		l.cancel()
	}
}

func (l *offlineLibrary) status() model.OfflineStatus {
	status := model.OfflineStatus{SourceID: l.sourceID, Songs: make(map[string]model.OfflineSongState, len(l.index.Songs)+len(l.queue)+1), Downloaded: len(l.index.Songs), Playable: l.index.usable(), Completed: l.completed, Total: l.total}
	if l.index.Rights != nil {
		status.Limit = l.index.Rights.Limit
	}
	for id := range l.index.Songs {
		status.Songs[id] = model.OfflineSongDownloaded
	}
	for _, id := range l.queue {
		status.Songs[id] = model.OfflineSongQueued
	}
	if l.current != "" {
		status.Songs[l.current] = model.OfflineSongDownloading
	}
	return status
}

// open returns the library of a source, from disk the first time.
func (o *offlineStore) open(s *Service, sourceID string) (*offlineLibrary, error) {
	if library := o.libraries[sourceID]; library != nil {
		return library, nil
	}
	library := &offlineLibrary{sourceID: sourceID, dir: filepath.Join(o.root, offlineName(sourceID)), index: offlineIndex{Songs: map[string]offlineSong{}}}
	if _, err := os.Stat(filepath.Join(library.dir, offlineIndexName)); err == nil {
		encoded, err := o.secrets.Get(offlineCredentialService, sourceID)
		if err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return nil, err
		}
		if err == nil {
			err = library.load(encoded)
		}
		if err != nil {
			// Without its key a download is unreadable for good.
			log.Printf("openkara: removing unreadable offline songs of %s: %v", sourceID, err)
			if err := o.wipe(library); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, song := range library.index.Songs {
		s.artworkURL(sourceID, song.Artwork)
	}
	o.libraries[sourceID] = library
	return library, nil
}

func (l *offlineLibrary) load(encoded string) error {
	secret, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return err
	}
	if l.seal, err = newOfflineSeal(secret); err != nil {
		return err
	}
	data, err := l.read(offlineIndexName)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &l.index)
}

// create makes the key and the folder for the first download of an account.
func (o *offlineStore) create(library *offlineLibrary) error {
	if library.seal != nil {
		return nil
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	seal, err := newOfflineSeal(secret)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(library.dir, 0o700); err != nil {
		return err
	}
	if err := o.secrets.Set(offlineCredentialService, library.sourceID, base64.StdEncoding.EncodeToString(secret)); err != nil {
		return err
	}
	library.seal = seal
	return nil
}

// wipe removes every song of a library, its key, and what it knows of the
// account.
func (o *offlineStore) wipe(library *offlineLibrary) error {
	library.stop()
	library.seal, library.index = nil, offlineIndex{Songs: map[string]offlineSong{}}
	return errors.Join(os.RemoveAll(library.dir), o.secrets.Delete(offlineCredentialService, library.sourceID))
}

func (s *Service) offlineChanged(library *offlineLibrary) {
	if s.hooks.OfflineChanged != nil {
		s.hooks.OfflineChanged(library.status())
	}
}

// ObserveSession applies the terms of the account a source serves. Another
// account never gets the songs the last one downloaded.
func (s *Service) ObserveSession(session model.StreamingSession) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, session.SourceID)
	if err != nil {
		log.Printf("openkara: could not open offline songs of %s: %v", session.SourceID, err)
		return
	}
	if session.SignedIn && library.index.AccountID != "" && library.index.AccountID != session.AccountID {
		if err := s.offline.wipe(library); err != nil {
			log.Printf("openkara: could not remove offline songs of %s: %v", session.SourceID, err)
		}
	}
	library.index.SignedIn = session.SignedIn
	if session.SignedIn {
		library.index.AccountID, library.index.Rights = session.AccountID, session.Offline
	} else {
		library.stop()
	}
	if library.seal != nil {
		if err := library.save(); err != nil {
			log.Printf("openkara: could not save offline songs of %s: %v", session.SourceID, err)
		}
	}
	s.offlineChanged(library)
	if session.SignedIn {
		s.reportOfflinePlays(library)
		s.reportPlaybackEvents(library)
	}
}

// SourceRemoved deletes the downloaded songs of a source with the source.
func (s *Service) SourceRemoved(sourceID string) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err == nil {
		err = s.offline.wipe(library)
		s.offlineChanged(library)
	}
	if err != nil {
		log.Printf("openkara: could not remove offline songs of %s: %v", sourceID, err)
	}
}

func (s *Service) OfflineStatus(sourceID string) (model.OfflineStatus, error) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return model.OfflineStatus{}, err
	}
	return library.status(), nil
}

// OfflineTracks lists the downloaded songs whose title or artist contains
// query, the newest first.
func (s *Service) OfflineTracks(sourceID, query string) ([]model.StreamingTrack, error) {
	s.offline.mu.Lock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		s.offline.mu.Unlock()
		return nil, err
	}
	songs := slices.Collect(maps.Values(library.index.Songs))
	s.offline.mu.Unlock()
	slices.SortFunc(songs, func(a, b offlineSong) int { return b.AddedAt.Compare(a.AddedAt) })
	query = strings.ToLower(query)
	var tracks []model.StreamingTrack
	for _, song := range songs {
		if strings.Contains(strings.ToLower(song.Track.Title+"\n"+song.Track.Artist), query) {
			tracks = append(tracks, song.Track)
		}
	}
	return tracks, nil
}

// DownloadOffline queues songs and returns how many the account's limit left
// out.
func (s *Service) DownloadOffline(sourceID string, trackIDs []string) (left int, err error) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return 0, err
	}
	status := library.status()
	for _, id := range trackIDs {
		if status.Songs[id] != "" {
			continue
		}
		if len(status.Songs) >= status.Limit {
			left++
			continue
		}
		status.Songs[id] = model.OfflineSongQueued
		library.queue = append(library.queue, id)
		library.total++
	}
	if len(library.queue) != 0 && !library.running {
		library.running = true
		go s.runOffline(library)
	}
	s.offlineChanged(library)
	return left, nil
}

// DownloadOfflineList queues every song of a playlist, or of the liked songs
// when playlistID is empty.
func (s *Service) DownloadOfflineList(ctx context.Context, sourceID, playlistID string) (left int, err error) {
	var ids []string
	var cursor *string
	for {
		var tracks []model.StreamingTrack
		if playlistID == "" {
			page, err := s.Browse(ctx, sourceID, cursor)
			if err != nil {
				return 0, err
			}
			tracks, cursor = page.Tracks, page.NextCursor
		} else {
			page, err := s.Playlist(ctx, sourceID, playlistID, cursor)
			if err != nil {
				return 0, err
			}
			tracks, cursor = page.Tracks, page.NextCursor
		}
		for _, track := range tracks {
			if track.Refusal == nil {
				ids = append(ids, track.RemoteTrackID)
			}
		}
		if cursor == nil {
			return s.DownloadOffline(sourceID, ids)
		}
	}
}

func (s *Service) CancelOfflineDownloads(sourceID string) error {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return err
	}
	library.stop()
	s.offlineChanged(library)
	return nil
}

// RemoveOffline deletes downloaded songs, all of them when trackIDs is nil.
func (s *Service) RemoveOffline(sourceID string, trackIDs []string) error {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return err
	}
	if trackIDs == nil {
		trackIDs = slices.Collect(maps.Keys(library.index.Songs))
	}
	for _, id := range trackIDs {
		if _, ok := library.index.Songs[id]; !ok {
			continue
		}
		delete(library.index.Songs, id)
		for _, kind := range []string{"song", "lyrics"} {
			if err := os.Remove(filepath.Join(library.dir, offlineFileName(kind, id))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if library.seal != nil {
		err = library.save()
	}
	s.offlineChanged(library)
	return err
}

// runOffline downloads the queue of a library one song at a time.
func (s *Service) runOffline(library *offlineLibrary) {
	failed, inRow := false, 0
	for {
		s.offline.mu.Lock()
		if len(library.queue) == 0 {
			library.running, library.completed, library.total = false, 0, 0
			s.offlineChanged(library)
			s.offline.mu.Unlock()
			if failed && s.hooks.OfflineFailed != nil {
				s.hooks.OfflineFailed()
			}
			return
		}
		id := library.queue[0]
		library.queue, library.current = library.queue[1:], id
		ctx, cancel := context.WithCancel(context.Background())
		library.cancel = cancel
		s.offlineChanged(library)
		s.offline.mu.Unlock()

		err := s.fetchOffline(ctx, library, id)

		s.offline.mu.Lock()
		cancelled := ctx.Err() != nil
		cancel()
		library.current, library.cancel = "", nil
		if !cancelled {
			library.completed++
		}
		if err == nil || cancelled {
			inRow = 0
		} else {
			log.Printf("openkara: could not download a song of %s: %v", library.sourceID, err)
			failed, inRow = true, inRow+1
			if inRow == offlineMaxFailures {
				library.stop()
			}
		}
		s.offline.mu.Unlock()
	}
}

func (s *Service) fetchOffline(ctx context.Context, library *offlineLibrary, trackID string) error {
	sourceID := library.sourceID
	track, err := s.Track(ctx, sourceID, trackID)
	if err != nil {
		return err
	}
	resolution, err := s.resolveMediaPurpose(ctx, sourceID, trackID, "offline")
	if err != nil {
		return err
	}
	if resolution.Kind == "refusal" {
		return resolution.refused()
	}
	multitrack, err := s.multitrackFrom(sourceID, resolution)
	if err != nil {
		return err
	}
	var container bytes.Buffer
	if err := s.transferMedia(ctx, sourceID, multitrack.Container.URL, multitrack.Container.Headers, offlineMaxBytes, &container, nil); err != nil {
		return err
	}
	if size := multitrack.Container.SizeBytes; size != nil && *size != uint64(container.Len()) {
		return fmt.Errorf("offline song has %d of %d bytes", container.Len(), *size)
	}
	lyrics, err := s.Lyrics(ctx, sourceID, trackID)
	if err != nil {
		return err
	}
	song := offlineSong{Track: track, Stems: multitrack.Stems, DurationMS: multitrack.Container.DurationMS, ReportAfterMS: resolution.ReportAfterMS, AddedAt: time.Now()}
	if track.CoverURL != nil {
		song.Artwork = s.artwork.descriptor(*track.CoverURL)
		if _, _, err := s.artwork.Load(ctx, *track.CoverURL); err != nil {
			log.Printf("openkara: offline song has no cover: %v", err)
		}
	}

	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	// The account may have signed out while the song came in.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.offline.create(library); err != nil {
		return err
	}
	if err := library.write(offlineFileName("song", trackID), container.Bytes()); err != nil {
		return err
	}
	if err := library.write(offlineFileName("lyrics", trackID), []byte(lyrics)); err != nil {
		return err
	}
	library.index.Songs[trackID] = song
	return library.save()
}

// offlineSong returns a downloaded song the account may play now.
func (s *Service) offlineSong(sourceID, trackID string) (*offlineLibrary, offlineSong, bool) {
	library, err := s.offline.open(s, sourceID)
	if err != nil || !library.index.usable() {
		return nil, offlineSong{}, false
	}
	song, ok := library.index.Songs[trackID]
	return library, song, ok
}

func (s *Service) offlineTrack(sourceID, trackID string) (model.StreamingTrack, bool) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	_, song, ok := s.offlineSong(sourceID, trackID)
	return song.Track, ok
}

func (s *Service) offlineMedia(sourceID, trackID string) (*model.ResolvedMultitrack, bool, error) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, song, ok := s.offlineSong(sourceID, trackID)
	if !ok {
		return nil, false, nil
	}
	container, err := library.read(offlineFileName("song", trackID))
	if err != nil {
		return nil, true, fmt.Errorf("read downloaded song: %w", err)
	}
	return &model.ResolvedMultitrack{Container: model.PreviewContainer{Format: "kit_mux_v1", DurationMS: song.DurationMS}, Stems: song.Stems, Local: container}, true, nil
}

func (s *Service) offlineLyrics(sourceID, trackID string) (string, bool, error) {
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, _, ok := s.offlineSong(sourceID, trackID)
	if !ok {
		return "", false, nil
	}
	lyrics, err := library.read(offlineFileName("lyrics", trackID))
	return string(lyrics), true, err
}

func (s *Service) playbackActivityEnabled() bool {
	if s.config == nil {
		return true
	}
	cfg := s.config.Config()
	return cfg.EffectiveReportPlaybackActivity()
}

// RecordPlaybackEvent appends an ordered playback activity event for sourceID
// when the user has not disabled playback reporting, and flushes pending events
// to sources that support playback.events.
func (s *Service) RecordPlaybackEvent(sourceID string, event model.PlaybackEvent) {
	if sourceID == "" || event.TrackID == "" || !s.playbackActivityEnabled() {
		return
	}
	if event.OccurredAt == "" {
		event.OccurredAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return
	}
	if event.AccountID == nil && library.index.AccountID != "" {
		acc := library.index.AccountID
		event.AccountID = &acc
	}
	const maxQueuedPlaybackEvents = 500
	if len(library.index.Events) >= maxQueuedPlaybackEvents {
		library.index.Events = library.index.Events[len(library.index.Events)-maxQueuedPlaybackEvents+1:]
	}
	library.index.Events = append(library.index.Events, event)
	if library.seal != nil {
		if err := library.save(); err != nil {
			log.Printf("openkara: could not save playback event for %s: %v", sourceID, err)
		}
	}
	s.reportPlaybackEvents(library)
}

func (s *Service) reportPlaybackEvents(library *offlineLibrary) {
	if library.reporting || len(library.index.Events) == 0 || !s.playbackActivityEnabled() {
		return
	}
	library.reporting = true
	account := library.index.AccountID
	batch := slices.Clone(library.index.Events[:min(offlinePlaysPerReport, len(library.index.Events))])
	go func() {
		var result struct{}
		err := s.source.CallSource(context.Background(), library.sourceID, "playback.events", map[string]any{"events": batch}, &result)
		s.offline.mu.Lock()
		defer s.offline.mu.Unlock()
		library.reporting = false
		if err != nil || library.index.AccountID != account {
			return
		}
		if len(library.index.Events) >= len(batch) {
			library.index.Events = library.index.Events[len(batch):]
		} else {
			library.index.Events = nil
		}
		if library.seal != nil {
			if err := library.save(); err != nil {
				log.Printf("openkara: could not save playback events for %s: %v", library.sourceID, err)
			}
		}
		s.reportPlaybackEvents(library)
	}()
}

// ObservePlayback counts a play of a downloaded song once enough of it was
// heard, so the service learns of it as it does from its own apps.
func (s *Service) ObservePlayback(ev model.PlaybackPositionEvent) {
	if !s.playbackActivityEnabled() {
		return
	}
	if ev.Snapshot.SongID == nil {
		return
	}
	sourceID, trackID, ok := model.ParseStreamingQueueID(*ev.Snapshot.SongID)
	if !ok {
		return
	}
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	heard := &s.offline.listening
	restarted := heard.reported && ev.MS < heard.lastMS && ev.MS < 1000
	if heard.songID != *ev.Snapshot.SongID || restarted {
		*heard = offlineListening{songID: *ev.Snapshot.SongID, lastMS: ev.MS}
	}
	// A longer step than this is a seek.
	if ev.MS > heard.lastMS && ev.MS-heard.lastMS < 2000 {
		heard.playedMS += ev.MS - heard.lastMS
	}
	heard.lastMS = ev.MS
	if heard.reported {
		return
	}
	library, song, ok := s.offlineSong(sourceID, trackID)
	if !ok || heard.playedMS < song.ReportAfterMS {
		return
	}
	heard.reported = true
	library.index.Plays = append(library.index.Plays, offlinePlay{TrackID: trackID, PlayedAt: time.Now()})
	if err := library.save(); err != nil {
		log.Printf("openkara: could not save a play of an offline song: %v", err)
	}
	s.reportOfflinePlays(library)
}

// reportOfflinePlays sends the plays the service has not heard of. They stay
// for the next time when it cannot be reached.
func (s *Service) reportOfflinePlays(library *offlineLibrary) {
	if library.reporting || len(library.index.Plays) == 0 {
		return
	}
	library.reporting = true
	account := library.index.AccountID
	plays := slices.Clone(library.index.Plays[:min(offlinePlaysPerReport, len(library.index.Plays))])
	go func() {
		var result struct{}
		err := s.source.CallSource(context.Background(), library.sourceID, "plays.report", map[string]any{"plays": plays}, &result)
		s.offline.mu.Lock()
		defer s.offline.mu.Unlock()
		library.reporting = false
		if err != nil || library.index.AccountID != account {
			return
		}
		library.index.Plays = library.index.Plays[len(plays):]
		if err := library.save(); err != nil {
			log.Printf("openkara: could not save the plays of offline songs: %v", err)
		}
		s.reportOfflinePlays(library)
	}()
}
