package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songsearch"
)

type Service struct {
	cfg                       *config.Manager
	onUpdate                  func(string)
	onMutation                func(string)
	remoteObjectExists        func(context.Context, string, string) (bool, error)
	remoteObjectReader        func(context.Context, string) ([]byte, error)
	remoteObjectDeletionQueue func(context.Context, string, []string) error
	mu                        sync.Mutex
	root                      *Root
	db                        *cache.DB
	activeKey                 string
	rotationCached            bool
	rotationState             model.RotationState

	songsMu              sync.Mutex
	songsCacheDB         *cache.DB
	songsCache           []librarySongEntry
	songsCacheGeneration uint64
}

type librarySongEntry struct {
	song     model.Song
	document songsearch.Document
}

func NewService(cfg *config.Manager) (*Service, error) {
	if cfg == nil {
		return nil, errors.New("config manager is required")
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) SetUpdateHook(hook func(string))   { s.onUpdate = hook }
func (s *Service) SetMutationHook(hook func(string)) { s.onMutation = hook }
func (s *Service) SetRemoteObjectExistsHook(hook func(context.Context, string, string) (bool, error)) {
	s.remoteObjectExists = hook
}
func (s *Service) SetRemoteObjectReader(read func(context.Context, string) ([]byte, error)) {
	s.remoteObjectReader = read
}
func (s *Service) SetRemoteObjectDeletionQueue(queue func(context.Context, string, []string) error) {
	s.remoteObjectDeletionQueue = queue
}
func (s *Service) notifyMutation(libraryID string) {
	s.InvalidateSongsCache()
	if s.onMutation != nil {
		s.onMutation(libraryID)
	}
}

// InvalidateSongsCache drops the active library's in-memory song snapshot.
func (s *Service) InvalidateSongsCache() {
	s.songsMu.Lock()
	s.songsCacheDB = nil
	s.songsCache = nil
	s.songsCacheGeneration++
	s.songsMu.Unlock()
}
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotationCached = false
	s.rotationState = model.RotationState{}
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
func (s *Service) publish(reason string) {
	if s.onUpdate != nil {
		s.onUpdate(reason)
	}
}

func canonical(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(p)
	}
	if p, err := filepath.Abs(path); err == nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(path)
}
func displayName(path string) string {
	n := filepath.Base(filepath.Clean(path))
	if n == "." || n == string(filepath.Separator) || n == "" {
		return "OpenKara Library"
	}
	return n
}
func (s *Service) RegistrySnapshot(ctx context.Context) (model.LibraryRegistrySnapshot, error) {
	c := s.cfg.Config()
	snap := model.LibraryRegistrySnapshot{ActiveLibraryID: c.ActiveLibraryID, Libraries: append([]model.RegisteredLibrary(nil), c.Libraries...)}
	if active := c.ActiveLibrary(); active != nil && active.Kind == model.LibraryKindLocal {
		if _, err := os.Stat(active.RootPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				snap.ActiveLibraryUnavailable = &model.ActiveLibraryUnavailable{Path: active.RootPath, Reason: "not_found"}
			} else {
				snap.ActiveLibraryUnavailable = &model.ActiveLibraryUnavailable{Path: active.RootPath, Reason: "not_openable"}
			}
		} else if _, err := OpenRoot(active.RootPath); err != nil {
			snap.ActiveLibraryUnavailable = &model.ActiveLibraryUnavailable{Path: active.RootPath, Reason: "not_openable"}
		}
	}
	return snap, nil
}
func (s *Service) CheckActiveLibraryAvailability(ctx context.Context) (model.LibraryRegistrySnapshot, error) {
	return s.RegistrySnapshot(ctx)
}
func (s *Service) AddLocalLibrary(ctx context.Context, rootPath string) (model.LibraryRegistrySnapshot, error) {
	rootPath = canonical(rootPath)
	if _, err := OpenRoot(rootPath); err != nil {
		if _, err := CreateRoot(rootPath); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	id := config.LibraryIDForPath(rootPath)
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == id {
				c.Libraries[i].RootPath = rootPath
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		lib := model.RegisteredLibrary{Kind: model.LibraryKindLocal, ID: id, DisplayName: displayName(rootPath), RootPath: rootPath}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	s.resetActive()
	return s.RegistrySnapshot(ctx)
}
func (s *Service) SelectLibrary(ctx context.Context, libraryID *string) (model.LibraryRegistrySnapshot, error) {
	if libraryID != nil {
		var selected *model.RegisteredLibrary
		for _, l := range s.cfg.Config().Libraries {
			if l.ID == *libraryID {
				copy := l
				selected = &copy
			}
		}
		if selected == nil {
			return model.LibraryRegistrySnapshot{}, fmt.Errorf("library %s not found", *libraryID)
		}
		rootPath := selected.RootPath
		if selected.Kind == model.LibraryKindRemote || selected.Kind == model.LibraryKindSyncedFolder {
			if selected.CachedDBPath == nil || *selected.CachedDBPath == "" {
				return model.LibraryRegistrySnapshot{}, errors.New("remote repository is missing a cached working copy")
			}
			if selected.Kind == model.LibraryKindRemote {
				rootPath = filepath.Dir(*selected.CachedDBPath)
			}
		}
		if _, err := OpenRoot(rootPath); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	if err := s.cfg.Update(func(c *config.AppConfig) { c.ActiveLibraryID = libraryID }); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	s.resetActive()
	return s.RegistrySnapshot(ctx)
}
func (s *Service) RenameLibrary(ctx context.Context, libraryID, display string) (model.LibraryRegistrySnapshot, error) {
	found := false
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == libraryID {
				c.Libraries[i].DisplayName = display
				found = true
			}
		}
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if !found {
		return model.LibraryRegistrySnapshot{}, fmt.Errorf("library %s not found", libraryID)
	}
	return s.RegistrySnapshot(ctx)
}
func (s *Service) DeleteLibrary(ctx context.Context, libraryID string, deleteFiles bool) (model.DeleteLibraryResult, error) {
	var victim *model.RegisteredLibrary
	cfg := s.cfg.Config()
	for i := range cfg.Libraries {
		if cfg.Libraries[i].ID == libraryID {
			v := cfg.Libraries[i]
			victim = &v
		}
	}
	if victim == nil {
		return model.DeleteLibraryResult{}, fmt.Errorf("library %s not found", libraryID)
	}
	if victim.Kind == model.LibraryKindRemote || victim.Kind == model.LibraryKindSyncedFolder {
		return model.DeleteLibraryResult{}, errors.New("remote library deletion is handled by the remote service")
	}
	if deleteFiles && victim.RootPath != "" {
		if err := os.RemoveAll(victim.RootPath); err != nil {
			return model.DeleteLibraryResult{}, err
		}
	}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		out := c.Libraries[:0]
		for _, l := range c.Libraries {
			if l.ID != libraryID {
				out = append(out, l)
			}
		}
		c.Libraries = out
		if c.ActiveLibraryID != nil && *c.ActiveLibraryID == libraryID {
			c.ActiveLibraryID = nil
			if len(out) > 0 {
				c.ActiveLibraryID = &out[0].ID
			}
		}
	}); err != nil {
		return model.DeleteLibraryResult{}, err
	}
	s.resetActive()
	snap, err := s.RegistrySnapshot(ctx)
	return model.DeleteLibraryResult{Registry: snap}, err
}
func (s *Service) clearActiveLocked() {
	if s.db != nil {
		_ = s.db.Close()
	}
	s.root, s.db, s.activeKey = nil, nil, ""
	s.rotationCached = false
	s.rotationState = model.RotationState{}
	s.InvalidateSongsCache()
}
func (s *Service) CloseActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
	s.rotationCached = false
	s.rotationState = model.RotationState{}
}
func (s *Service) resetActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearActiveLocked()
}

