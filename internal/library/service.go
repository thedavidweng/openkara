package library

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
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
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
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
	if s.onMutation != nil {
		s.onMutation(libraryID)
	}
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
}
func (s *Service) CloseActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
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

func (s *Service) ExpandImportPaths(ctx context.Context, raw []string) (model.ExpandedImportPaths, error) {
	seen := map[string]bool{}
	var paths []string
	songCount := 0
	add := func(p string) {
		ext := extOf(p)
		if !supportedImportExtensions[ext] || ext == "bin" {
			return
		}
		if ext != "cdg" && ext != "lrc" && ext != "ttml" && ext != "lys" {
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
func audioStemCounts(paths []string) map[string]int {
	counts := map[string]int{}
	for _, path := range paths {
		stem := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
		counts[stem]++
	}
	return counts
}

func matchCDG(audio string, lookup map[string][]string, audioCounts map[string]int, explicit map[string]string, skip []string) *string {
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
	if audioCounts[stem] > 1 {
		return nil
	}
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
func copyTemp(src, dir string, h hash.Hash) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	out, err := os.CreateTemp(dir, ".copy-*")
	if err != nil {
		return "", 0, err
	}
	tmp := out.Name()
	w := io.Writer(out)
	if h != nil {
		w = io.MultiWriter(h, out)
	}
	size, copyErr := io.Copy(w, in)
	chmodErr := out.Chmod(0o644)
	closeErr := out.Close()
	for _, err := range []error{copyErr, chmodErr, closeErr} {
		if err != nil {
			_ = os.Remove(tmp)
			return "", 0, err
		}
	}
	return tmp, size, nil
}

func copyAtomic(src, dst string) error {
	ss, err := os.Stat(src)
	if err != nil {
		return err
	}
	if ds, err := os.Stat(dst); err == nil && ds.Mode().IsRegular() && ds.Size() == ss.Size() {
		return nil
	}
	tmp, _, err := copyTemp(src, filepath.Dir(dst), nil)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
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

func displayBitRateKbps(fileSize uint64, durationMS int64) *uint32 {
	if durationMS <= 0 {
		return nil
	}
	kbps := uint32((float64(fileSize) * 8 / (float64(durationMS) / 1000) / 1000) + 0.5)
	return &kbps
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

type importJob struct {
	path string
	zip  bool
	cdg  *string
}

type preparedImport struct {
	source string
	song   *model.Song
	lyrics *cache.LyricsCacheEntry
	err    error
}

type artworkCall struct {
	done chan struct{}
	d    *ArtworkDerivatives
	err  error
}

type artworkDedupe struct {
	mu    sync.Mutex
	calls map[string]*artworkCall
}

func newArtworkDedupe() *artworkDedupe {
	return &artworkDedupe{calls: map[string]*artworkCall{}}
}

func (a *artworkDedupe) Generate(root *Root, cover []byte) (*ArtworkDerivatives, error) {
	digest := SHA256Bytes(cover)
	a.mu.Lock()
	call, exists := a.calls[digest]
	if !exists {
		call = &artworkCall{done: make(chan struct{})}
		a.calls[digest] = call
	}
	a.mu.Unlock()
	if !exists {
		call.d, call.err = GenerateArtworkDerivatives(root, cover)
		close(call.done)
	}
	<-call.done
	return call.d, call.err
}

func copyHashed(src, dstDir, ext string, h hash.Hash, finish func(hash.Hash)) (string, error) {
	tmp, size, err := copyTemp(src, dstDir, h)
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmp)
		}
	}()
	if finish != nil {
		finish(h)
	}
	hashStr := hex.EncodeToString(h.Sum(nil))
	dst := filepath.Join(dstDir, hashStr+"."+ext)
	if ds, err := os.Stat(dst); err == nil && ds.Mode().IsRegular() && ds.Size() == size {
		return hashStr, nil
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	keep = true
	return hashStr, nil
}

func importLyrics(source, embedded, songHash string, now int64) *cache.LyricsCacheEntry {
	if raw, sidecarSource, ok := lyricsSidecarForAudio(source); ok {
		return &cache.LyricsCacheEntry{SongHash: songHash, LRC: raw, Source: sidecarSource, FetchedAt: now}
	}
	if strings.TrimSpace(embedded) != "" {
		return &cache.LyricsCacheEntry{SongHash: songHash, LRC: embedded, Source: "embedded", FetchedAt: now}
	}
	return nil
}

func finishImportSong(song *model.Song, source string, m mediaMetadata, root *Root, covers *artworkDedupe, now int64) preparedImport {
	return finishImportSongWithSidecars(song, source, m, root, covers, now, true)
}

func finishImportSongWithSidecars(song *model.Song, source string, m mediaMetadata, root *Root, covers *artworkDedupe, now int64, sidecars bool) preparedImport {
	if m.CoverArt != nil {
		if d, err := covers.Generate(root, m.CoverArt); err == nil {
			song.ArtworkThumbPath = &d.ThumbPath
			song.ArtworkPreviewPath = d.PreviewPath
		}
	}
	if !sidecars {
		var lyrics *cache.LyricsCacheEntry
		if strings.TrimSpace(m.Lyrics) != "" {
			lyrics = &cache.LyricsCacheEntry{SongHash: song.Hash, LRC: m.Lyrics, Source: "embedded", FetchedAt: now}
		}
		return preparedImport{source: source, song: song, lyrics: lyrics}
	}
	return preparedImport{source: source, song: song, lyrics: importLyrics(source, m.Lyrics, song.Hash, now)}
}

func importedSong(hash string, m mediaMetadata, title *string, now int64, ext string) model.Song {
	return model.Song{Hash: hash, AudioSourceKind: model.AudioSourceOriginal, Title: title, Artist: m.Artist, Album: m.Album, DurationMS: m.DurationMS, ImportedAt: now, OriginalExt: &ext}
}

func prepareImportItem(job importJob, root *Root, covers *artworkDedupe, now int64) preparedImport {
	if job.zip {
		asset, err := inspectMediaGZip(job.path)
		if err != nil {
			return preparedImport{source: job.path, err: err}
		}
		m, _ := readMetadataBytes(asset.audio, asset.ext)
		mediaGHash := MediaGHash(asset.audio, asset.cdg)
		title := m.Title
		if title == nil {
			title = &asset.stem
		}
		kind := model.MediaGZip
		song := importedSong(mediaGHash, m, title, now, asset.ext)
		song.FilePath, song.MediaGContainer = sptr("media-g/"+mediaGHash+".zip"), &kind
		if err := copyAtomic(job.path, root.MediaGZipPath(mediaGHash)); err != nil {
			return preparedImport{source: job.path, err: err}
		}
		return finishImportSong(&song, job.path, m, root, covers, now)
	}

	a := job.path
	m, err := readMetadata(a)
	if err != nil {
		return preparedImport{source: a, err: err}
	}
	ext := extOf(a)
	title := m.Title
	if title == nil {
		v := strings.TrimSuffix(filepath.Base(a), filepath.Ext(a))
		title = &v
	}
	h := sha256.New()
	if job.cdg != nil {
		cdgBytes, err := os.ReadFile(*job.cdg)
		if err != nil {
			return preparedImport{source: a, err: err}
		}
		h.Write([]byte("audio\x00"))
		mediaGHash, err := copyHashed(a, filepath.Join(root.Path(), "media-g"), ext, h, func(h hash.Hash) {
			h.Write([]byte("cdg\x00"))
			h.Write(cdgBytes)
		})
		if err != nil {
			return preparedImport{source: a, err: err}
		}
		if err := copyAtomic(*job.cdg, root.MediaGCDGPath(mediaGHash)); err != nil {
			return preparedImport{source: a, err: err}
		}
		kind := model.MediaGPaired
		song := importedSong(mediaGHash, m, title, now, ext)
		song.FilePath, song.CdgPath, song.MediaGContainer = sptr("media-g/"+mediaGHash+"."+ext), sptr("media-g/"+mediaGHash+".cdg"), &kind
		return finishImportSong(&song, a, m, root, covers, now)
	}
	audioHash, err := copyHashed(a, filepath.Join(root.Path(), "media"), ext, h, nil)
	if err != nil {
		return preparedImport{source: a, err: err}
	}
	song := importedSong(audioHash, m, title, now, ext)
	song.FilePath = sptr("media/" + audioHash + "." + ext)
	return finishImportSong(&song, a, m, root, covers, now)
}

// ImportRemoteAudioObject imports one already-present remote audio object into
// root's database without copying or renaming that object. Metadata, hashing,
// embedded lyrics and artwork use the same import helpers as local imports.
func ImportRemoteAudioObject(ctx context.Context, root *Root, db *cache.DB, audio io.ReadSeeker, objectPath string) (*model.Song, error) {
	if !validManagedPath(objectPath, map[string]bool{"media": true}) {
		return nil, fmt.Errorf("invalid remote media object path %q", objectPath)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := audio.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, audio); err != nil {
		return nil, err
	}
	if _, err := audio.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	ext := extOf(objectPath)
	m, err := readMetadataReader(audio, ext)
	if err != nil {
		return nil, err
	}
	title := m.Title
	if title == nil {
		v := strings.TrimSuffix(filepath.Base(objectPath), filepath.Ext(objectPath))
		title = &v
	}
	now := time.Now().Unix()
	hash := hex.EncodeToString(h.Sum(nil))
	deletedHash, err := db.DeletedMediaHash(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	if deletedHash == "1" || deletedHash == hash {
		return nil, nil
	}
	if existing, err := db.GetSong(ctx, hash); err != nil {
		return nil, err
	} else if existing != nil {
		returned := *existing
		absolutizeSongArtwork(root, &returned)
		return &returned, nil
	}
	song := importedSong(hash, m, title, now, ext)
	song.FilePath = sptr(objectPath)
	prepared := finishImportSongWithSidecars(&song, objectPath, m, root, newArtworkDedupe(), now, false)
	errs := db.BatchImportSongs(ctx, []cache.ImportBatchItem{{Song: prepared.song, Lyrics: prepared.lyrics}})
	if errs[0] != nil {
		return nil, errs[0]
	}
	returned := *prepared.song
	absolutizeSongArtwork(root, &returned)
	return &returned, nil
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
	audio, cdgs, zips := classify(expanded.Paths)
	lookup := cdgLookup(cdgs)
	consumed := map[string]bool{}
	jobs := make([]importJob, 0, len(zips)+len(audio))
	for _, z := range zips {
		jobs = append(jobs, importJob{path: z, zip: true})
	}
	audioCounts := audioStemCounts(audio)
	for _, a := range audio {
		cdg := matchCDG(a, lookup, audioCounts, options.ExplicitCdgByAudioPath, options.SkipCdgForAudioPaths)
		if cdg != nil {
			consumed[*cdg] = true
		}
		jobs = append(jobs, importJob{path: a, cdg: cdg})
	}

	now := time.Now().Unix()
	prepared := make([]preparedImport, len(jobs))
	if len(jobs) > 0 {
		covers := newArtworkDedupe()
		work := make(chan int)
		var wg sync.WaitGroup
		for range min(runtime.NumCPU(), len(jobs)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range work {
					if err := ctx.Err(); err != nil {
						prepared[i] = preparedImport{source: jobs[i].path, err: err}
					} else {
						prepared[i] = prepareImportItem(jobs[i], root, covers, now)
					}
				}
			}()
		}
		for i := range jobs {
			work <- i
		}
		close(work)
		wg.Wait()
	}

	items := make([]cache.ImportBatchItem, 0, len(prepared))
	itemPrepared := make([]int, 0, len(prepared))
	for i := range prepared {
		if prepared[i].err == nil && prepared[i].song != nil {
			items = append(items, cache.ImportBatchItem{Song: prepared[i].song, Lyrics: prepared[i].lyrics})
			itemPrepared = append(itemPrepared, i)
		}
	}
	batchErrs := map[int]error{}
	if len(items) > 0 {
		errs := db.BatchImportSongs(ctx, items)
		for i, preparedIndex := range itemPrepared {
			if i < len(errs) {
				batchErrs[preparedIndex] = errs[i]
			} else {
				batchErrs[preparedIndex] = errors.New("batch import did not return a per-song result")
			}
		}
	}
	res := model.ImportSongsResult{Imported: []model.Song{}, Failed: []model.ImportFailure{}}
	for i := range prepared {
		p := prepared[i]
		if p.err != nil {
			res.Failed = append(res.Failed, commandFailure(p.source, p.err))
			continue
		}
		if p.song == nil {
			continue
		}
		if err := batchErrs[i]; err != nil {
			res.Failed = append(res.Failed, commandFailure(p.source, err))
			continue
		}
		returned := *p.song
		absolutizeSongArtwork(root, &returned)
		res.Imported = append(res.Imported, returned)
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

func lyricsFileStem(path string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))))
}

func lyricsFileMetadata(raw string) (title, artist string) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		end := strings.IndexByte(line, ']')
		if end <= 1 {
			continue
		}
		tag := line[1:end]
		key, value, ok := strings.Cut(tag, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "ti", "title":
			title = strings.TrimSpace(value)
		case "ar", "artist":
			artist = strings.TrimSpace(value)
		}
	}
	return title, artist
}

