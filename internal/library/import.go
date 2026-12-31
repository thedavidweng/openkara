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
	"unicode"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/legacytext"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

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

func findMediaGZipEntries(zr *zip.ReadCloser) (audio, cdg *zip.File, err error) {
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
				return nil, nil, errors.New("zip contains multiple CDG files")
			}
			cf = f
		} else if audioExts[ext] {
			if af != nil {
				return nil, nil, errors.New("zip contains multiple audio files")
			}
			af = f
		} else {
			continue
		}
	}
	if af == nil || cf == nil {
		return nil, nil, errors.New("zip does not contain exactly one audio file and one CDG")
	}
	astem := strings.ToLower(strings.TrimSuffix(filepath.Base(af.Name), filepath.Ext(af.Name)))
	cstem := strings.ToLower(strings.TrimSuffix(filepath.Base(cf.Name), filepath.Ext(cf.Name)))
	if astem != cstem {
		return nil, nil, errors.New("audio and CDG stems do not match")
	}
	return af, cf, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func inspectMediaGZip(path string) (*zipAsset, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	af, cf, err := findMediaGZipEntries(zr)
	if err != nil {
		return nil, err
	}
	a, err := readZipFile(af)
	if err != nil {
		return nil, err
	}
	c, err := readZipFile(cf)
	if err != nil {
		return nil, err
	}
	return &zipAsset{audio: a, cdg: c, ext: extOf(af.Name), stem: strings.TrimSuffix(filepath.Base(af.Name), filepath.Ext(af.Name))}, nil
}

func inspectMediaGZipAudio(path string) (*zipAsset, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	af, _, err := findMediaGZipEntries(zr)
	if err != nil {
		return nil, err
	}
	a, err := readZipFile(af)
	if err != nil {
		return nil, err
	}
	return &zipAsset{audio: a, ext: extOf(af.Name), stem: strings.TrimSuffix(filepath.Base(af.Name), filepath.Ext(af.Name))}, nil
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
		if text := strings.TrimSpace(legacytext.File(b)); text != "" {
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
		res.ImportedPaths = append(res.ImportedPaths, p.source)
	}
	for _, c := range cdgs {
		if !consumed[c] {
			res.Failed = append(res.Failed, commandFailure(c, fmt.Errorf("standalone .cdg file %s does not have a matching audio track", c)))
		}
	}
	if len(res.Imported) > 0 && !options.SuppressUpdateHook {
		s.publish("import")
	}
	return res, nil
}

func lyricsFileStem(path string) string {
	return normalizedLyricsText(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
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

type lyricsTitleMatch struct {
	song  model.Song
	count int
}

type lyricsSongIndex struct {
	byTitle       map[string]lyricsTitleMatch
	byTitleArtist map[string]model.Song
}

func foldLyricsRune(r rune) rune {
	folded := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		if next < folded {
			folded = next
		}
	}
	return folded
}

func normalizedLyricsText(value string) string {
	return strings.Map(foldLyricsRune, strings.TrimSpace(value))
}

func lyricsTitleArtistKey(title, artist string) string {
	return normalizedLyricsText(title) + "\x00" + normalizedLyricsText(artist)
}

func newLyricsSongIndex(songs []model.Song) lyricsSongIndex {
	index := lyricsSongIndex{byTitle: make(map[string]lyricsTitleMatch, len(songs)), byTitleArtist: make(map[string]model.Song, len(songs))}
	for _, song := range songs {
		if song.Title != nil {
			key := normalizedLyricsText(*song.Title)
			m := index.byTitle[key]
			if m.count == 0 {
				m.song = song
			}
			m.count++
			index.byTitle[key] = m
			if song.Artist != nil {
				artistKey := lyricsTitleArtistKey(*song.Title, *song.Artist)
				if _, exists := index.byTitleArtist[artistKey]; !exists {
					index.byTitleArtist[artistKey] = song
				}
			}
		}
	}
	return index
}

func (index lyricsSongIndex) match(path, raw string) *model.Song {
	if m, ok := index.byTitle[lyricsFileStem(path)]; ok && m.count == 1 {
		copy := m.song
		return &copy
	}
	title, artist := lyricsFileMetadata(raw)
	if title == "" || artist == "" {
		return nil
	}
	if song, ok := index.byTitleArtist[lyricsTitleArtistKey(title, artist)]; ok {
		copy := song
		return &copy
	}
	return nil
}

func (s *Service) ImportLyricsFiles(ctx context.Context, paths []string) (model.ImportLyricsResult, error) {
	_, db, err := s.active()
	if err != nil {
		return model.ImportLyricsResult{}, err
	}
	songs, err := db.ListSongTitleArtists(ctx)
	if err != nil {
		return model.ImportLyricsResult{}, err
	}
	index := newLyricsSongIndex(songs)
	result := model.ImportLyricsResult{Matched: []model.LyricsMatch{}, Unmatched: []string{}}
	now := time.Now().Unix()
	type pendingLyrics struct {
		path  string
		song  *model.Song
		entry cache.LyricsCacheEntry
	}
	pending := make([]pendingLyrics, 0, len(paths))
	entries := make([]cache.LyricsCacheEntry, 0, len(paths))
	data := make([][]byte, len(paths))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), len(paths)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				raw, err := os.ReadFile(paths[i])
				if err == nil {
					data[i] = raw
				}
			}
		}()
	}
	for i, path := range paths {
		ext := extOf(path)
		if ext == "lrc" || ext == "ttml" || ext == "lys" {
			work <- i
		}
	}
	close(work)
	wg.Wait()
	for i, path := range paths {
		if len(data[i]) == 0 || strings.TrimSpace(string(data[i])) == "" {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		raw := legacytext.File(data[i])
		song := index.match(path, raw)
		if song == nil {
			result.Unmatched = append(result.Unmatched, path)
			continue
		}
		entry := cache.LyricsCacheEntry{SongHash: song.Hash, LRC: raw, Source: lyricsSourceForImport(path), OffsetMS: lyrics.OffsetMSForRaw(raw), FetchedAt: now}
		pending = append(pending, pendingLyrics{path: path, song: song, entry: entry})
		entries = append(entries, entry)
	}
	if err := db.BatchUpsertLyrics(ctx, entries); err != nil {
		return result, err
	}
	for _, item := range pending {
		result.Matched = append(result.Matched, model.LyricsMatch{LRCPath: item.path, SongID: item.song.Hash, SongTitle: item.song.Title, SongArtist: item.song.Artist})
	}
	if len(result.Matched) > 0 {
		if err := db.RecordMutation(ctx); err != nil {
			return result, err
		}
		s.publish("lyrics_import")
	}
	return result, nil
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
	if deletedHash == hash {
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