func (s *Service) OpenActive() error {
	_, _, err := s.active()
	return err
}

// ActiveLibraryDatabase returns the live database handle for the active
// library. Callers must not close it; the library service owns its lifecycle.
func (s *Service) ActiveLibraryDatabase() (*cache.DB, string, error) {
	root, db, _, err := s.activeWithLibrary()
	if err != nil {
		return nil, "", err
	}
	return db, root.Path(), nil
}

func (s *Service) active() (root *Root, db *cache.DB, err error) {
	root, db, _, err = s.activeWithID()
	return root, db, err
}

func (s *Service) activeWithID() (root *Root, db *cache.DB, libraryID string, err error) {
	root, db, library, err := s.activeWithLibrary()
	if err != nil {
		return nil, nil, "", err
	}
	return root, db, library.ID, nil
}

func (s *Service) activeWithLibrary() (root *Root, db *cache.DB, library model.RegisteredLibrary, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg.Config()
	active := c.ActiveLibrary()
	if active == nil {
		s.clearActiveLocked()
		return nil, nil, model.RegisteredLibrary{}, &model.CommandError{Code: model.ErrLibraryUnavailable, Message: "no active library", Retryable: false, Fallback: model.FallbackShowEmptyState}
	}
	rootPath := active.RootPath
	dbPath := ""
	if active.Kind == model.LibraryKindRemote || active.Kind == model.LibraryKindSyncedFolder {
		if active.CachedDBPath == nil || *active.CachedDBPath == "" {
			s.clearActiveLocked()
			return nil, nil, model.RegisteredLibrary{}, &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: "remote repository is missing a cached working copy", Retryable: true, Fallback: model.FallbackShowEmptyState}
		}
		dbPath = *active.CachedDBPath
		if active.Kind == model.LibraryKindRemote {
			rootPath = filepath.Dir(dbPath)
		}
	}
	key := active.ID + "\x00" + string(active.Kind) + "\x00" + rootPath + "\x00" + dbPath
	if s.db != nil && s.root != nil && s.activeKey == key {
		return s.root, s.db, *active, nil
	}
	s.clearActiveLocked()
	root, err = OpenRoot(rootPath)
	if err == nil && dbPath != "" {
		root.dbPath = dbPath
	}
	if err != nil {
		code := model.ErrLibraryUnavailable
		if active.Kind == model.LibraryKindRemote || active.Kind == model.LibraryKindSyncedFolder {
			code = model.ErrRemoteRepositoryUnavailable
		}
		return nil, nil, model.RegisteredLibrary{}, &model.CommandError{Code: code, Message: err.Error(), Retryable: active.Kind == model.LibraryKindRemote, Fallback: model.FallbackShowEmptyState}
	}
	db, err = cache.Open(root.DBPath())
	if err != nil {
		return nil, nil, model.RegisteredLibrary{}, &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}
	}
	openedLibraryID := active.ID
	db.SetMutationHook(func() { s.notifyMutation(openedLibraryID) })
	if err := migrateCoverArtOut(root, db); err != nil {
		_ = db.Close()
		return nil, nil, model.RegisteredLibrary{}, &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}
	}
	s.root, s.db, s.activeKey = root, db, key
	return root, db, *active, nil
}