func lyricsSourceForImport(path string) string {
	switch extOf(path) {
	case "ttml":
		return "sidecar_ttml"
	case "lys":
		return "sidecar_lys"
	default:
		return "sidecar"
	}
}

func matchLyricsSong(songs []model.Song, path, raw string) *model.Song {
	stem := lyricsFileStem(path)
	var stemMatches []model.Song
	for _, song := range songs {
		if song.Title != nil && strings.ToLower(strings.TrimSpace(*song.Title)) == stem {
			stemMatches = append(stemMatches, song)
		}
	}
	if len(stemMatches) == 1 {
		return &stemMatches[0]
	}
	title, artist := lyricsFileMetadata(raw)
	if title == "" || artist == "" {
		return nil
	}
	for _, song := range songs {
		if song.Title != nil && song.Artist != nil && strings.EqualFold(strings.TrimSpace(*song.Title), title) && strings.EqualFold(strings.TrimSpace(*song.Artist), artist) {
			copy := song
			return &copy
		}
	}
	return nil
}

func (s *Service) ImportLyricsFiles(ctx context.Context, paths []string) (model.ImportLyricsResult, error) {
	_, db, err := s.active()
	if err != nil {
		return model.ImportLyricsResult{}, err
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		return model.ImportLyricsResult{}, err
	}
	result := model.ImportLyricsResult{Matched: []model.LyricsMatch{}, Unmatched: []string{}}
	now := time.Now().Unix()
	for _, path := range paths {
		ext := extOf(path)
		if ext != "lrc" && ext != "ttml" && ext != "lys" {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(data)) == "" {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		raw := string(data)
		song := matchLyricsSong(songs, path, raw)
		if song == nil {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		if err := db.UpsertLyrics(ctx, cache.LyricsCacheEntry{SongHash: song.Hash, LRC: raw, Source: lyricsSourceForImport(path), OffsetMS: lyrics.OffsetMSForRaw(raw), FetchedAt: now}); err != nil {
			return result, err
		}
		result.Matched = append(result.Matched, model.LyricsMatch{LRCPath: path, SongID: song.Hash, SongTitle: song.Title, SongArtist: song.Artist})
	}
	if len(result.Matched) > 0 {
		if err := db.RecordMutation(ctx); err != nil {
			return result, err
		}
		s.publish("lyrics_import")
	}
	return result, nil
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
	_, db, err := s.active()
	if err != nil {
		return nil, err
	}
	return db.SearchSongs(ctx, query)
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
func eachSong(ids []string, fn func(string) error) error {
	for _, id := range ids {
		if err := fn(id); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) SetSongsInstrumental(ctx context.Context, ids []string, v bool) error {
	return eachSong(ids, func(id string) error { return s.SetSongInstrumental(ctx, id, v) })
}
func (s *Service) SetSongsLanguage(ctx context.Context, ids []string, language *string) error {
	return eachSong(ids, func(id string) error { return s.SetSongLanguage(ctx, id, language) })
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
	rel := rec.ArtworkPreviewPath
	if size == model.CoverArtThumb {
		rel = rec.ArtworkThumbPath
	}
	if rel == nil {
		return nil, nil
	}
	path := root.Resolve(*rel)
	b, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) || s.remoteObjectReader == nil {
		return b, err
	}
	// Remote libraries sync artwork as files; fetch the one this view needs.
	b, err = s.remoteObjectReader(ctx, filepath.ToSlash(*rel))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return b, writeDerivativeBytes(path, b)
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
	d, err := GenerateArtworkDerivatives(root, m.CoverArt)
	if err != nil {
		return nil, err
	}
	var thumb, preview *string
	if d != nil {
		thumb, preview = &d.ThumbPath, &d.PreviewPath
	}
	oldT, oldP, err := db.ReplaceArtworkPaths(ctx, id, thumb, preview)
	if err != nil {
		return nil, err
	}
	for _, p := range []*string{oldT, oldP} {
		if p != nil {
			n, _ := db.CountArtworkPathReferences(ctx, *p)
			_ = DeleteArtworkIfUnreferenced(root, *p, n > 0)
		}
	}
	_ = db.RecordMutation(ctx)
	s.publish("cover_art")
	songs, err := db.ListSongs(ctx)
	absolutizeSongsArtwork(root, songs)
	return songs, err
}
func readSongMetadata(root *Root, song *model.Song) mediaMetadata {
	if song.IsMediaGZip() && song.FilePath != nil {
		if asset, err := inspectMediaGZip(root.Resolve(*song.FilePath)); err == nil {
			m, _ := readMetadataBytes(asset.audio, asset.ext)
			return m
		}
		return mediaMetadata{}
	}
	if song.FilePath == nil {
		return mediaMetadata{}
	}
	m, _ := readMetadata(root.Resolve(*song.FilePath))
	return m
}

func (s *Service) GetImportCandidateDetails(ctx context.Context, paths []string) ([]model.ImportCandidateDetails, error) {
	details := make([]model.ImportCandidateDetails, 0, len(paths))
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		m, err := readMetadata(path)
		if err != nil {
			return nil, err
		}
		var duration *int64
		if m.DurationMS > 0 {
			d := m.DurationMS
			duration = &d
		}
		size := uint64(st.Size())
		details = append(details, model.ImportCandidateDetails{Path: path, Format: displayAudioFormat(extOf(path)), BitRateBps: displayBitRateKbps(size, m.DurationMS), FileSizeBytes: size, DurationMS: duration})
	}
	return details, nil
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
	m := readSongMetadata(root, song)
	ext := extOf(path)
	if song.OriginalExt != nil {
		ext = *song.OriginalExt
	}
	format := displayAudioFormat(ext)
	if song.MediaGContainer != nil {
		switch *song.MediaGContainer {
		case model.MediaGPaired:
			format += "+G"
		case model.MediaGZip:
			format += "+G ZIP"
		}
	}
	size := uint64(st.Size())
	return model.SongProperties{Format: format, SampleRateHz: m.SampleRate, Channels: m.Channels, BitRateBps: displayBitRateKbps(size, song.DurationMS), FileSizeBytes: size, DurationMS: song.DurationMS, Hash: song.Hash}, nil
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
		return exec.Command("open", "-R", path).Start()
	}
	if runtime.GOOS == "windows" {
		return exec.Command("explorer", "/select,", path).Start()
	}
	return exec.Command("xdg-open", filepath.Dir(path)).Start()
}

func appendPortableObjectPath(out []string, seen map[string]bool, value *string) []string {
	if value == nil || *value == "" {
		return out
	}
	rel := strings.ReplaceAll(*value, "\\", "/")
	if !seen[rel] {
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

func remoteDeletionPathsForSong(ctx context.Context, db *cache.DB, song *model.Song) []string {
	seen := map[string]bool{}
	out := appendPortableObjectPath(nil, seen, song.FilePath)
	out = appendPortableObjectPath(out, seen, song.CdgPath)
	if stems, err := db.GetStems(ctx, song.Hash); err == nil && stems != nil {
		out = appendPortableObjectPath(out, seen, &stems.VocalsPath)
		out = appendPortableObjectPath(out, seen, &stems.AccompPath)
		out = appendPortableObjectPath(out, seen, stems.DrumsPath)
		out = appendPortableObjectPath(out, seen, stems.BassPath)
		out = appendPortableObjectPath(out, seen, stems.OtherPath)
	}
	if art, err := db.GetArtworkRecord(ctx, song.Hash); err == nil && art != nil {
		out = appendPortableObjectPath(out, seen, art.ArtworkThumbPath)
		out = appendPortableObjectPath(out, seen, art.ArtworkPreviewPath)
	}
	return out
}

func (s *Service) DeleteSongs(ctx context.Context, ids []string) (model.DeleteSongsResult, error) {
	root, db, library, e := s.activeWithLibrary()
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
		if library.Kind == model.LibraryKindRemote && s.remoteObjectDeletionQueue != nil {
			if err := s.remoteObjectDeletionQueue(ctx, library.ID, remoteDeletionPathsForSong(ctx, db, song)); err != nil {
				res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
				continue
			}
		}
		var deleteErr error
		if library.Kind == model.LibraryKindRemote && song.FilePath != nil && strings.HasPrefix(*song.FilePath, "media/") {
			deleteErr = db.DeleteSongRowExcludingMedia(ctx, id, *song.FilePath)
		} else {
			deleteErr = db.DeleteSongRow(ctx, id)
		}
		if deleteErr != nil {
			res.Failed = append(res.Failed, model.DeleteSongsFailure{SongID: id, Error: &model.CommandError{Code: model.ErrDatabaseUnavailable, Message: deleteErr.Error(), Retryable: true, Fallback: model.FallbackRefreshLibrary}})
			continue
		}
		if song.FilePath != nil {
			_ = os.Remove(root.Resolve(*song.FilePath))
		}
		if song.CdgPath != nil {
			_ = os.Remove(root.Resolve(*song.CdgPath))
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
		_ = db.RecordMutation(ctx)
		s.publish("delete")
	}
	return res, nil
}
func resolveManagedPathNoSymlinks(root *Root, rel string, allowed map[string]bool) (string, error) {
	if !validManagedPath(rel, allowed) {
		return "", errors.New("invalid managed asset path")
	}
	current := root.Path()
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		st, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return current, nil
		}
		if err != nil {
			return "", err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("managed asset path contains a symlink")
		}
	}
	return current, nil
}

func (s *Service) RemoveMissingLibraryEntries(ctx context.Context, hashes []string) (model.IntegrityCleanupResult, error) {
	root, db, library, e := s.activeWithLibrary()
	if e != nil {
		return model.IntegrityCleanupResult{}, e
	}
	cloudRemote := library.Kind == model.LibraryKindRemote && s.remoteObjectExists != nil
	unique := append([]string(nil), hashes...)
	sort.Strings(unique)
	result := model.IntegrityCleanupResult{DeletedSongHashes: []string{}, SkippedSongHashes: []string{}}
	seen := map[string]bool{}
	primary := map[string]bool{"media": true, "media-g": true}
	cdgdirs := map[string]bool{"media-g": true}
	for _, hash := range unique {
		if hash == "" || seen[hash] {
			continue
		}
		seen[hash] = true
		song, err := db.GetSong(ctx, hash)
		if err != nil {
			return result, err
		}
		if song == nil || song.IsRemote() {
			result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
			continue
		}
		broken := song.FilePath == nil || !validManagedPath(*song.FilePath, primary)
		if !broken {
			if cloudRemote {
				exists, err := s.remoteObjectExists(ctx, library.ID, *song.FilePath)
				if err != nil {
					return result, err
				}
				broken = !exists
			} else {
				path, err := resolveManagedPathNoSymlinks(root, *song.FilePath, primary)
				if err != nil {
					broken = true
				} else {
					st, err := os.Lstat(path)
					broken = err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 || st.Size() == 0
				}
			}
		}
		if !broken {
			result.SkippedSongHashes = append(result.SkippedSongHashes, hash)
			continue
		}
		art, _ := db.GetArtworkRecord(ctx, hash)
		cdgPath := ""
		if song.CdgPath != nil {
			cdgPath = *song.CdgPath
		}
		if err := db.DeleteSongRow(ctx, hash); err != nil {
			return result, err
		}
		if isSafeStemHash(hash) {
			_ = os.RemoveAll(filepath.Join(root.Path(), "stems", hash))
		}
		if art != nil {
			for _, p := range []*string{art.ArtworkThumbPath, art.ArtworkPreviewPath} {
				if p != nil {
					n, _ := db.CountArtworkPathReferences(ctx, *p)
					_ = DeleteArtworkIfUnreferenced(root, *p, n > 0)
				}
			}
		}
		if cdgPath != "" && validManagedPath(cdgPath, cdgdirs) {
			if n, err := db.CountCDGPathReferences(ctx, cdgPath); err == nil && n == 0 {
				_ = removeOptionalManagedFile(root, cdgPath, cdgdirs)
			}
		}
		result.DeletedSongHashes = append(result.DeletedSongHashes, hash)
	}
	if len(result.DeletedSongHashes) > 0 {
		_ = db.RecordMutation(ctx)
		s.publish("integrity-cleanup")
	}
	return result, nil
}

func removeOptionalManagedFile(root *Root, rel string, allowed map[string]bool) error {
	path, err := resolveManagedPathNoSymlinks(root, rel, allowed)
	if err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return err
	}
	return os.Remove(path)
}

