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

	// saveMu serializes create, wipe, removals, and index writes for this
	// library. Lock order is always saveMu -> offlineStore.mu; never acquire
	// saveMu while holding offlineStore.mu.
	saveMu sync.Mutex

	seal     cipher.AEAD
	index    offlineIndex
	epoch    uint64
	saveSeq  uint64
	savedSeq uint64
	saving   bool

	queue            []string
	current          string
	cancel           context.CancelFunc
	running          bool
	completed, total int
	reporting        bool
}

type offlineOpenCall struct {
	done    chan struct{}
	library *offlineLibrary
	err     error
}

type offlineStore struct {
	mu        sync.Mutex
	root      string
	secrets   credentials.Store
	libraries map[string]*offlineLibrary
	opening   map[string]*offlineOpenCall
	listening offlineListening

	hookMu         sync.Mutex
	pendingChanged []model.OfflineStatus

	// Optional test hooks; nil in production.
	testWriteFile func(path string, contents []byte) error
	testReadFile  func(path string) ([]byte, error)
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

func (o *offlineStore) writeSealed(dir string, seal cipher.AEAD, name string, data []byte) error {
	writeFile := o.testWriteFile
	if writeFile == nil {
		writeFile = config.WriteFileAtomically
	}
	return writeFile(filepath.Join(dir, name), seal.Seal(nil, nil, data, []byte(name)))
}

func (o *offlineStore) readSealed(dir string, seal cipher.AEAD, name string) ([]byte, error) {
	readFile := o.testReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	sealed, err := readFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	return seal.Open(nil, nil, sealed, []byte(name))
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
// Caller must NOT hold o.mu.
func (o *offlineStore) open(s *Service, sourceID string) (*offlineLibrary, error) {
	o.mu.Lock()
	if library := o.libraries[sourceID]; library != nil {
		o.mu.Unlock()
		return library, nil
	}
	if call := o.opening[sourceID]; call != nil {
		o.mu.Unlock()
		<-call.done
		return call.library, call.err
	}
	call := &offlineOpenCall{done: make(chan struct{})}
	if o.opening == nil {
		o.opening = map[string]*offlineOpenCall{}
	}
	o.opening[sourceID] = call
	root, secrets := o.root, o.secrets
	o.mu.Unlock()

	library := &offlineLibrary{
		sourceID: sourceID,
		dir:      filepath.Join(root, offlineName(sourceID)),
		index:    offlineIndex{Songs: map[string]offlineSong{}},
	}
	var openErr error
	if _, err := os.Stat(filepath.Join(library.dir, offlineIndexName)); err == nil {
		encoded, err := secrets.Get(offlineCredentialService, sourceID)
		if err != nil && !errors.Is(err, credentials.ErrNotFound) {
			openErr = err
		} else {
			if err == nil {
				err = o.loadLibrary(library, encoded)
			}
			if err != nil {
				// Without its key a download is unreadable for good.
				log.Printf("openkara: removing unreadable offline songs of %s: %v", sourceID, err)
				library.seal = nil
				library.index = offlineIndex{Songs: map[string]offlineSong{}}
				if wipeErr := errors.Join(os.RemoveAll(library.dir), secrets.Delete(offlineCredentialService, sourceID)); wipeErr != nil {
					openErr = wipeErr
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		openErr = err
	}
	if openErr == nil {
		for _, song := range library.index.Songs {
			s.artworkURL(sourceID, song.Artwork)
		}
	}

	o.mu.Lock()
	delete(o.opening, sourceID)
	if openErr == nil {
		o.libraries[sourceID] = library
	} else {
		library = nil
	}
	call.library, call.err = library, openErr
	close(call.done)
	o.mu.Unlock()
	return library, openErr
}

func (o *offlineStore) loadLibrary(l *offlineLibrary, encoded string) error {
	secret, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return err
	}
	seal, err := newOfflineSeal(secret)
	if err != nil {
		return err
	}
	data, err := o.readSealed(l.dir, seal, offlineIndexName)
	if err != nil {
		return err
	}
	var idx offlineIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return err
	}
	if idx.Songs == nil {
		idx.Songs = map[string]offlineSong{}
	}
	l.seal = seal
	l.index = idx
	return nil
}

// create makes the key and the folder for the first download of an account.
// Caller must NOT hold o.mu or library.saveMu.
func (o *offlineStore) create(ctx context.Context, library *offlineLibrary, startEpoch uint64) (string, cipher.AEAD, error) {
	library.saveMu.Lock()
	defer library.saveMu.Unlock()

	o.mu.Lock()
	if err := ctx.Err(); err != nil {
		o.mu.Unlock()
		return "", nil, err
	}
	if library.epoch != startEpoch {
		o.mu.Unlock()
		return "", nil, context.Canceled
	}
	if library.seal != nil {
		dir, seal := library.dir, library.seal
		o.mu.Unlock()
		return dir, seal, nil
	}
	dir, sourceID := library.dir, library.sourceID
	o.mu.Unlock()

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	seal, err := newOfflineSeal(secret)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	if err := o.secrets.Set(offlineCredentialService, sourceID, base64.StdEncoding.EncodeToString(secret)); err != nil {
		return "", nil, err
	}

	o.mu.Lock()
	if err := ctx.Err(); err != nil {
		o.mu.Unlock()
		return "", nil, err
	}
	if library.epoch != startEpoch {
		o.mu.Unlock()
		return "", nil, context.Canceled
	}
	library.seal = seal
	o.mu.Unlock()
	return dir, seal, nil
}

// wipeLocked resets the library in memory and deletes its files and key.
// Caller must hold library.saveMu and must NOT hold o.mu.
func (o *offlineStore) wipeLocked(library *offlineLibrary) (model.OfflineStatus, error) {
	o.mu.Lock()
	library.stop()
	library.epoch++
	library.seal = nil
	library.index = offlineIndex{Songs: map[string]offlineSong{}}
	library.savedSeq = library.saveSeq
	dir, sourceID := library.dir, library.sourceID
	status := library.status()
	o.mu.Unlock()

	err := errors.Join(os.RemoveAll(dir), o.secrets.Delete(offlineCredentialService, sourceID))
	return status, err
}

func (s *Service) queueOfflineChangedLocked(library *offlineLibrary) {
	if s.hooks.OfflineChanged == nil {
		return
	}
	s.offline.pendingChanged = append(s.offline.pendingChanged, library.status())
}

func (s *Service) flushOfflineChanged() {
	hook := s.hooks.OfflineChanged
	if hook == nil {
		return
	}
	s.offline.hookMu.Lock()
	defer s.offline.hookMu.Unlock()
	for {
		s.offline.mu.Lock()
		if len(s.offline.pendingChanged) == 0 {
			s.offline.mu.Unlock()
			return
		}
		status := s.offline.pendingChanged[0]
		s.offline.pendingChanged = s.offline.pendingChanged[1:]
		s.offline.mu.Unlock()
		hook(status)
	}
}

// saveLibrary writes the latest in-memory index of library to disk.
// Caller must NOT hold s.offline.mu or library.saveMu.
func (s *Service) saveLibrary(library *offlineLibrary) error {
	library.saveMu.Lock()
	defer library.saveMu.Unlock()
	return s.saveLibraryLocked(library)
}

// saveLibraryLocked writes the latest in-memory index while library.saveMu is held.
// Caller must NOT hold s.offline.mu.
func (s *Service) saveLibraryLocked(library *offlineLibrary) error {
	for {
		s.offline.mu.Lock()
		if library.seal == nil || library.savedSeq >= library.saveSeq {
			s.offline.mu.Unlock()
			return nil
		}
		targetSeq := library.saveSeq
		dir, seal := library.dir, library.seal
		data, err := json.Marshal(library.index)
		s.offline.mu.Unlock()
		if err != nil {
			return err
		}
		if err := s.offline.writeSealed(dir, seal, offlineIndexName, data); err != nil {
			return err
		}
		s.offline.mu.Lock()
		if library.savedSeq < targetSeq {
			library.savedSeq = targetSeq
		}
		done := library.savedSeq >= library.saveSeq || library.seal == nil
		s.offline.mu.Unlock()
		if done {
			return nil
		}
	}
}

// scheduleSaveLocked ensures a background goroutine persists pending index updates.
// Caller must hold s.offline.mu.
func (s *Service) scheduleSaveLocked(library *offlineLibrary) {
	if library.saving || library.seal == nil {
		return
	}
	library.saving = true
	go s.runSaveLoop(library)
}

func (s *Service) runSaveLoop(library *offlineLibrary) {
	for {
		s.offline.mu.Lock()
		target := library.saveSeq
		if library.seal == nil || library.savedSeq >= target {
			library.saving = false
			s.offline.mu.Unlock()
			return
		}
		s.offline.mu.Unlock()

		if err := s.saveLibrary(library); err != nil {
			log.Printf("openkara: could not save a play of an offline song: %v", err)
			s.offline.mu.Lock()
			if library.saveSeq == target || library.seal == nil {
				library.saving = false
				s.offline.mu.Unlock()
				return
			}
			s.offline.mu.Unlock()
		}
	}
}

func (s *Service) flushOfflineSaves() {
	s.offline.mu.Lock()
	libs := make([]*offlineLibrary, 0, len(s.offline.libraries))
	for _, lib := range s.offline.libraries {
		libs = append(libs, lib)
	}
	s.offline.mu.Unlock()
	for _, lib := range libs {
		if err := s.saveLibrary(lib); err != nil {
			log.Printf("openkara: could not save offline songs of %s: %v", lib.sourceID, err)
		}
	}
}

// ObserveSession applies the terms of the account a source serves. Another
// account never gets the songs the last one downloaded.
func (s *Service) ObserveSession(session model.StreamingSession) {
	library, err := s.offline.open(s, session.SourceID)
	if err != nil {
		log.Printf("openkara: could not open offline songs of %s: %v", session.SourceID, err)
		return
	}

	library.saveMu.Lock()
	s.offline.mu.Lock()
	needWipe := session.SignedIn && library.index.AccountID != "" && library.index.AccountID != session.AccountID
	if needWipe {
		library.stop()
		library.epoch++
		library.seal = nil
		library.index = offlineIndex{Songs: map[string]offlineSong{}}
		library.savedSeq = library.saveSeq
	}
	library.index.SignedIn = session.SignedIn
	if session.SignedIn {
		library.index.AccountID, library.index.Rights = session.AccountID, session.Offline
	} else {
		library.stop()
	}
	needSave := library.seal != nil
	if needSave {
		library.saveSeq++
	}
	dir, sourceID := library.dir, library.sourceID
	s.queueOfflineChangedLocked(library)
	if session.SignedIn {
		s.reportOfflinePlaysLocked(library)
		s.reportPlaybackEventsLocked(library)
	}
	s.offline.mu.Unlock()

	if needWipe {
		if err := errors.Join(os.RemoveAll(dir), s.offline.secrets.Delete(offlineCredentialService, sourceID)); err != nil {
			log.Printf("openkara: could not remove offline songs of %s: %v", session.SourceID, err)
		}
	}
	if needSave {
		if err := s.saveLibraryLocked(library); err != nil {
			log.Printf("openkara: could not save offline songs of %s: %v", session.SourceID, err)
		}
	}
	library.saveMu.Unlock()
	s.flushOfflineChanged()
}

// SourceRemoved deletes the downloaded songs of a source with the source.
func (s *Service) SourceRemoved(sourceID string) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		log.Printf("openkara: could not remove offline songs of %s: %v", sourceID, err)
		return
	}
	library.saveMu.Lock()
	_, err = s.offline.wipeLocked(library)
	s.offline.mu.Lock()
	s.queueOfflineChangedLocked(library)
	s.offline.mu.Unlock()
	library.saveMu.Unlock()
	s.flushOfflineChanged()
	if err != nil {
		log.Printf("openkara: could not remove offline songs of %s: %v", sourceID, err)
	}
}

func (s *Service) OfflineStatus(sourceID string) (model.OfflineStatus, error) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return model.OfflineStatus{}, err
	}
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	return library.status(), nil
}

