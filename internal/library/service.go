package library

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.LibraryService = (*Service)(nil)

type Service struct {
	cfg       *config.Manager
	bus       *events.Bus
	mu        sync.Mutex
	root      *Root
	db        *cache.DB
	activeKey string
}

func NewService(cfg *config.Manager, bus *events.Bus) (*Service, error) {
	if cfg == nil {
		return nil, errors.New("config manager is required")
	}
	if bus == nil {
		bus = events.NewBus()
	}
	return &Service{cfg: cfg, bus: bus}, nil
}
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
func (s *Service) publish(reason string) {
	events.Publish(s.bus, events.LibraryUpdated, events.LibraryUpdatedEvent{Reason: reason})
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
func cloneLibraries(in []model.RegisteredLibrary) []model.RegisteredLibrary {
	return append([]model.RegisteredLibrary(nil), in...)
}

func (s *Service) RegistrySnapshot(ctx context.Context) (model.LibraryRegistrySnapshot, error) {
	c := s.cfg.Config()
	snap := model.LibraryRegistrySnapshot{ActiveLibraryID: c.ActiveLibraryID, Libraries: cloneLibraries(c.Libraries)}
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
		found := false
		for _, l := range s.cfg.Config().Libraries {
			if l.ID == *libraryID {
				found = true
			}
		}
		if !found {
			return model.LibraryRegistrySnapshot{}, fmt.Errorf("library %s not found", *libraryID)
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
	if victim.Kind == model.LibraryKindRemote {
		return model.DeleteLibraryResult{}, errors.New("remote library deletion is handled by the remote service")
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
	if deleteFiles && victim.RootPath != "" {
		if err := os.RemoveAll(victim.RootPath); err != nil {
			return model.DeleteLibraryResult{}, err
		}
	}
	snap, err := s.RegistrySnapshot(ctx)
	return model.DeleteLibraryResult{Registry: snap}, err
}
func (s *Service) resetActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
	}
	s.db = nil
	s.root = nil
	s.activeKey = ""
}

func (s *Service) OpenActive() error {
	_, _, err := s.active()
	return err
}

func (s *Service) active() (root *Root, db *cache.DB, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg.Config()
	active := c.ActiveLibrary()
	if active == nil {
		if s.db != nil {
			_ = s.db.Close()
		}
		s.root, s.db, s.activeKey = nil, nil, ""
		return nil, nil, &model.CommandError{Code: model.ErrLibraryUnavailable, Message: "no active library", Retryable: false, Fallback: model.FallbackShowEmptyState}
	}
	rootPath := active.RootPath
	if active.Kind == model.LibraryKindRemote {
		if active.CachedDBPath == nil || *active.CachedDBPath == "" {
			if s.db != nil {
				_ = s.db.Close()
			}
			s.root, s.db, s.activeKey = nil, nil, ""
			return nil, nil, &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: "remote repository is missing a cached working copy", Retryable: true, Fallback: model.FallbackShowEmptyState}
		}
		rootPath = filepath.Dir(*active.CachedDBPath)
	}
	key := string(active.Kind) + "\x00" + rootPath
	if s.db != nil && s.root != nil && s.activeKey == key {
		return s.root, s.db, nil
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	s.root, s.db, s.activeKey = nil, nil, ""
	root, err = OpenRoot(rootPath)
	if err != nil {
		code := model.ErrLibraryUnavailable
		if active.Kind == model.LibraryKindRemote {
			code = model.ErrRemoteRepositoryUnavailable
		}
		return nil, nil, &model.CommandError{Code: code, Message: err.Error(), Retryable: active.Kind == model.LibraryKindRemote, Fallback: model.FallbackShowEmptyState}
	}
	db, err = cache.Open(root.DBPath())
	if err != nil {
		return nil, nil, &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}
	}
	s.root, s.db, s.activeKey = root, db, key
	return root, db, nil
}

var supportedImportExtensions = map[string]bool{"mp3": true, "flac": true, "wav": true, "ogg": true, "m4a": true, "aac": true, "wma": true, "opus": true, "aiff": true, "aif": true, "cdg": true, "zip": true, "lrc": true, "ttml": true, "lys": true}