func isSafeStemHash(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\\`)
}

func (s *Service) CheckLibraryIntegrity(ctx context.Context) (model.IntegrityReport, error) {
	root, db, libraryID, e := s.activeWithID()
	if e != nil {
		return model.IntegrityReport{}, e
	}
	songs, err := db.ListSongs(ctx)
	if err != nil {
		return model.IntegrityReport{}, err
	}
	r := model.IntegrityReport{LibraryID: libraryID, MissingPrimaryMedia: []model.ManagedAssetIssue{}, EmptyPrimaryMedia: []model.ManagedAssetIssue{}, MissingOptionalAssets: []model.ManagedAssetIssue{}, EmptyOptionalAssets: []model.ManagedAssetIssue{}, OrphanedManagedFiles: []string{}}
	refs := map[string]bool{}
	add := func(dst *[]model.ManagedAssetIssue, hash, typ, path string) {
		*dst = append(*dst, model.ManagedAssetIssue{SongHash: hash, AssetType: typ, Path: reportPath(path)})
	}
	check := func(song model.Song, rel *string, typ string, optional bool, allowed map[string]bool) {
		if rel == nil || *rel == "" {
			return
		}
		p := *rel
		missing, empty := &r.MissingPrimaryMedia, &r.EmptyPrimaryMedia
		if optional {
			missing, empty = &r.MissingOptionalAssets, &r.EmptyOptionalAssets
		}
		if !validManagedPath(p, allowed) {
			add(missing, song.Hash, typ, p)
			return
		}
		refs[p] = true
		resolved, resolveErr := resolveManagedPathNoSymlinks(root, p, allowed)
		st, err := os.Lstat(resolved)
		if resolveErr != nil || err != nil || st.Mode().IsDir() || st.Mode()&os.ModeSymlink != 0 {
			add(missing, song.Hash, typ, p)
			return
		}
		if st.Size() == 0 {
			add(empty, song.Hash, typ, p)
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
		if song.ArtworkPreviewPath != "" {
			check(song, &song.ArtworkPreviewPath, "artwork_preview", true, artdirs)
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

func (s *Service) ListPlaylists(ctx context.Context) ([]model.Playlist, error) {
	return withDB(s, func(db *cache.DB) ([]model.Playlist, error) { return db.ListPlaylists(ctx) })
}
func (s *Service) CreatePlaylist(ctx context.Context, name string) (model.Playlist, error) {
	return withDB(s, func(db *cache.DB) (model.Playlist, error) {
		p, err := db.CreatePlaylist(ctx, name)
		if err == nil {
			err = db.RecordMutation(ctx)
		}
		return p, err
	})
}
func (s *Service) RenamePlaylist(ctx context.Context, id, name string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RenamePlaylist(ctx, id, name); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) DeletePlaylist(ctx context.Context, id string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.DeletePlaylist(ctx, id); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AddSongsToPlaylist(ctx context.Context, id string, ids []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.AddSongsToPlaylist(ctx, id, ids); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) RemoveSongFromPlaylist(ctx context.Context, id, song string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RemoveSongFromPlaylist(ctx, id, song); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) RemoveSongsFromPlaylist(ctx context.Context, id string, songs []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.RemoveSongsFromPlaylist(ctx, id, songs); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) PlaylistSongs(ctx context.Context, id string) ([]model.PlaylistTrack, error) {
	return withDB(s, func(db *cache.DB) ([]model.PlaylistTrack, error) { return db.PlaylistSongs(ctx, id) })
}
func (s *Service) RotationState(ctx context.Context) (model.RotationState, error) {
	return withDB(s, func(db *cache.DB) (model.RotationState, error) { return db.RotationState(ctx) })
}
func (s *Service) SetRotationState(ctx context.Context, state model.RotationState) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.SetRotationState(ctx, state); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AdvanceRotation(ctx context.Context) (model.RotationState, error) {
	return withDB(s, func(db *cache.DB) (model.RotationState, error) {
		state, err := db.AdvanceRotation(ctx)
		if err == nil {
			err = db.RecordMutation(ctx)
		}
		return state, err
	})
}
func (s *Service) SetRotationSingers(ctx context.Context, singers []string) error {
	return s.withDBErr(func(db *cache.DB) error {
		st, err := db.RotationState(ctx)
		if err != nil {
			return err
		}
		st.SingerNames = append([]string(nil), singers...)
		if st.CurrentIndex >= len(singers) {
			st.CurrentIndex = 0
		}
		return db.SetRotationState(ctx, st)
	})
}

func (s *Service) SetPlaylistSongSinger(ctx context.Context, playlistID, songHash string, singer *string) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.SetPlaylistSongSinger(ctx, playlistID, songHash, singer); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
func (s *Service) AssignSingerToQueueEntry(ctx context.Context, entryID string, singer *string) error {
	return s.withDBErr(func(db *cache.DB) error { return db.SetQueueEntrySinger(ctx, entryID, singer) })
}

// Extra cache helpers exposed for sibling subsystems.
func (s *Service) GetStemsCache(ctx context.Context, songID string) (*cache.StemCacheEntry, error) {
	return withDB(s, func(db *cache.DB) (*cache.StemCacheEntry, error) { return db.GetStems(ctx, songID) })
}
func (s *Service) SaveStemsCache(ctx context.Context, entry cache.StemCacheEntry) error {
	return s.withDBErr(func(db *cache.DB) error {
		if err := db.UpsertStems(ctx, entry); err != nil {
			return err
		}
		return db.RecordMutation(ctx)
	})
}