// OfflineTracks lists the downloaded songs whose title or artist contains
// query, the newest first.
func (s *Service) OfflineTracks(sourceID, query string) ([]model.StreamingTrack, error) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return nil, err
	}
	s.offline.mu.Lock()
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
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return 0, err
	}
	s.offline.mu.Lock()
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
	s.queueOfflineChangedLocked(library)
	s.offline.mu.Unlock()
	s.flushOfflineChanged()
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
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return err
	}
	s.offline.mu.Lock()
	library.stop()
	s.queueOfflineChangedLocked(library)
	s.offline.mu.Unlock()
	s.flushOfflineChanged()
	return nil
}

// RemoveOffline deletes downloaded songs, all of them when trackIDs is nil.
func (s *Service) RemoveOffline(sourceID string, trackIDs []string) error {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return err
	}
	library.saveMu.Lock()
	s.offline.mu.Lock()
	if trackIDs == nil {
		trackIDs = slices.Collect(maps.Keys(library.index.Songs))
	}
	var removed []string
	for _, id := range trackIDs {
		if _, ok := library.index.Songs[id]; !ok {
			continue
		}
		delete(library.index.Songs, id)
		removed = append(removed, id)
	}
	dir := library.dir
	needSave := library.seal != nil
	if needSave {
		library.saveSeq++
	}
	s.offline.mu.Unlock()

	for _, id := range removed {
		for _, kind := range []string{"song", "lyrics"} {
			if rmErr := os.Remove(filepath.Join(dir, offlineFileName(kind, id))); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				library.saveMu.Unlock()
				return rmErr
			}
		}
	}
	if needSave {
		err = s.saveLibraryLocked(library)
	}
	s.offline.mu.Lock()
	s.queueOfflineChangedLocked(library)
	s.offline.mu.Unlock()
	library.saveMu.Unlock()
	s.flushOfflineChanged()
	return err
}