func (s *Service) ExpandImportPaths(ctx context.Context, raw []string) (model.ExpandedImportPaths, error) {
	seen := map[string]bool{}
	var paths []string
	songCount := 0
	add := func(p string) {
		ext := extOf(p)
		if !supportedImportExtensions[ext] || ext == "bin" {
			return
		}
		if ext != "cdg" && ext != "lrc" {
			songCount++
		}
		paths = append(paths, p)
	}
	var walk func(string, int)
	walk = func(p string, depth int) {
		if seen[p] {
			return
		}
		seen[p] = true
		st, err := os.Stat(p)
		if err != nil {
			return
		}
		if st.IsDir() {
			if depth > 3 {
				return
			}
			entries, err := os.ReadDir(p)
			if err != nil {
				return
			}
			for _, e := range entries {
				child := filepath.Join(p, e.Name())
				if e.IsDir() {
					if depth < 3 {
						walk(child, depth+1)
					}
				} else if e.Type().IsRegular() {
					add(child)
				}
			}
			return
		}
		if st.Mode().IsRegular() {
			add(p)
		}
	}
	for _, p := range raw {
		walk(p, 0)
	}
	sort.Strings(paths)
	return model.ExpandedImportPaths{Paths: paths, SongCount: songCount}, nil
}
func (s *Service) ImportCandidateDetails(ctx context.Context, paths []string) ([]model.ImportCandidateDetails, error) {
	out := make([]model.ImportCandidateDetails, 0, len(paths))
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		m, _ := readMetadata(p)
		d := model.ImportCandidateDetails{Path: p, Format: extOf(p), BitRateBps: m.BitRate, FileSizeBytes: uint64(st.Size())}
		if m.DurationMS > 0 {
			v := m.DurationMS
			d.DurationMS = &v
		}
		out = append(out, d)
	}
	return out, nil
}

func classify(paths []string) (audio, cdgs, zips []string) {
	for _, p := range paths {
		switch extOf(p) {
		case "cdg":
			cdgs = append(cdgs, p)
		case "zip":
			zips = append(zips, p)
		case "lrc", "ttml", "lys":
		default:
			audio = append(audio, p)
		}
	}
	return
}
func cdgLookup(cdgs []string) map[string][]string {
	m := map[string][]string{}
	for _, p := range cdgs {
		stem := strings.ToLower(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)))
		m[stem] = append(m[stem], p)
	}
	return m
}
func matchCDG(audio string, lookup map[string][]string, explicit map[string]string, skip []string) *string {
	for _, s := range skip {
		if s == audio {
			return nil
		}
	}
	if explicit != nil {
		if p, ok := explicit[audio]; ok {
			return &p
		}
	}
	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(audio), filepath.Ext(audio)))
	if c := lookup[stem]; len(c) == 1 {
		return &c[0]
	} else if len(c) > 1 {
		return nil
	}
	sibling := strings.TrimSuffix(audio, filepath.Ext(audio)) + ".cdg"
	if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
		return &sibling
	}
	return nil
}
func copyAtomic(src, dst string) error {
	ss, err := os.Stat(src)
	if err != nil {
		return err
	}
	if ds, err := os.Stat(dst); err == nil && ds.Mode().IsRegular() && ds.Size() == ss.Size() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", dst, time.Now().UnixNano())
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	in.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		os.Remove(tmp)
		return firstErr(copyErr, syncErr, closeErr)
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

type zipAsset struct {
	audio, cdg []byte
	ext, stem  string
}

func inspectMediaGZip(path string) (*zipAsset, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var af, cf *zip.File
	audioExts := map[string]bool{"mp3": true, "flac": true, "wav": true, "ogg": true, "m4a": true, "aac": true, "wma": true}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		ext := extOf(base)
		stem := strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
		if ext == "cdg" {
			if cf != nil {
				return nil, errors.New("zip contains multiple CDG files")
			}
			cf = f
		} else if audioExts[ext] {
			if af != nil {
				return nil, errors.New("zip contains multiple audio files")
			}
			af = f
		} else {
			continue
		}
		_ = stem
	}
	if af == nil || cf == nil {
		return nil, errors.New("zip does not contain exactly one audio file and one CDG")
	}
	astem := strings.ToLower(strings.TrimSuffix(filepath.Base(af.Name), filepath.Ext(af.Name)))
	cstem := strings.ToLower(strings.TrimSuffix(filepath.Base(cf.Name), filepath.Ext(cf.Name)))
	if astem != cstem {
		return nil, errors.New("audio and CDG stems do not match")
	}
	read := func(f *zip.File) ([]byte, error) {
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		defer r.Close()
		return io.ReadAll(r)
	}
	a, e := read(af)
	if e != nil {
		return nil, e
	}
	c, e := read(cf)
	if e != nil {
		return nil, e
	}
	return &zipAsset{audio: a, cdg: c, ext: extOf(af.Name), stem: strings.TrimSuffix(filepath.Base(af.Name), filepath.Ext(af.Name))}, nil
}