// migrateCoverArtOut writes the covers an older library kept in its database
// to artwork/ files. Covers that do not decode are dropped; write failures
// stop the migration so no cover is lost.
func migrateCoverArtOut(root *Root, db *cache.DB) error {
	ctx := context.Background()
	_, err := db.MigrateCoverArtOut(ctx, func(cover []byte) (*string, *string, error) {
		d, err := GenerateArtworkDerivatives(root, cover)
		if errors.Is(err, ErrInvalidCoverArt) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		return &d.ThumbPath, &d.PreviewPath, nil
	})
	return err
}

var supportedImportExtensions = map[string]bool{"mp3": true, "flac": true, "wav": true, "ogg": true, "m4a": true, "aac": true, "wma": true, "opus": true, "aiff": true, "aif": true, "cdg": true, "zip": true, "lrc": true, "ttml": true, "lys": true}

func displayAudioFormat(ext string) string {
	switch strings.ToLower(ext) {
	case "mp3":
		return "MP3"
	case "flac":
		return "FLAC"
	case "wav", "wave":
		return "WAV"
	case "ogg":
		return "OGG"
	case "aac", "m4a":
		return "AAC/M4A"
	case "opus":
		return "Opus"
	case "aiff", "aif":
		return "AIFF"
	default:
		return ext
	}
}