// runOffline downloads the queue of a library one song at a time.
func (s *Service) runOffline(library *offlineLibrary) {
	failed, inRow := false, 0
	for {
		s.offline.mu.Lock()
		if len(library.queue) == 0 {
			library.running, library.completed, library.total = false, 0, 0
			s.queueOfflineChangedLocked(library)
			s.offline.mu.Unlock()
			s.flushOfflineChanged()
			if failed && s.hooks.OfflineFailed != nil {
				s.hooks.OfflineFailed()
			}
			return
		}
		id := library.queue[0]
		library.queue, library.current = library.queue[1:], id
		ctx, cancel := context.WithCancel(context.Background())
		library.cancel = cancel
		s.queueOfflineChangedLocked(library)
		s.offline.mu.Unlock()
		s.flushOfflineChanged()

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
	// The account may have signed out while the song came in.
	if err := ctx.Err(); err != nil {
		s.offline.mu.Unlock()
		return err
	}
	startEpoch := library.epoch
	dir, seal := library.dir, library.seal
	s.offline.mu.Unlock()

	if seal == nil {
		dir, seal, err = s.offline.create(ctx, library, startEpoch)
		if err != nil {
			return err
		}
	}

	songFile := offlineFileName("song", trackID)
	lyricsFile := offlineFileName("lyrics", trackID)
	if err := s.offline.writeSealed(dir, seal, songFile, container.Bytes()); err != nil {
		return err
	}
	if err := s.offline.writeSealed(dir, seal, lyricsFile, []byte(lyrics)); err != nil {
		_ = os.Remove(filepath.Join(dir, songFile))
		return err
	}

	library.saveMu.Lock()
	defer library.saveMu.Unlock()

	s.offline.mu.Lock()
	if ctx.Err() != nil || library.epoch != startEpoch || library.seal != seal {
		_, committed := library.index.Songs[trackID]
		abortErr := ctx.Err()
		if abortErr == nil {
			abortErr = context.Canceled
		}
		s.offline.mu.Unlock()
		if !committed {
			_ = os.Remove(filepath.Join(dir, songFile))
			_ = os.Remove(filepath.Join(dir, lyricsFile))
		}
		return abortErr
	}
	library.index.Songs[trackID] = song
	library.saveSeq++
	s.offline.mu.Unlock()
	return s.saveLibraryLocked(library)
}

func (s *Service) offlineTrack(sourceID, trackID string) (model.StreamingTrack, bool) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return model.StreamingTrack{}, false
	}
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	if !library.index.usable() {
		return model.StreamingTrack{}, false
	}
	song, ok := library.index.Songs[trackID]
	return song.Track, ok
}