func commandFailure(path string, err error) model.ImportFailure {
	return model.ImportFailure{Path: path, Error: &model.CommandError{Code: model.ErrMediaReadFailed, Message: err.Error(), Retryable: false, Fallback: model.FallbackReimportSong}}
}

func lyricsSidecarForAudio(audioPath string) (raw, source string, ok bool) {
	stem := strings.TrimSuffix(audioPath, filepath.Ext(audioPath))
	for _, candidate := range []struct{ ext, source string }{{"ttml", "sidecar_ttml"}, {"lys", "sidecar_lys"}, {"lrc", "sidecar"}} {
		b, err := os.ReadFile(stem + "." + candidate.ext)
		if err != nil {
			continue
		}
		if text := strings.TrimSpace(string(b)); text != "" {
			return text, candidate.source, true
		}
	}
	return "", "", false
}

func absolutizeArtworkPath(root *Root, path *string) *string {
	if path == nil || *path == "" || filepath.IsAbs(*path) {
		return path
	}
	absolute := root.Resolve(*path)
	return &absolute
}

func absolutizeSongArtwork(root *Root, song *model.Song) {
	song.ArtworkThumbPath = absolutizeArtworkPath(root, song.ArtworkThumbPath)
	if song.ArtworkPreviewPath != "" && !filepath.IsAbs(song.ArtworkPreviewPath) {
		song.ArtworkPreviewPath = root.Resolve(song.ArtworkPreviewPath)
	}
}