func (s *Service) SongMediaPath(ctx context.Context, songHash string) (string, error) {
	_, db, err := s.active()
	if err != nil {
		return "", err
	}
	var path sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT file_path FROM songs WHERE hash = ?`, songHash).Scan(&path); err != nil {
		return "", err
	}
	if !path.Valid {
		return "", os.ErrNotExist
	}
	return path.String, nil
}

func (s *Service) RevealTargets(ctx context.Context, songID string) (model.RevealTargets, error) {
	root, db, err := s.active()
	if err != nil {
		return model.RevealTargets{}, err
	}
	song, err := db.GetSong(ctx, songID)
	if err != nil {
		return model.RevealTargets{}, err
	}
	if song == nil {
		return model.RevealTargets{}, os.ErrNotExist
	}
	var out model.RevealTargets
	if song.FilePath != nil && *song.FilePath != "" {
		absolute := root.Resolve(*song.FilePath)
		out.SongFile.Path = &absolute
		_, err := os.Stat(absolute)
		out.SongFile.Available = err == nil
	}
	stems := filepath.Join(root.Path(), "stems", songID)
	out.Stems.Path = &stems
	_, err = os.Stat(stems)
	out.Stems.Available = err == nil
	return out, nil
}

func (s *Service) GetSong(ctx context.Context, hash string) (*model.Song, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	song, err := db.GetSong(ctx, hash)
	if err != nil || song == nil {
		return nil, err
	}
	absolutizeSongArtwork(root, song)
	return song, nil
}
func (s *Service) songEntries(ctx context.Context, root *Root, db *cache.DB) ([]librarySongEntry, error) {
	s.songsMu.Lock()
	if s.songsCacheDB == db {
		entries := s.songsCache
		s.songsMu.Unlock()
		return entries, nil
	}
	generation := s.songsCacheGeneration
	s.songsMu.Unlock()

	songs, err := db.ListSongs(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]librarySongEntry, len(songs))
	for i := range songs {
		absolutizeSongArtwork(root, &songs[i])
		entries[i] = librarySongEntry{song: songs[i], document: songsearch.NewDocument(songs[i])}
	}

	s.songsMu.Lock()
	if generation == s.songsCacheGeneration {
		s.songsCacheDB = db
		s.songsCache = entries
	}
	s.songsMu.Unlock()
	return entries, nil
}

func entrySongs(entries []librarySongEntry) []model.Song {
	songs := make([]model.Song, len(entries))
	for i := range entries {
		songs[i] = entries[i].song
	}
	return songs
}

func (s *Service) ListSongs(ctx context.Context) ([]model.Song, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	entries, err := s.songEntries(ctx, root, db)
	if err != nil {
		return nil, err
	}
	return entrySongs(entries), nil
}

func (s *Service) SearchLibrary(ctx context.Context, rawQuery string) ([]model.Song, error) {
	root, db, err := s.active()
	if err != nil {
		return nil, err
	}
	entries, err := s.songEntries(ctx, root, db)
	if err != nil {
		return nil, err
	}
	query := songsearch.ParseQuery(rawQuery)
	if query.Empty() {
		return entrySongs(entries), nil
	}
	type hit struct {
		song model.Song
		rank int
	}
	matches := make([]hit, 0, len(entries))
	for i := range entries {
		if entries[i].document.Matches(query) {
			matches = append(matches, hit{song: entries[i].song, rank: entries[i].document.Rank(query)})
		}
	}
	slices.SortStableFunc(matches, func(a, b hit) int { return a.rank - b.rank })
	songs := make([]model.Song, len(matches))
	for i := range matches {
		songs[i] = matches[i].song
	}
	return songs, nil
}

func (s *Service) finishSongUpdate(ctx context.Context, db *cache.DB, err error) error {
	if err == nil {
		err = db.RecordMutation(ctx)
	}
	if err == nil {
		s.publish("metadata")
	}
	return err
}
func (s *Service) countedSongUpdate(ctx context.Context, update func(*cache.DB) (int64, error)) error {
	return s.withDBErr(func(db *cache.DB) error {
		n, err := update(db)
		if err == nil && n == 0 {
			err = sql.ErrNoRows
		}
		return s.finishSongUpdate(ctx, db, err)
	})
}
func (s *Service) UpdateSongMetadata(ctx context.Context, id string, title, artist *string) error {
	return s.withDBErr(func(db *cache.DB) error {
		return s.finishSongUpdate(ctx, db, db.UpdateSongTitleArtist(ctx, id, title, artist))
	})
}
func (s *Service) SetSongInstrumental(ctx context.Context, id string, v bool) error {
	return s.countedSongUpdate(ctx, func(db *cache.DB) (int64, error) { return db.UpdateSongInstrumental(ctx, id, v) })
}
func (s *Service) SetSongLanguage(ctx context.Context, id string, language *string) error {
	return s.countedSongUpdate(ctx, func(db *cache.DB) (int64, error) { return db.UpdateSongLanguage(ctx, id, language) })
}
func (s *Service) SetSongsInstrumental(ctx context.Context, ids []string, v bool) error {
	if len(ids) == 0 {
		return nil
	}
	return s.countedSongUpdate(ctx, func(db *cache.DB) (int64, error) { return db.UpdateSongsInstrumental(ctx, ids, v) })
}
func (s *Service) SetSongsLanguage(ctx context.Context, ids []string, language *string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.countedSongUpdate(ctx, func(db *cache.DB) (int64, error) { return db.UpdateSongsLanguage(ctx, ids, language) })
}

func (s *Service) CopyDebugLogs(ctx context.Context) (string, error) {
	dir, err := config.LogDir()
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", errors.New("debug log directory does not exist")
	}
	return latestDiagnosticLog(dir)
}

func withDB[T any](s *Service, fn func(*cache.DB) (T, error)) (T, error) {
	var zero T
	_, db, err := s.active()
	if err != nil {
		return zero, err
	}
	return fn(db)
}
func (s *Service) withDBErr(fn func(*cache.DB) error) error {
	_, db, err := s.active()
	if err != nil {
		return err
	}
	return fn(db)
}