func (s *Service) offlineMedia(sourceID, trackID string) (*model.ResolvedMultitrack, bool, error) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return nil, false, nil
	}
	s.offline.mu.Lock()
	if !library.index.usable() || library.seal == nil {
		s.offline.mu.Unlock()
		return nil, false, nil
	}
	song, ok := library.index.Songs[trackID]
	dir, seal := library.dir, library.seal
	s.offline.mu.Unlock()
	if !ok {
		return nil, false, nil
	}
	container, err := s.offline.readSealed(dir, seal, offlineFileName("song", trackID))
	if err != nil {
		return nil, true, fmt.Errorf("read downloaded song: %w", err)
	}
	return &model.ResolvedMultitrack{Container: model.PreviewContainer{Format: "kit_mux_v1", DurationMS: song.DurationMS}, Stems: song.Stems, Local: container}, true, nil
}

func (s *Service) offlineLyrics(sourceID, trackID string) (string, bool, error) {
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return "", false, nil
	}
	s.offline.mu.Lock()
	if !library.index.usable() || library.seal == nil {
		s.offline.mu.Unlock()
		return "", false, nil
	}
	_, ok := library.index.Songs[trackID]
	dir, seal := library.dir, library.seal
	s.offline.mu.Unlock()
	if !ok {
		return "", false, nil
	}
	lyrics, err := s.offline.readSealed(dir, seal, offlineFileName("lyrics", trackID))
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
	library, err := s.offline.open(s, sourceID)
	if err != nil {
		return
	}
	s.offline.mu.Lock()
	defer s.offline.mu.Unlock()
	if event.AccountID == nil && library.index.AccountID != "" {
		acc := library.index.AccountID
		event.AccountID = &acc
	}
	const maxQueuedPlaybackEvents = 500
	if len(library.index.Events) >= maxQueuedPlaybackEvents {
		library.index.Events = library.index.Events[len(library.index.Events)-maxQueuedPlaybackEvents+1:]
	}
	library.index.Events = append(library.index.Events, event)
	library.saveSeq++
	s.scheduleSaveLocked(library)
	s.reportPlaybackEventsLocked(library)
}