func absolutizeSongsArtwork(root *Root, songs []model.Song) {
	for i := range songs {
		absolutizeSongArtwork(root, &songs[i])
	}
}
func (s *Service) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	root, db, err := s.active()
	if err != nil {
		return model.ImportSongsResult{}, err
	}
	expanded, err := s.ExpandImportPaths(ctx, paths)
	if err != nil {
		return model.ImportSongsResult{}, err
	}
	paths = expanded.Paths
	audio, cdgs, zips := classify(paths)
	lookup := cdgLookup(cdgs)
	consumed := map[string]bool{}
	res := model.ImportSongsResult{Imported: []model.Song{}, Failed: []model.ImportFailure{}}
	persist := func(song *model.Song, source string) {
		var thumb, preview *string
		if song.CoverArt != nil {
			if d, e := GenerateArtworkDerivatives(root, song.CoverArt); e == nil {
				song.ArtworkThumbPath = &d.ThumbPath
				song.ArtworkPreviewPath = d.PreviewPath
				thumb, preview = &d.ThumbPath, &d.PreviewPath
			}
		}
		if err := db.UpsertSong(ctx, song); err != nil {
			res.Failed = append(res.Failed, commandFailure(source, err))
		} else {
			if thumb != nil || preview != nil {
				_ = db.UpdateArtworkDerivativePaths(ctx, song.Hash, thumb, preview)
			}
			if raw, sidecarSource, ok := lyricsSidecarForAudio(source); ok {
				if existing, err := db.GetLyrics(ctx, song.Hash); err == nil && existing == nil {
					_ = db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: song.Hash, LRC: raw, Source: sidecarSource, FetchedAt: time.Now().Unix()})
				}
			}
			_ = db.RecordRemotePublish(ctx, []string{song.Hash}, false)
			returned := *song
			absolutizeSongArtwork(root, &returned)
			res.Imported = append(res.Imported, returned)
			s.extractEmbeddedLyrics(ctx, root, db, song)
		}
	}
	for _, z := range zips {
		asset, err := inspectMediaGZip(z)
		if err != nil {
			res.Failed = append(res.Failed, commandFailure(z, err))
			continue
		}
		m, _ := readMetadataBytes(asset.audio, asset.ext)
		hash := MediaGHash(asset.audio, asset.cdg)
		title := m.Title
		if title == nil {
			title = &asset.stem
		}
		kind := model.MediaGZip
		song := model.Song{Hash: hash, FilePath: sptr("media-g/" + hash + ".zip"), MediaGContainer: &kind, AudioSourceKind: model.AudioSourceOriginal, Title: title, Artist: m.Artist, Album: m.Album, DurationMS: m.DurationMS, CoverArt: m.CoverArt, HasCoverArt: m.CoverArt != nil, ImportedAt: time.Now().Unix(), OriginalExt: &asset.ext}
		if err := copyAtomic(z, root.MediaGZipPath(hash)); err != nil {
			res.Failed = append(res.Failed, commandFailure(z, err))
			continue
		}
		persist(&song, z)
	}
	for _, a := range audio {
		cdg := matchCDG(a, lookup, options.ExplicitCdgByAudioPath, options.SkipCdgForAudioPaths)
		m, err := readMetadata(a)
		if err != nil {
			res.Failed = append(res.Failed, commandFailure(a, err))
			continue
		}
		ext := extOf(a)
		title := m.Title
		if title == nil {
			v := strings.TrimSuffix(filepath.Base(a), filepath.Ext(a))
			title = &v
		}
		if cdg != nil {
			consumed[*cdg] = true
			ab, err := os.ReadFile(a)
			if err != nil {
				res.Failed = append(res.Failed, commandFailure(a, err))
				continue
			}
			cb, err := os.ReadFile(*cdg)
			if err != nil {
				res.Failed = append(res.Failed, commandFailure(a, err))
				continue
			}
			hash := MediaGHash(ab, cb)
			kind := model.MediaGPaired
			song := model.Song{Hash: hash, FilePath: sptr("media-g/" + hash + "." + ext), CdgPath: sptr("media-g/" + hash + ".cdg"), MediaGContainer: &kind, AudioSourceKind: model.AudioSourceOriginal, Title: title, Artist: m.Artist, Album: m.Album, DurationMS: m.DurationMS, CoverArt: m.CoverArt, HasCoverArt: m.CoverArt != nil, ImportedAt: time.Now().Unix(), OriginalExt: &ext}
			if err = copyAtomic(a, root.MediaGAudioPath(hash, ext)); err == nil {
				err = copyAtomic(*cdg, root.MediaGCDGPath(hash))
			}
			if err != nil {
				res.Failed = append(res.Failed, commandFailure(a, err))
				continue
			}
			persist(&song, a)
			continue
		}
		hash, err := SHA256File(a)
		if err != nil {
			res.Failed = append(res.Failed, commandFailure(a, err))
			continue
		}
		song := model.Song{Hash: hash, FilePath: sptr("media/" + hash + "." + ext), AudioSourceKind: model.AudioSourceOriginal, Title: title, Artist: m.Artist, Album: m.Album, DurationMS: m.DurationMS, CoverArt: m.CoverArt, HasCoverArt: m.CoverArt != nil, ImportedAt: time.Now().Unix(), OriginalExt: &ext}
		if err := copyAtomic(a, root.MediaPath(hash, ext)); err != nil {
			res.Failed = append(res.Failed, commandFailure(a, err))
			continue
		}
		persist(&song, a)
	}
	for _, c := range cdgs {
		if !consumed[c] {
			res.Failed = append(res.Failed, commandFailure(c, fmt.Errorf("standalone .cdg file %s does not have a matching audio track", c)))
		}
	}
	if len(res.Imported) > 0 {
		s.publish("import")
	}
	return res, nil
}
func (s *Service) extractEmbeddedLyrics(ctx context.Context, root *Root, db *cache.DB, song *model.Song) {
	if existing, err := db.GetLyrics(ctx, song.Hash); err == nil && existing != nil {
		return
	}
	if song.FilePath == nil {
		return
	}
	var m mediaMetadata
	var err error
	if song.IsMediaGZip() {
		var asset *zipAsset
		asset, err = inspectMediaGZip(root.Resolve(*song.FilePath))
		if err == nil {
			m, err = readMetadataBytes(asset.audio, asset.ext)
		}
	} else {
		m, err = readMetadata(root.Resolve(*song.FilePath))
	}
	if err != nil || strings.TrimSpace(m.Lyrics) == "" {
		return
	}
	now := time.Now().Unix()
	_ = db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: song.Hash, LRC: m.Lyrics, Source: "embedded", FetchedAt: now})
}