func (s *Service) reportPlaybackEventsLocked(library *offlineLibrary) {
	if library.reporting || len(library.index.Events) == 0 || !s.playbackActivityEnabled() {
		return
	}
	library.reporting = true
	account := library.index.AccountID
	epoch := library.epoch
	batch := slices.Clone(library.index.Events[:min(offlinePlaysPerReport, len(library.index.Events))])
	go func() {
		var result struct{}
		err := s.source.CallSource(context.Background(), library.sourceID, "playback.events", map[string]any{"events": batch}, &result)
		if err != nil {
			s.offline.mu.Lock()
			library.reporting = false
			s.offline.mu.Unlock()
			return
		}
		library.saveMu.Lock()
		s.offline.mu.Lock()
		if library.epoch != epoch || library.index.AccountID != account {
			library.reporting = false
			s.offline.mu.Unlock()
			library.saveMu.Unlock()
			return
		}
		if len(library.index.Events) >= len(batch) {
			library.index.Events = library.index.Events[len(batch):]
		} else {
			library.index.Events = nil
		}
		needSave := library.seal != nil
		if needSave {
			library.saveSeq++
		}
		s.offline.mu.Unlock()
		if needSave {
			if err := s.saveLibraryLocked(library); err != nil {
				log.Printf("openkara: could not save playback events for %s: %v", library.sourceID, err)
			}
		}
		library.saveMu.Unlock()

		s.offline.mu.Lock()
		library.reporting = false
		s.reportPlaybackEventsLocked(library)
		s.offline.mu.Unlock()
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
	library := s.offline.libraries[sourceID]
	if library == nil {
		s.offline.mu.Unlock()
		var err error
		library, err = s.offline.open(s, sourceID)
		if err != nil {
			return
		}
		s.offline.mu.Lock()
	}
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
	if !library.index.usable() {
		return
	}
	song, ok := library.index.Songs[trackID]
	if !ok || heard.playedMS < song.ReportAfterMS {
		return
	}
	heard.reported = true
	library.index.Plays = append(library.index.Plays, offlinePlay{TrackID: trackID, PlayedAt: time.Now()})
	library.saveSeq++
	s.scheduleSaveLocked(library)
	s.reportOfflinePlaysLocked(library)
}

// reportOfflinePlaysLocked sends the plays the service has not heard of. They
// stay for the next time when it cannot be reached.
// Caller must hold s.offline.mu.
func (s *Service) reportOfflinePlaysLocked(library *offlineLibrary) {
	if library.reporting || len(library.index.Plays) == 0 {
		return
	}
	library.reporting = true
	account := library.index.AccountID
	epoch := library.epoch
	sourceID := library.sourceID
	plays := slices.Clone(library.index.Plays[:min(offlinePlaysPerReport, len(library.index.Plays))])
	go func() {
		var result struct{}
		err := s.source.CallSource(context.Background(), sourceID, "plays.report", map[string]any{"plays": plays}, &result)
		if err != nil {
			for {
				if saveErr := s.saveLibrary(library); saveErr != nil {
					log.Printf("openkara: could not save the plays of offline songs: %v", saveErr)
					s.offline.mu.Lock()
					library.reporting = false
					s.offline.mu.Unlock()
					return
				}
				s.offline.mu.Lock()
				if library.savedSeq >= library.saveSeq || library.seal == nil {
					library.reporting = false
					s.offline.mu.Unlock()
					return
				}
				s.offline.mu.Unlock()
			}
		}

		library.saveMu.Lock()
		s.offline.mu.Lock()
		canTrim := library.index.AccountID == account && library.epoch == epoch && len(library.index.Plays) >= len(plays)
		var (
			dir, seal   = library.dir, library.seal
			preWriteSeq = library.saveSeq
			data        []byte
			marshalErr  error
		)
		if canTrim && seal != nil {
			idxCopy := library.index
			idxCopy.Plays = library.index.Plays[len(plays):]
			data, marshalErr = json.Marshal(idxCopy)
		}
		s.offline.mu.Unlock()

		var writeErr error
		if canTrim && seal != nil {
			if marshalErr != nil {
				writeErr = marshalErr
			} else {
				writeErr = s.offline.writeSealed(dir, seal, offlineIndexName, data)
			}
			if writeErr != nil {
				log.Printf("openkara: could not save the plays of offline songs: %v", writeErr)
			}
		}

		needExtraSave := false
		s.offline.mu.Lock()
		if canTrim && library.index.AccountID == account && library.epoch == epoch && len(library.index.Plays) >= len(plays) {
			library.index.Plays = library.index.Plays[len(plays):]
			if writeErr == nil && library.saveSeq == preWriteSeq {
				library.saveSeq++
				library.savedSeq = library.saveSeq
			} else if library.seal != nil {
				library.saveSeq++
				needExtraSave = true
			}
		}
		s.offline.mu.Unlock()

		if needExtraSave {
			if saveErr := s.saveLibraryLocked(library); saveErr != nil {
				log.Printf("openkara: could not save the plays of offline songs: %v", saveErr)
			}
		}
		library.saveMu.Unlock()

		s.offline.mu.Lock()
		library.reporting = false
		s.reportOfflinePlaysLocked(library)
		s.offline.mu.Unlock()
	}()
}