func (s *Service) ListSongs(ctx context.Context) ([]model.Song, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	songs, err := db.ListSongs(ctx)
	absolutizeSongsArtwork(root, songs)
	return songs, err
}
func (s *Service) SearchLibrary(ctx context.Context, query string) ([]model.Song, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	songs, err := db.SearchSongs(ctx, query)
	absolutizeSongsArtwork(root, songs)
	return songs, err
}
func (s *Service) UpdateSongMetadata(ctx context.Context, id string, title, artist *string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.UpdateSongTitleArtist(ctx, id, title, artist); err != nil {
		return err
	}
	if err := db.RecordRemotePublish(ctx, []string{id}, false); err != nil {
		return err
	}
	s.publish("metadata")
	return nil
}
func (s *Service) SetSongInstrumental(ctx context.Context, id string, v bool) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	n, err := db.UpdateSongInstrumental(ctx, id, v)
	if err == nil && n == 0 {
		err = sql.ErrNoRows
	}
	if err == nil {
		err = db.RecordRemotePublish(ctx, []string{id}, false)
	}
	if err == nil {
		s.publish("metadata")
	}
	return err
}
func (s *Service) SetSongLanguage(ctx context.Context, id string, language *string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	n, err := db.UpdateSongLanguage(ctx, id, language)
	if err == nil && n == 0 {
		err = sql.ErrNoRows
	}
	if err == nil {
		err = db.RecordRemotePublish(ctx, []string{id}, false)
	}
	if err == nil {
		s.publish("metadata")
	}
	return err
}
func (s *Service) SetSongsInstrumental(ctx context.Context, ids []string, v bool) error {
	for _, id := range ids {
		if err := s.SetSongInstrumental(ctx, id, v); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) SetSongsLanguage(ctx context.Context, ids []string, language *string) error {
	for _, id := range ids {
		if err := s.SetSongLanguage(ctx, id, language); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) CoverArt(ctx context.Context, id string, size model.CoverArtSize) ([]byte, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	rec, err := db.GetArtworkRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, &model.CommandError{Code: model.ErrSongNotFound, Message: "song not found", Fallback: model.FallbackRefreshLibrary}
	}
	if len(rec.CoverArt) == 0 {
		return nil, nil
	}
	if size == model.CoverArtOriginal {
		return rec.CoverArt, nil
	}
	var rel *string
	if size == model.CoverArtThumb {
		rel = rec.ArtworkThumbPath
	} else {
		rel = rec.ArtworkPreviewPath
	}
	if rel != nil {
		if b, err := os.ReadFile(root.Resolve(*rel)); err == nil {
			return b, nil
		}
	}
	d, err := GenerateArtworkDerivatives(root, rec.CoverArt)
	if err != nil {
		return rec.CoverArt, nil
	}
	if ok, _ := db.UpdateArtworkDerivativePathsIfCoverMatches(ctx, id, &d.ThumbPath, &d.PreviewPath, rec.CoverArt); !ok {
		return rec.CoverArt, nil
	} else {
		_ = db.RecordRemotePublish(ctx, []string{id}, false)
	}
	if size == model.CoverArtThumb {
		return os.ReadFile(root.Resolve(d.ThumbPath))
	}
	return os.ReadFile(root.Resolve(d.PreviewPath))
}
func (s *Service) ExtractEmbeddedCoverArt(ctx context.Context, id string) ([]model.Song, error) {
	root, db, e := s.active()
	if e != nil {
		return nil, e
	}
	song, err := db.GetSong(ctx, id)
	if err != nil {
		return nil, err
	}
	if song == nil || song.FilePath == nil {
		return nil, errors.New("song not found")
	}
	var m mediaMetadata
	if song.IsMediaGZip() {
		asset, err := inspectMediaGZip(root.Resolve(*song.FilePath))
		if err != nil {
			return nil, err
		}
		m, _ = readMetadataBytes(asset.audio, asset.ext)
	} else {
		m, err = readMetadata(root.Resolve(*song.FilePath))
		if err != nil {
			return nil, err
		}
	}
	if len(m.CoverArt) == 0 {
		return nil, errors.New("no embedded cover art")
	}
	d, _ := GenerateArtworkDerivatives(root, m.CoverArt)
	var thumb, preview *string
	if d != nil {
		thumb, preview = &d.ThumbPath, &d.PreviewPath
	}
	oldT, oldP, err := db.ReplaceCoverArtAndDerivatives(ctx, id, m.CoverArt, thumb, preview)
	if err != nil {
		return nil, err
	}
	for _, p := range []*string{oldT, oldP} {
		if p != nil {
			n, _ := db.CountArtworkPathReferences(ctx, *p)
			_ = DeleteArtworkIfUnreferenced(root, *p, n > 0)
		}
	}
	_ = db.RecordRemotePublish(ctx, []string{id}, false)
	s.publish("cover_art")
	songs, err := db.ListSongs(ctx)
	absolutizeSongsArtwork(root, songs)
	return songs, err
}
func (s *Service) SongProperties(ctx context.Context, id string) (model.SongProperties, error) {
	root, db, e := s.active()
	if e != nil {
		return model.SongProperties{}, e
	}
	song, err := db.GetSong(ctx, id)
	if err != nil {
		return model.SongProperties{}, err
	}
	if song == nil || song.FilePath == nil {
		return model.SongProperties{}, sql.ErrNoRows
	}
	path := root.Resolve(*song.FilePath)
	st, err := os.Stat(path)
	if err != nil {
		return model.SongProperties{}, err
	}
	var m mediaMetadata
	if song.IsMediaGZip() {
		asset, e := inspectMediaGZip(path)
		if e == nil {
			m, _ = readMetadataBytes(asset.audio, asset.ext)
		}
	} else {
		m, _ = readMetadata(path)
	}
	format := ""
	if song.OriginalExt != nil {
		format = *song.OriginalExt
	}
	return model.SongProperties{Format: format, SampleRateHz: m.SampleRate, Channels: m.Channels, BitRateBps: m.BitRate, FileSizeBytes: uint64(st.Size()), DurationMS: song.DurationMS, Hash: song.Hash}, nil
}
func (s *Service) RevealSong(ctx context.Context, id string) error {
	root, db, e := s.active()
	if e != nil {
		return e
	}
	song, err := db.GetSong(ctx, id)
	if err != nil {
		return err
	}
	if song == nil || song.FilePath == nil {
		return sql.ErrNoRows
	}
	path := root.Resolve(*song.FilePath)
	if runtime.GOOS == "darwin" {
		return startProcess("open", "-R", path)
	}
	if runtime.GOOS == "windows" {
		return startProcess("explorer", "/select,", path)
	}
	return startProcess("xdg-open", filepath.Dir(path))
}
func startProcess(name string, args ...string) error { return execCommand(name, args...) }

var execCommand = func(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	return cmd.Start()
}

func (s *Service) DeleteSongs(ctx context.Context, ids []string) (model.DeleteSongsResult, error) {
	root, db, e := s.active()
	if e != nil {
		return model.DeleteSongsResult{}, e
	}
	res := model.DeleteSongsResult{DeletedSongIDs: []string{}, Failed: []model.DeleteSongsFailure{}}
	for _, id := range ids {
		song, err := db.GetSong(ctx, id)
		if err != nil || song == nil {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrSongNotFound, Message: "song not found", Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		art, _ := db.GetArtworkRecord(ctx, id)
		if song.FilePath != nil {
			_ = os.Remove(root.Resolve(*song.FilePath))
		}
		if song.CdgPath != nil {
			_ = os.Remove(root.Resolve(*song.CdgPath))
		}
		if err := db.DeleteSongRow(ctx, id); err != nil {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		if isSafeStemHash(id) {
			_ = os.RemoveAll(filepath.Join(root.Path(), "stems", id))
		}
		if art != nil {
			for _, p := range []*string{art.ArtworkThumbPath, art.ArtworkPreviewPath} {
				if p != nil {
					n, _ := db.CountArtworkPathReferences(ctx, *p)
					_ = DeleteArtworkIfUnreferenced(root, *p, n > 0)
				}
			}
		}
		res.DeletedSongIDs = append(res.DeletedSongIDs, id)
	}
	if len(res.DeletedSongIDs) > 0 {
		_ = db.RecordRemotePublish(ctx, res.DeletedSongIDs, false)
		s.publish("delete")
	}
	return res, nil
}
func isSafeStemHash(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\\`)
}

func (s *Service) CheckLibraryIntegrity(ctx context.Context) (model.IntegrityReport, error) {
	root, db, e := s.active()
	if e != nil {
		return model.IntegrityReport{}, e
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		return model.IntegrityReport{}, err
	}
	r := model.IntegrityReport{MissingPrimaryMedia: []model.ManagedAssetIssue{}, EmptyPrimaryMedia: []model.ManagedAssetIssue{}, MissingOptionalAssets: []model.ManagedAssetIssue{}, EmptyOptionalAssets: []model.ManagedAssetIssue{}, OrphanedManagedFiles: []string{}}
	refs := map[string]bool{}
	add := func(dst *[]model.ManagedAssetIssue, hash, typ, path string) {
		*dst = append(*dst, model.ManagedAssetIssue{SongHash: hash, AssetType: typ, Path: reportPath(path)})
	}
	check := func(song model.Song, rel *string, typ string, optional bool, allowed map[string]bool) {
		if rel == nil || *rel == "" {
			return
		}
		p := *rel
		if !validManagedPath(p, allowed) {
			if optional {
				add(&r.MissingOptionalAssets, song.Hash, typ, p)
			} else {
				add(&r.MissingPrimaryMedia, song.Hash, typ, p)
			}
			return
		}
		refs[p] = true
		abs := root.Resolve(p)
		st, err := os.Lstat(abs)
		if err != nil || st.Mode().IsDir() || st.Mode()&os.ModeSymlink != 0 {
			if optional {
				add(&r.MissingOptionalAssets, song.Hash, typ, p)
			} else {
				add(&r.MissingPrimaryMedia, song.Hash, typ, p)
			}
			return
		}
		if st.Size() == 0 {
			if optional {
				add(&r.EmptyOptionalAssets, song.Hash, typ, p)
			} else {
				add(&r.EmptyPrimaryMedia, song.Hash, typ, p)
			}
		}
	}
	primary := map[string]bool{"media": true, "media-g": true}
	cdgdirs := map[string]bool{"media-g": true}
	stemdirs := map[string]bool{"stems": true}
	artdirs := map[string]bool{"artwork": true}
	for _, song := range songs {
		if song.IsRemote() {
			r.SkippedRemoteSongs++
			continue
		}
		r.CheckedLocalSongs++
		check(song, song.FilePath, "primary_media", false, primary)
		check(song, song.CdgPath, "cdg", true, cdgdirs)
		check(song, song.ArtworkThumbPath, "artwork_thumb", true, artdirs)
		if st, _ := db.GetStems(ctx, song.Hash); st != nil {
			check(song, &st.VocalsPath, "stem_vocals", true, stemdirs)
			if st.AccompPath != "" {
				check(song, &st.AccompPath, "stem_accomp", true, stemdirs)
			}
			check(song, st.DrumsPath, "stem_drums", true, stemdirs)
			check(song, st.BassPath, "stem_bass", true, stemdirs)
			check(song, st.OtherPath, "stem_other", true, stemdirs)
		}
		var preview *string
		if rec, _ := db.GetArtworkRecord(ctx, song.Hash); rec != nil {
			preview = rec.ArtworkPreviewPath
			if preview != nil {
				check(song, preview, "artwork_preview", true, artdirs)
			}
		}
	}
	for _, top := range []string{"media", "media-g", "stems", "artwork"} {
		base := filepath.Join(root.Path(), top)
		_ = filepath.Walk(base, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil {
				return nil
			}
			if p == base {
				return nil
			}
			rel, err := root.ToRelative(p)
			if err != nil {
				return nil
			}
			if info.Mode()&os.ModeSymlink != 0 {
				r.OrphanedManagedFiles = append(r.OrphanedManagedFiles, rel)
				return nil
			}
			if info.Mode().IsRegular() && !refs[rel] {
				r.OrphanedManagedFiles = append(r.OrphanedManagedFiles, rel)
			}
			return nil
		})
	}
	sort.Strings(r.OrphanedManagedFiles)
	return r, nil
}
func validManagedPath(p string, allowed map[string]bool) bool {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") || len(p) > 1 && p[1] == ':' {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 || !allowed[parts[0]] {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func reportPath(p string) string {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || len(p) > 1 && p[1] == ':' {
		return "<invalid path>"
	}
	return p
}

func (s *Service) RemoveMissingLibraryEntries(ctx context.Context) (model.IntegrityCleanupResult, error) {
	report, err := s.CheckLibraryIntegrity(ctx)
	if err != nil {
		return model.IntegrityCleanupResult{}, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, issue := range report.MissingPrimaryMedia {
		if !seen[issue.SongHash] {
			seen[issue.SongHash] = true
			ids = append(ids, issue.SongHash)
		}
	}
	res := model.IntegrityCleanupResult{DeletedSongHashes: []string{}, SkippedSongHashes: []string{}}
	for _, id := range ids {
		dr, err := s.DeleteSongs(ctx, []string{id})
		if err != nil || len(dr.DeletedSongIDs) == 0 {
			res.SkippedSongHashes = append(res.SkippedSongHashes, id)
		} else {
			res.DeletedSongHashes = append(res.DeletedSongHashes, id)
		}
	}
	return res, nil
}

func (s *Service) CopyDebugLogs(ctx context.Context) (string, error) {
	dir, err := config.LogDir()
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", errors.New("debug log directory does not exist")
	}
	return dir, nil
}

func (s *Service) ListPlaylists(ctx context.Context) ([]model.Playlist, error) {
	_, db, e := s.active()
	if e != nil {
		return nil, e
	}
	return db.ListPlaylists(ctx)
}
func (s *Service) CreatePlaylist(ctx context.Context, name string) (model.Playlist, error) {
	_, db, e := s.active()
	if e != nil {
		return model.Playlist{}, e
	}
	p, err := db.CreatePlaylist(ctx, name)
	if err == nil {
		err = db.RecordRemotePublish(ctx, nil, true)
	}
	return p, err
}
func (s *Service) RenamePlaylist(ctx context.Context, id, name string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.RenamePlaylist(ctx, id, name); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, nil, true)
}
func (s *Service) DeletePlaylist(ctx context.Context, id string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.DeletePlaylist(ctx, id); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, nil, true)
}
func (s *Service) AddSongsToPlaylist(ctx context.Context, id string, ids []string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.AddSongsToPlaylist(ctx, id, ids); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, ids, false)
}
func (s *Service) RemoveSongFromPlaylist(ctx context.Context, id, song string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.RemoveSongFromPlaylist(ctx, id, song); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, []string{song}, false)
}
func (s *Service) PlaylistSongs(ctx context.Context, id string) ([]model.PlaylistTrack, error) {
	_, db, e := s.active()
	if e != nil {
		return nil, e
	}
	return db.PlaylistSongs(ctx, id)
}
func (s *Service) RotationState(ctx context.Context) (model.RotationState, error) {
	_, db, e := s.active()
	if e != nil {
		return model.RotationState{}, e
	}
	return db.RotationState(ctx)
}
func (s *Service) SetRotationSingers(ctx context.Context, singers []string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	st, err := db.RotationState(ctx)
	if err != nil {
		return err
	}
	st.SingerNames = append([]string(nil), singers...)
	if st.CurrentIndex >= len(singers) {
		st.CurrentIndex = 0
	}
	return db.SetRotationState(ctx, st)
}
func (s *Service) AdvanceRotation(ctx context.Context) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	_, err := db.AdvanceRotation(ctx)
	return err
}
func (s *Service) SetRotationMode(ctx context.Context, mode model.RotationMode) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	st, err := db.RotationState(ctx)
	if err != nil {
		return err
	}
	st.Mode = mode
	return db.SetRotationState(ctx, st)
}
func (s *Service) SetRotationActive(ctx context.Context, active bool) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	st, err := db.RotationState(ctx)
	if err != nil {
		return err
	}
	st.Active = active
	return db.SetRotationState(ctx, st)
}
func (s *Service) AssignSingerToQueueEntry(ctx context.Context, entryID string, singer *string) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	// Queue entries are playlist rows in the local schema: entryID is song hash for
	// compatibility with the frontend's flattened queue identifiers. Apply it to
	// every playlist occurrence, mirroring the singleton local queue use case.
	pls, err := db.ListPlaylists(ctx)
	if err != nil {
		return err
	}
	changed := false
	for _, p := range pls {
		if err := db.SetQueueEntrySinger(ctx, p.ID, entryID, singer); err == nil {
			changed = true
		} else if err != sql.ErrNoRows {
			return err
		}
	}
	if !changed {
		return sql.ErrNoRows
	}
	return nil
}

// Extra cache helpers exposed for sibling subsystems.
func (s *Service) GetWaveformCache(ctx context.Context, songID string, buckets int) ([]float32, error) {
	_, db, e := s.active()
	if e != nil {
		return nil, e
	}
	return db.GetWaveform(ctx, songID, buckets)
}
func (s *Service) SaveWaveformCache(ctx context.Context, songID string, buckets int, peaks []float32) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	return db.SaveWaveform(ctx, songID, buckets, peaks)
}
func (s *Service) GetLyricsCache(ctx context.Context, songID string) (*cache.LyricsCacheEntry, error) {
	_, db, e := s.active()
	if e != nil {
		return nil, e
	}
	return db.GetLyrics(ctx, songID)
}
func (s *Service) SaveLyricsCache(ctx context.Context, entry cache.LyricsCacheEntry) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.UpsertLyrics(ctx, entry); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, []string{entry.SongHash}, false)
}
func (s *Service) GetStemsCache(ctx context.Context, songID string) (*cache.StemCacheEntry, error) {
	_, db, e := s.active()
	if e != nil {
		return nil, e
	}
	return db.GetStems(ctx, songID)
}
func (s *Service) SaveStemsCache(ctx context.Context, entry cache.StemCacheEntry) error {
	_, db, e := s.active()
	if e != nil {
		return e
	}
	if err := db.UpsertStems(ctx, entry); err != nil {
		return err
	}
	return db.RecordRemotePublish(ctx, []string{entry.SongHash}, false)
}
