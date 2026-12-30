package library

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
)

func writeWAV(t *testing.T, path string, samples int) {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+samples*2))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint32(8000))
	binary.Write(&b, binary.LittleEndian, uint32(16000))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(samples*2))
	for i := 0; i < samples; i++ {
		binary.Write(&b, binary.LittleEndian, int16(i%100))
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
func pngBytes(t *testing.T) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 100; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func testService(t *testing.T) (*Service, string) {
	t.Helper()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	root := filepath.Join(t.TempDir(), "Library")
	if _, err := s.AddLocalLibrary(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	return s, root
}

func TestDeferredRotationDoesNotFollowLibrarySwitch(t *testing.T) {
	ctx := t.Context()
	svc, _ := testService(t)
	_, _, firstID, err := svc.activeWithID()
	if err != nil {
		t.Fatal(err)
	}
	advance := model.RotationState{SingerNames: []string{"A", "B"}, CurrentIndex: 1, Mode: model.RotationRoundRobin, Active: true}
	save := func() error { return svc.SetRotationStateIfActive(ctx, firstID, advance) }
	second, err := svc.AddLocalLibrary(ctx, t.TempDir())
	if err != nil || second.ActiveLibraryID == nil || *second.ActiveLibraryID == firstID {
		t.Fatalf("second library: %+v, %v", second, err)
	}
	if err := svc.SetRotationState(ctx, model.RotationState{SingerNames: []string{"C"}, Mode: model.RotationSingle}); err != nil {
		t.Fatal(err)
	}
	var mutations []string
	svc.SetMutationHook(func(id string) { mutations = append(mutations, id) })
	if err := save(); err != nil {
		t.Fatal(err)
	}
	got, err := svc.RotationState(ctx)
	if err != nil || len(got.SingerNames) != 1 || got.SingerNames[0] != "C" || len(mutations) != 0 {
		t.Fatalf("stale save changed second library: %+v, mutations=%v, err=%v", got, mutations, err)
	}
	if _, err := svc.SelectLibrary(ctx, &firstID); err != nil {
		t.Fatal(err)
	}
	if err := save(); err != nil {
		t.Fatal(err)
	}
	got, err = svc.RotationState(ctx)
	if err != nil || got.CurrentIndex != 1 || len(mutations) != 1 || mutations[0] != firstID {
		t.Fatalf("active save missing: %+v, mutations=%v, err=%v", got, mutations, err)
	}
}

func TestMutationHookCarriesMutatedLibraryID(t *testing.T) {
	svc, _ := testService(t)
	snap, err := svc.RegistrySnapshot(context.Background())
	if err != nil || snap.ActiveLibraryID == nil {
		t.Fatalf("active snapshot %#v %v", snap, err)
	}
	var got []string
	svc.SetMutationHook(func(id string) { got = append(got, id) })
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(context.Background(), &model.Song{Hash: "song", ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveStemsCache(context.Background(), cache.StemCacheEntry{SongHash: "song", VocalsPath: "stems/song/vocals.wav", SeparatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != *snap.ActiveLibraryID {
		t.Fatalf("mutation IDs %v, want %q", got, *snap.ActiveLibraryID)
	}
}

func TestRootLifecycleAndPortablePaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lib")
	r, err := CreateRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"media", "media-g", "stems", "artwork"} {
		if st, err := os.Stat(filepath.Join(dir, sub)); err != nil || !st.IsDir() {
			t.Fatalf("missing %s", sub)
		}
	}
	if _, err := CreateRoot(dir); err == nil {
		t.Fatal("second create accepted existing marker")
	}
	if _, err := OpenRoot(dir); err != nil {
		t.Fatal(err)
	}
	if r.DBPath() != filepath.Join(dir, "openkara.db") {
		t.Fatal(r.DBPath())
	}
	rel, err := r.ToRelative(filepath.Join(dir, "media", "x.mp3"))
	if err != nil || rel != "media/x.mp3" {
		t.Fatalf("relative %q %v", rel, err)
	}
	if _, err := r.ToRelative(filepath.Join(t.TempDir(), "outside.mp3")); err == nil {
		t.Fatal("outside path accepted")
	}
}

func TestExpandImportPathsDepthAndKinds(t *testing.T) {
	s, _ := testService(t)
	root := t.TempDir()
	writeWAV(t, filepath.Join(root, "one.wav"), 100)
	os.WriteFile(filepath.Join(root, "one.cdg"), []byte("cdg"), 0o644)
	os.WriteFile(filepath.Join(root, "notes.lrc"), []byte("[00:00]x"), 0o644)
	os.WriteFile(filepath.Join(root, "notes.ttml"), []byte("<tt></tt>"), 0o644)
	os.WriteFile(filepath.Join(root, "bad.txt"), []byte("x"), 0o644)
	deep := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, filepath.Join(deep, "deep.wav"), 100)
	tooDeep := filepath.Join(deep, "d")
	os.MkdirAll(tooDeep, 0o755)
	writeWAV(t, filepath.Join(tooDeep, "too.wav"), 100)
	got, err := s.ExpandImportPaths(context.Background(), []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if got.SongCount != 2 || len(got.Paths) != 5 {
		t.Fatalf("unexpected expansion: %#v", got)
	}
	for _, p := range got.Paths {
		if filepath.Base(p) == "bad.txt" || filepath.Base(p) == "too.wav" {
			t.Fatalf("unexpected file included %s", p)
		}
	}
}

func TestImportDedupPairedCDGAndZip(t *testing.T) {
	ctx := context.Background()
	s, libroot := testService(t)
	src := t.TempDir()
	audio := filepath.Join(src, "song.wav")
	writeWAV(t, audio, 8000)
	cdg := filepath.Join(src, "song.cdg")
	os.WriteFile(cdg, []byte("cdg-data"), 0o644)
	res, err := s.ImportSongs(ctx, []string{src}, model.ImportSongsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Imported) != 1 || len(res.Failed) != 0 {
		t.Fatalf("import: %#v", res)
	}
	song := res.Imported[0]
	if song.MediaGContainer == nil || *song.MediaGContainer != model.MediaGPaired || song.CdgPath == nil {
		t.Fatalf("not paired: %+v", song)
	}
	if song.DurationMS != 1000 {
		t.Fatalf("wav duration %d", song.DurationMS)
	}
	if _, err := os.Stat(filepath.Join(libroot, "media-g", song.Hash+".wav")); err != nil {
		t.Fatal("paired audio not copied")
	}
	if _, err := os.Stat(filepath.Join(libroot, "media-g", song.Hash+".cdg")); err != nil {
		t.Fatal("cdg not copied")
	}
	res2, err := s.ImportSongs(ctx, []string{src}, model.ImportSongsOptions{})
	if err != nil || len(res2.Imported) != 1 {
		t.Fatalf("dedup reimport: %v %#v", err, res2)
	}
	songs, err := s.ListSongs(ctx)
	if err != nil || len(songs) != 1 {
		t.Fatalf("dedup rows: %v %#v", err, songs)
	}

	zipPath := filepath.Join(src, "packed.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	aw, _ := zw.Create("track.wav")
	wav, _ := os.ReadFile(audio)
	aw.Write(wav)
	cw, _ := zw.Create("track.cdg")
	cw.Write([]byte("zip-cdg"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zf.Close()
	res3, err := s.ImportSongs(ctx, []string{zipPath}, model.ImportSongsOptions{})
	if err != nil || len(res3.Imported) != 1 {
		t.Fatalf("zip import: %v %#v", err, res3)
	}
	if *res3.Imported[0].MediaGContainer != model.MediaGZip || *res3.Imported[0].OriginalExt != "wav" {
		t.Fatalf("zip metadata: %+v", res3.Imported[0])
	}
}

func TestMetadataFlagsSearchCoverAndProperties(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	src := filepath.Join(t.TempDir(), "meta.wav")
	writeWAV(t, src, 4000)
	res, err := s.ImportSongs(ctx, []string{src}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatalf("%v %#v", err, res)
	}
	id := res.Imported[0].Hash
	if songs, err := s.SearchLibrary(ctx, "custom"); err != nil || len(songs) != 0 {
		t.Fatalf("search before metadata update: %v %#v", err, songs)
	}
	title, artist := "Custom Title", "Custom Artist"
	if err := s.UpdateSongMetadata(ctx, id, &title, &artist); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSongInstrumental(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSongLanguages(ctx, id, []string{"en", "ja"}); err != nil {
		t.Fatal(err)
	}
	songs, err := s.SearchLibrary(ctx, "custom")
	if err != nil || len(songs) != 1 || !songs[0].Instrumental || len(songs[0].Languages) != 2 {
		t.Fatalf("search: %v %#v", err, songs)
	}
	props, err := s.SongProperties(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if props.Format != "WAV" || props.DurationMS != 500 || props.SampleRateHz == nil || *props.SampleRateHz != 8000 {
		t.Fatalf("properties: %+v", props)
	}
	if cover, err := s.CoverArt(ctx, id, model.CoverArtPreview); err != nil || cover != nil {
		t.Fatalf("cover absent should be nil: %v %d", err, len(cover))
	}
}

func TestArtworkDerivativeEncoding(t *testing.T) {
	r, err := CreateRoot(filepath.Join(t.TempDir(), "lib"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := GenerateArtworkDerivatives(r, pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	for size, rel := range map[int]string{ThumbSize: d.ThumbPath, PreviewSize: d.PreviewPath} {
		data, err := os.ReadFile(r.Resolve(rel))
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if format != "jpeg" && format != "webp" || cfg.Width != size || cfg.Height != size {
			t.Fatalf("derivative %s: %s %#v", rel, format, cfg)
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("decode derivative: %v", err)
		}
	}
}

func TestPlaylistsRotationIntegrityAndDelete(t *testing.T) {
	ctx := context.Background()
	s, libroot := testService(t)
	src := filepath.Join(t.TempDir(), "song.wav")
	writeWAV(t, src, 100)
	res, err := s.ImportSongs(ctx, []string{src}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatal("import failed")
	}
	id := res.Imported[0].Hash
	p, err := s.CreatePlaylist(ctx, "Queue")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddSongsToPlaylist(ctx, p.ID, []string{id}); err != nil {
		t.Fatal(err)
	}
	tracks, err := s.PlaylistSongs(ctx, p.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("tracks %#v", tracks)
	}
	singer := "A"
	if err := s.SetPlaylistSongSinger(ctx, p.ID, id, &singer); err != nil {
		t.Fatal(err)
	}
	tracks, _ = s.PlaylistSongs(ctx, p.ID)
	if tracks[0].Singer == nil || *tracks[0].Singer != singer {
		t.Fatalf("singer %#v", tracks[0])
	}
	if err := s.RenamePlaylist(ctx, p.ID, "Renamed Queue"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRotationSingers(ctx, []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	st, err := s.AdvanceRotation(ctx)
	if err != nil || len(st.SingerNames) != 2 || st.CurrentIndex != 1 {
		t.Fatalf("advanced rotation %v %#v", err, st)
	}
	if err := s.DeletePlaylist(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if playlists, err := s.ListPlaylists(ctx); err != nil || len(playlists) != 0 {
		t.Fatalf("deleted playlist %v %#v", err, playlists)
	}

	report, err := s.CheckLibraryIntegrity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.CheckedLocalSongs != 1 || len(report.MissingPrimaryMedia) != 0 {
		t.Fatalf("integrity clean: %+v", report)
	}
	if err := os.Remove(filepath.Join(libroot, *res.Imported[0].FilePath)); err != nil {
		t.Fatal(err)
	}
	report, err = s.CheckLibraryIntegrity(ctx)
	if err != nil || len(report.MissingPrimaryMedia) != 1 {
		t.Fatalf("integrity missing: %v %+v", err, report)
	}
	deleted, err := s.DeleteSongs(ctx, []string{id})
	if err != nil || len(deleted.DeletedSongIDs) != 1 {
		t.Fatalf("delete missing song: %v %+v", err, deleted)
	}
}

func TestSeparatorStoreReadsPortableTauriStemRows(t *testing.T) {
	ctx := context.Background()
	s, root := testService(t)
	stemDir := filepath.Join(root, "stems", "tauri-song")
	if err := os.MkdirAll(stemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vocals.ogg", "drums.ogg", "bass.ogg", "other.ogg"} {
		if err := os.WriteFile(filepath.Join(stemDir, name), []byte("OggS fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "tauri-song", ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	drums, bass, other := "stems/tauri-song/drums.ogg", "stems/tauri-song/bass.ogg", "stems/tauri-song/other.ogg"
	if err := db.UpsertStems(ctx, cache.StemCacheEntry{SongHash: "tauri-song", VocalsPath: "stems/tauri-song/vocals.ogg", SeparatedAt: 1, DrumsPath: &drums, BassPath: &bass, OtherPath: &other, ModelVariant: "htdemucs_ft"}); err != nil {
		t.Fatal(err)
	}
	record, err := s.SeparatorStemStore().LoadStems(ctx, "tauri-song")
	if err != nil || record == nil {
		t.Fatalf("load portable stems: %v %#v", err, record)
	}
	if record.Mode != model.StemModeFour || record.ModelVariant != model.ModelVariantHtdemucsFT || record.Paths.Drums == nil {
		t.Fatalf("portable record %#v", record)
	}
	if *record.Paths.Vocals != filepath.Join(stemDir, "vocals.ogg") {
		t.Fatalf("resolved vocals %q", *record.Paths.Vocals)
	}
	records, err := s.SeparatorStemStore().ListStems(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("list portable stems: %v %#v", err, records)
	}
}

func TestRegistrySnapshotRenameAndSelect(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rootA := filepath.Join(t.TempDir(), "A")
	rootB := filepath.Join(t.TempDir(), "B")
	snap, err := s.AddLocalLibrary(ctx, rootA)
	if err != nil || len(snap.Libraries) != 1 || snap.ActiveLibraryID == nil {
		t.Fatalf("add A: %v %#v", err, snap)
	}
	snap, err = s.AddLocalLibrary(ctx, rootB)
	if err != nil || len(snap.Libraries) != 2 {
		t.Fatalf("add B: %v %#v", err, snap)
	}
	if got := filepath.Base(rootB); snap.Libraries[1].DisplayName != got {
		t.Fatalf("display name %q", snap.Libraries[1].DisplayName)
	}
	if _, err := s.RenameLibrary(ctx, snap.Libraries[1].ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	idA := snap.Libraries[0].ID
	snap, err = s.SelectLibrary(ctx, &idA)
	if err != nil || snap.ActiveLibraryID == nil || *snap.ActiveLibraryID != idA {
		t.Fatalf("select: %v %#v", err, snap)
	}
	res, err := s.DeleteLibrary(ctx, idA, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Registry.Libraries) != 1 || res.Registry.Libraries[0].DisplayName != "Renamed" {
		t.Fatalf("delete result: %#v", res.Registry)
	}
	if _, err := os.Stat(rootA); err != nil {
		t.Fatal("deleteFiles=false removed library files")
	}
	idB := res.Registry.Libraries[0].ID
	res, err = s.DeleteLibrary(ctx, idB, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Registry.Libraries) != 0 {
		t.Fatalf("deleteFiles=true registry: %#v", res.Registry)
	}
	if _, err := os.Stat(rootB); !os.IsNotExist(err) {
		t.Fatalf("deleteFiles=true kept library files: %v", err)
	}
}

func TestRemoveMissingLibraryEntriesRemovesOnlyStillBrokenRows(t *testing.T) {
	ctx := context.Background()
	s, libroot := testService(t)
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	missingRel := "media/missing.mp3"
	healthyRel := "media/healthy.mp3"
	if err := os.MkdirAll(filepath.Join(libroot, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libroot, healthyRel), []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, song := range []*model.Song{
		{Hash: "missing", FilePath: &missingRel, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1},
		{Hash: "healthy", FilePath: &healthyRel, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1},
		{Hash: "remote", FilePath: &missingRel, AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1},
	} {
		if err := db.UpsertSong(ctx, song); err != nil {
			t.Fatal(err)
		}
	}
	result, err := s.RemoveMissingLibraryEntries(ctx, []string{"missing", "healthy", "remote", "unknown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.DeletedSongHashes) != 1 || result.DeletedSongHashes[0] != "missing" {
		t.Fatalf("removed ids: %#v", result)
	}
	if len(result.SkippedSongHashes) != 3 {
		t.Fatalf("skipped ids: %#v", result)
	}
	for hash, wantExists := range map[string]bool{"missing": false, "healthy": true, "remote": true} {
		song, err := db.GetSong(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if (song != nil) != wantExists {
			t.Fatalf("song %s exists=%v want %v", hash, song != nil, wantExists)
		}
	}
}

func TestPlaylistRenameAndDeleteService(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	p, err := s.CreatePlaylist(ctx, "Party")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RenamePlaylist(ctx, p.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	playlists, err := s.ListPlaylists(ctx)
	if err != nil || len(playlists) != 1 || playlists[0].Name != "Renamed" {
		t.Fatalf("rename: %v %#v", err, playlists)
	}
	if err := s.DeletePlaylist(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	playlists, err = s.ListPlaylists(ctx)
	if err != nil || len(playlists) != 0 {
		t.Fatalf("delete: %v %#v", err, playlists)
	}
}

func TestOpenMovesDatabaseCoverArtToFiles(t *testing.T) {
	ctx := context.Background()
	cfgDir := t.TempDir()
	libroot := filepath.Join(t.TempDir(), "library")
	r, err := CreateRoot(libroot)
	if err != nil {
		t.Fatal(err)
	}
	cover := pngBytes(t)
	audio := filepath.Join(t.TempDir(), "cover.wav")
	writeWAV(t, audio, 100)
	audioBytes, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	hash := SHA256Bytes(audioBytes)
	if err := copyAtomic(audio, filepath.Join(r.Path(), "media", hash+".wav")); err != nil {
		t.Fatal(err)
	}
	cdb, err := cache.Open(r.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	rel := "media/" + hash + ".wav"
	ext := "wav"
	err = cdb.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &rel, AudioSourceKind: model.AudioSourceOriginal, Title: &rel, DurationMS: 1, ImportedAt: 1, OriginalExt: &ext})
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the schema 7 contents: covers as blobs, waveforms in the legacy
	// table, and pages freed by deleted rows.
	if _, err := cdb.ExecContext(ctx, `PRAGMA auto_vacuum = NONE; VACUUM;
		CREATE TABLE filler (data BLOB); INSERT INTO filler VALUES (zeroblob(200000)); DROP TABLE filler;
		PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	if _, err := cdb.ExecContext(ctx, `UPDATE songs SET cover_art=? WHERE hash=?`, cover, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := cdb.ExecContext(ctx, `INSERT INTO waveforms(song_hash,buckets,peaks) VALUES(?,24,?)`, hash, []byte{1}); err != nil {
		t.Fatal(err)
	}
	var free int
	if err := cdb.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil || free == 0 {
		t.Fatalf("fixture should have free pages: %v %d", err, free)
	}
	cdb.Close()
	cfg, err := config.Open(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddLocalLibrary(ctx, libroot); err != nil {
		t.Fatal(err)
	}
	thumb, err := s.CoverArt(ctx, hash, model.CoverArtThumb)
	if err != nil {
		t.Fatal(err)
	}
	cfgImg, format, err := image.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || format != "jpeg" && format != "webp" || cfgImg.Width != ThumbSize {
		t.Fatalf("thumb: %v %s %#v", err, format, cfgImg)
	}
	preview, err := s.CoverArt(ctx, hash, model.CoverArtPreview)
	if err != nil {
		t.Fatal(err)
	}
	cfgImg, _, err = image.DecodeConfig(bytes.NewReader(preview))
	if err != nil || cfgImg.Width != PreviewSize {
		t.Fatalf("preview: %v %#v", err, cfgImg)
	}
	raw, err := sql.Open("sqlite", cache.SQLiteDSN(r.DBPath()))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var version, blobData, legacyShells, autoVacuum int
	for query, target := range map[string]*int{
		`PRAGMA user_version`:   &version,
		`PRAGMA freelist_count`: &free,
		`PRAGMA auto_vacuum`:    &autoVacuum,
		`SELECT (SELECT COUNT(*) FROM songs WHERE cover_art IS NOT NULL AND length(cover_art) > 0) + (SELECT COUNT(*) FROM waveforms)`:                  &blobData,
		`SELECT (SELECT COUNT(*) FROM pragma_table_info('songs') WHERE name='cover_art') + (SELECT COUNT(*) FROM sqlite_master WHERE name='waveforms')`: &legacyShells,
	} {
		if err := raw.QueryRow(query).Scan(target); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	if version != 11 || blobData != 0 || legacyShells != 2 || free != 0 || autoVacuum != 1 {
		t.Fatalf("migrated database: version=%d blobData=%d shells=%d free=%d auto_vacuum=%d", version, blobData, legacyShells, free, autoVacuum)
	}
	var legacyCover sql.NullString
	if err := raw.QueryRow(`SELECT hex(cover_art) FROM songs WHERE hash=?`, hash).Scan(&legacyCover); err != nil {
		t.Fatalf("schema 7 cover-art query fails: %v", err)
	}
	if _, err := raw.Exec(`INSERT INTO waveforms(song_hash,buckets,peaks) VALUES(?,24,?)`, hash, []byte{1}); err != nil {
		t.Fatalf("schema 7 waveform write fails: %v", err)
	}
}

func testMP4Box(kind string, payload []byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, uint32(len(payload)+8))
	out.WriteString(kind)
	out.Write(payload)
	return out.Bytes()
}

func TestMP4DurationProbeReadsMovieHeaderInFragmentedMP4(t *testing.T) {
	mvhd := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhd[12:16], 1000)
	binary.BigEndian.PutUint32(mvhd[16:20], 46487)
	data := testMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41"))
	data = append(data, testMP4Box("moov", testMP4Box("mvhd", mvhd))...)
	data = append(data, testMP4Box("mvex", nil)...)
	if got := mp4DurationProbe(bytes.NewReader(data)); got != 46487 {
		t.Fatalf("fragmented mp4 duration %d", got)
	}
}

func TestImportAttachesHighestPriorityLyricsSidecarAndOutbox(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	src := t.TempDir()
	audio := filepath.Join(src, "song.wav")
	writeWAV(t, audio, 8000)
	if err := os.WriteFile(filepath.Join(src, "song.lrc"), []byte("[00:01.00] lrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.ImportSongs(ctx, []string{audio}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatalf("import: %v %#v", err, res)
	}
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := db.GetLyrics(ctx, res.Imported[0].Hash)
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil || entry.Source != "sidecar" || entry.LRC != "[00:01.00] lrc" {
		t.Fatalf("lyrics %#v", entry)
	}
}

func TestImportSongsUsesExplicitCdgChoiceAndExcludesAmbiguousAutomaticMatch(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	dir := t.TempDir()
	mp3 := filepath.Join(dir, "song.mp3")
	wav := filepath.Join(dir, "song.wav")
	cdg := filepath.Join(dir, "song.cdg")
	if err := os.WriteFile(mp3, []byte("not really mp3, but unique"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, wav, 8000)
	if err := os.WriteFile(cdg, []byte{1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := s.ImportSongs(ctx, []string{mp3, wav, cdg}, model.ImportSongsOptions{ExplicitCdgByAudioPath: map[string]string{wav: cdg}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Imported) != 2 || len(result.Failed) != 0 {
		t.Fatalf("result %#v", result)
	}
	mediaG, plain := 0, 0
	for _, song := range result.Imported {
		if song.IsMediaG() {
			mediaG++
		} else {
			plain++
		}
	}
	if mediaG != 1 || plain != 1 {
		t.Fatalf("explicit choice imports %#v", result.Imported)
	}
}

func TestImportSongsLeavesAmbiguousSameStemAudioUnpairedWithoutChoice(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	dir := t.TempDir()
	mp3 := filepath.Join(dir, "song.mp3")
	wav := filepath.Join(dir, "song.wav")
	cdg := filepath.Join(dir, "song.cdg")
	if err := os.WriteFile(mp3, []byte("mp3 unique"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, wav, 8000)
	if err := os.WriteFile(cdg, []byte{1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := s.ImportSongs(ctx, []string{mp3, wav, cdg}, model.ImportSongsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Imported) != 2 {
		t.Fatalf("result %#v", result)
	}
	for _, song := range result.Imported {
		if song.IsMediaG() {
			t.Fatalf("ambiguous CDG was paired without an explicit choice: %#v", result.Imported)
		}
	}
}

func TestImportCandidateDetailsIncludeFormatSizeBitrateAndDuration(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	audio := filepath.Join(t.TempDir(), "song.wav")
	writeWAV(t, audio, 8000)
	details, err := s.GetImportCandidateDetails(ctx, []string{audio})
	if err != nil {
		t.Fatal(err)
	}
	if len(details) != 1 {
		t.Fatalf("details %#v", details)
	}
	got := details[0]
	if got.Path != audio || got.Format != "WAV" || got.FileSizeBytes == 0 {
		t.Fatalf("basic details %#v", got)
	}
	if got.DurationMS == nil || *got.DurationMS != 1000 {
		t.Fatalf("duration %#v", got.DurationMS)
	}
	if got.BitRateBps == nil || *got.BitRateBps != 128 {
		t.Fatalf("bit rate %#v", got.BitRateBps)
	}
}

func TestImportLyricsFilesMatchesStemAndMetadata(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	src := t.TempDir()
	audio := filepath.Join(src, "song.wav")
	writeWAV(t, audio, 8000)
	res, err := s.ImportSongs(ctx, []string{audio}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatalf("import: %v %#v", err, res)
	}
	song := res.Imported[0]
	lrc := filepath.Join(src, "song.lrc")
	if err := os.WriteFile(lrc, []byte("[00:01.00] matched\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unmatched := filepath.Join(src, "unmatched.lrc")
	if err := os.WriteFile(unmatched, []byte("[00:01.00] nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := s.ImportLyricsFiles(ctx, []string{lrc, unmatched})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matched) != 1 || result.Matched[0].SongID != song.Hash {
		t.Fatalf("matched %#v", result.Matched)
	}
	if len(result.Unmatched) != 1 || result.Unmatched[0] != unmatched {
		t.Fatalf("unmatched %#v", result.Unmatched)
	}
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := db.GetLyrics(ctx, song.Hash)
	if err != nil || entry == nil || entry.LRC != "[00:01.00] matched\n" || entry.Source != "sidecar" {
		t.Fatalf("stored lyrics %#v %v", entry, err)
	}

	title, artist := "Meta Title", "Meta Artist"
	if err := s.UpdateSongMetadata(ctx, song.Hash, &title, &artist); err != nil {
		t.Fatal(err)
	}
	metadataLRC := filepath.Join(src, "other-name.lrc")
	if err := os.WriteFile(metadataLRC, []byte("[ti:Meta Title]\n[ar:Meta Artist]\n[00:02.00] metadata\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err = s.ImportLyricsFiles(ctx, []string{metadataLRC})
	if err != nil || len(result.Matched) != 1 || result.Matched[0].SongID != song.Hash {
		t.Fatalf("metadata match: %v %#v", err, result)
	}
}

func TestImportLyricsFilesMetadataMatchUsesUnicodeSimpleFold(t *testing.T) {
	ctx := context.Background()
	s, _ := testService(t)
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	artist := "Artist"
	dottedTitle, undottedTitle := "İz", "Iz"
	for i, song := range []struct {
		hash  string
		title *string
	}{
		{hash: "undotted-title", title: &undottedTitle},
		{hash: "dotted-title", title: &dottedTitle},
	} {
		if err := db.UpsertSong(ctx, &model.Song{Hash: song.hash, Title: song.title, Artist: &artist, ImportedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "other-name.lrc")
	if err := os.WriteFile(path, []byte("[ti:iz]\n[ar:artist]\n[00:01.00] lyrics\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := s.ImportLyricsFiles(ctx, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Matched) != 1 || result.Matched[0].SongID != "undotted-title" {
		t.Fatalf("unicode metadata match %#v", result.Matched)
	}
}

func TestListSongsAbsolutizesArtworkWhileDatabaseStaysRelative(t *testing.T) {
	ctx := context.Background()
	s, libroot := testService(t)
	src := t.TempDir()
	audio := filepath.Join(src, "song.wav")
	writeWAV(t, audio, 8000)
	res, err := s.ImportSongs(ctx, []string{audio}, model.ImportSongsOptions{})
	if err != nil || len(res.Imported) != 1 {
		t.Fatalf("import: %v %#v", err, res)
	}
	thumbRel := "artwork/thumb.webp"
	previewRel := "artwork/preview.jpg"
	if err := os.MkdirAll(filepath.Join(libroot, "artwork"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(libroot, filepath.FromSlash(thumbRel)), []byte("thumb"), 0o644)
	os.WriteFile(filepath.Join(libroot, filepath.FromSlash(previewRel)), []byte("preview"), 0o644)
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?, artwork_preview_path=? WHERE hash=?`, thumbRel, previewRel, res.Imported[0].Hash); err != nil {
		t.Fatal(err)
	}
	songs, err := s.ListSongs(ctx)
	if err != nil || len(songs) != 1 {
		t.Fatalf("list: %v %#v", err, songs)
	}
	if songs[0].ArtworkThumbPath == nil || !filepath.IsAbs(*songs[0].ArtworkThumbPath) {
		t.Fatalf("thumb not absolutized: %#v", songs[0].ArtworkThumbPath)
	}
	if songs[0].ArtworkPreviewPath == "" || !filepath.IsAbs(songs[0].ArtworkPreviewPath) {
		t.Fatalf("preview not absolutized: %#v", songs[0].ArtworkPreviewPath)
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT artwork_thumb_path FROM songs WHERE hash=?`, songs[0].Hash).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != thumbRel {
		t.Fatalf("DB artwork path = %q", stored)
	}
	if err := db.QueryRowContext(ctx, `SELECT artwork_preview_path FROM songs WHERE hash=?`, songs[0].Hash).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != previewRel {
		t.Fatalf("DB preview path = %q", stored)
	}
}

func TestActiveRemoteLibraryOpensCachedWorkingCopy(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.AddLocalLibrary(ctx, filepath.Join(t.TempDir(), "local")); err != nil {
		t.Fatal(err)
	}

	remoteRoot := filepath.Join(t.TempDir(), "remote")
	if _, err := CreateRoot(remoteRoot); err != nil {
		t.Fatal(err)
	}
	db, err := cache.Open(filepath.Join(remoteRoot, "openkara.db"))
	if err != nil {
		t.Fatal(err)
	}
	title := "Remote song"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "remote-song", Title: &title, AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}

	songs, err := s.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 || songs[0].Hash != "remote-song" {
		t.Fatalf("remote songs %#v", songs)
	}
}

func mvhdBox(version byte, timescale uint32, duration uint64) []byte {
	body := append([]byte{version, 0, 0, 0}, make([]byte, 100)...)
	if version == 1 {
		binary.BigEndian.PutUint32(body[20:], timescale)
		binary.BigEndian.PutUint64(body[24:], duration)
	} else {
		binary.BigEndian.PutUint32(body[12:], timescale)
		binary.BigEndian.PutUint32(body[16:], uint32(duration))
	}
	box := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(box[0:], uint32(len(box)))
	copy(box[4:], "mvhd")
	copy(box[8:], body)
	return box
}

func TestMP4DurationProbeVersionOne(t *testing.T) {
	payload := append([]byte("freejunk"), mvhdBox(1, 48000, 96000)...)
	if got := mp4DurationProbe(bytes.NewReader(payload)); got != 2000 {
		t.Fatalf("duration %d", got)
	}
}

func oggPage(granule uint64, segments []byte, fill byte) []byte {
	payloadLen := 0
	for _, n := range segments {
		payloadLen += int(n)
	}
	page := make([]byte, 27+len(segments)+payloadLen)
	copy(page, "OggS")
	binary.LittleEndian.PutUint64(page[6:], granule)
	page[26] = byte(len(segments))
	copy(page[27:], segments)
	for i := 27 + len(segments); i < len(page); i++ {
		page[i] = fill
	}
	return page
}

func TestOggDurationProbeParsesSegmentTables(t *testing.T) {
	ident := make([]byte, 30)
	copy(ident, "\x01vorbis")
	binary.LittleEndian.PutUint32(ident[12:], 44100)
	first := oggPage(0, []byte{30}, 0)
	copy(first[27+1:], ident)
	// A segment table with one empty segment ensures a bare OggS byte sequence in
	// the payload is not mistaken for a page header.
	second := oggPage(44100, []byte{4, 0}, 'x')
	copy(second[27+2:], []byte("OggS"))
	payload := append(first, second...)
	if got := oggDurationProbe(bytes.NewReader(payload), false); got != 1000 {
		t.Fatalf("duration %d", got)
	}
}

func TestSeparatedStemStorePersistsPortableRowsAndOutbox(t *testing.T) {
	ctx := context.Background()
	s, libroot := testService(t)
	src := filepath.Join(t.TempDir(), "source.wav")
	writeWAV(t, src, 100)
	imported, err := s.ImportSongs(ctx, []string{src}, model.ImportSongsOptions{})
	if err != nil || len(imported.Imported) != 1 {
		t.Fatalf("import: %v %#v", err, imported)
	}
	songID := imported.Imported[0].Hash
	dir := filepath.Join(libroot, "stems", songID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, stem := range []string{"vocals", "drums", "bass", "other"} {
		writeWAV(t, filepath.Join(dir, stem+".wav"), 2)
	}
	pathString := func(stem string) *string {
		p := filepath.Join(dir, stem+".wav")
		return &p
	}
	record := separator.StemCacheRecord{SongID: songID, Mode: model.StemModeFour, ModelVariant: model.ModelVariantHtdemucs, Paths: model.StemPaths{Vocals: pathString("vocals"), Drums: pathString("drums"), Bass: pathString("bass"), Other: pathString("other")}}
	if err := s.SaveSeparatedStems(ctx, record); err != nil {
		t.Fatal(err)
	}
	entry, err := s.GetStemsCache(ctx, songID)
	if err != nil {
		t.Fatal(err)
	}
	if entry == nil || entry.VocalsPath != "stems/"+songID+"/vocals.wav" || entry.DrumsPath == nil || *entry.DrumsPath != "stems/"+songID+"/drums.wav" || entry.AccompPath != "" {
		t.Fatalf("entry %#v", entry)
	}
}

func TestSelectLibraryRejectsUnavailableRootBeforeActivating(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := filepath.Join(t.TempDir(), "missing")
	snap, err := s.AddLocalLibrary(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	id := *snap.ActiveLibraryID
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectLibrary(ctx, &id); err == nil {
		t.Fatal("missing library activated")
	}
}

func TestRemoveMissingLibraryEntriesOnlyDeletesBrokenLocalSongs(t *testing.T) {
	ctx := context.Background()
	s, root := testService(t)
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	writeWAV(t, filepath.Join(root, "media", "present.wav"), 32)
	for _, song := range []*model.Song{
		{Hash: "missing", AudioSourceKind: model.AudioSourceOriginal, FilePath: strptr("media/missing.wav"), CdgPath: strptr("media-g/missing.cdg"), ImportedAt: 1},
		{Hash: "present", AudioSourceKind: model.AudioSourceOriginal, FilePath: strptr("media/present.wav"), ImportedAt: 1},
		{Hash: "remote", FilePath: strptr("media/remote.wav"), AudioSourceKind: "streaming", ImportedAt: 1},
	} {
		if err := db.UpsertSong(ctx, song); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, "media-g", "missing.cdg")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "media-g", "missing.cdg"), []byte("cdg"), 0o600); err != nil {
		t.Fatal(err)
	}
	stemDir := filepath.Join(root, "stems", "missing")
	if err := os.MkdirAll(stemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stemDir, "vocals.ogg"), []byte("stem"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := s.RemoveMissingLibraryEntries(ctx, []string{"missing", "present", "remote", "unknown"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.DeletedSongHashes) != 1 || result.DeletedSongHashes[0] != "missing" {
		t.Fatalf("deleted %#v", result.DeletedSongHashes)
	}
	if len(result.SkippedSongHashes) != 3 {
		t.Fatalf("skipped %#v", result.SkippedSongHashes)
	}
	if song, err := db.GetSong(ctx, "missing"); err != nil || song != nil {
		t.Fatalf("missing row %#v %v", song, err)
	}
	if song, err := db.GetSong(ctx, "present"); err != nil || song == nil {
		t.Fatalf("present row %#v %v", song, err)
	}
	if _, err := os.Stat(stemDir); !os.IsNotExist(err) {
		t.Fatalf("stem dir still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "media-g", "missing.cdg")); !os.IsNotExist(err) {
		t.Fatalf("cdg still exists: %v", err)
	}
}

func TestIntegrityCleanupDoesNotFollowManagedSymlinks(t *testing.T) {
	ctx := context.Background()
	s, root := testService(t)
	_, db, err := s.active()
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "shared.cdg")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "media-g", "linked")); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "missing-link", AudioSourceKind: model.AudioSourceOriginal, FilePath: strptr("media/missing.wav"), CdgPath: strptr("media-g/linked/shared.cdg"), ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	result, err := s.RemoveMissingLibraryEntries(ctx, []string{"missing-link"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.DeletedSongHashes) != 1 {
		t.Fatalf("deleted %#v", result.DeletedSongHashes)
	}
	if data, err := os.ReadFile(outsideFile); err != nil || string(data) != "keep" {
		t.Fatalf("outside file changed: %q %v", data, err)
	}
}

func strptr(v string) *string { return &v }

func TestRevealTargetsResolveMediaAndStemAvailability(t *testing.T) {
	svc, libroot := testService(t)
	ctx := context.Background()
	mediaRel := "media/song.wav"
	writeWAV(t, filepath.Join(libroot, filepath.FromSlash(mediaRel)), 100)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "song", FilePath: strptr(mediaRel), AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}

	targets, err := svc.RevealTargets(ctx, "song")
	if err != nil {
		t.Fatal(err)
	}
	mediaAbs := filepath.Join(libroot, "media", "song.wav")
	if !targets.SongFile.Available || targets.SongFile.Path == nil || *targets.SongFile.Path != mediaAbs {
		t.Fatalf("song target %#v, want %s", targets.SongFile, mediaAbs)
	}
	stemAbs := filepath.Join(libroot, "stems", "song")
	if targets.Stems.Available || targets.Stems.Path == nil || *targets.Stems.Path != stemAbs {
		t.Fatalf("initial stem target %#v", targets.Stems)
	}
	if err := os.MkdirAll(stemAbs, 0o755); err != nil {
		t.Fatal(err)
	}
	targets, err = svc.RevealTargets(ctx, "song")
	if err != nil {
		t.Fatal(err)
	}
	if !targets.Stems.Available {
		t.Fatalf("stem target %#v", targets.Stems)
	}
	if err := os.Remove(mediaAbs); err != nil {
		t.Fatal(err)
	}
	targets, err = svc.RevealTargets(ctx, "song")
	if err != nil {
		t.Fatal(err)
	}
	if targets.SongFile.Available || targets.SongFile.Path == nil {
		t.Fatalf("missing song target %#v", targets.SongFile)
	}

	if err := db.UpsertSong(ctx, &model.Song{Hash: "remote", AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	targets, err = svc.RevealTargets(ctx, "remote")
	if err != nil {
		t.Fatal(err)
	}
	if targets.SongFile.Available || targets.SongFile.Path != nil {
		t.Fatalf("remote song target %#v", targets.SongFile)
	}
}

func TestSetSongsInstrumentalBatchesMutationNotification(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"batch-one", "batch-two"}
	for i, id := range ids {
		if err := db.UpsertSong(ctx, &model.Song{Hash: id, ImportedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	var updates []string
	svc.SetUpdateHook(func(reason string) { updates = append(updates, reason) })
	if err := svc.SetSongsInstrumental(ctx, ids, true); err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0] != "metadata" {
		t.Fatalf("batched update notifications %v", updates)
	}
	for _, id := range ids {
		got, err := db.GetSong(ctx, id)
		if err != nil || got == nil || !got.Instrumental {
			t.Fatalf("instrumental not updated for %s: %v %#v", id, err, got)
		}
	}
}

func writeMP3WithInvalidCover(t *testing.T, path string) {
	t.Helper()
	picture := []byte("not an image")
	frameBody := append([]byte{0}, []byte("image/jpeg")...)
	frameBody = append(frameBody, 0, 3, 0)
	frameBody = append(frameBody, picture...)
	frame := append([]byte("APIC"), 0, 0, 0, byte(len(frameBody)), 0, 0)
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(frameBody)))
	frame = append(frame, frameBody...)
	size := len(frame)
	header := []byte{'I', 'D', '3', 3, 0, 0, byte(size >> 21 & 0x7f), byte(size >> 14 & 0x7f), byte(size >> 7 & 0x7f), byte(size & 0x7f)}
	if err := os.WriteFile(path, append(header, frame...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExtractEmbeddedCoverArtFailureKeepsExistingCover(t *testing.T) {
	ctx := context.Background()
	svc, root := testService(t)
	rel := "media/bad-cover.mp3"
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeMP3WithInvalidCover(t, path)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "bad-cover", FilePath: &rel, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	oldThumb, oldPreview := "artwork/aa/thumb.jpg", "artwork/aa/preview.jpg"
	for _, rel := range []string{oldThumb, oldPreview} {
		artPath := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(artPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(artPath, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := db.ReplaceArtworkPaths(ctx, "bad-cover", &oldThumb, &oldPreview); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ExtractEmbeddedCoverArt(ctx, "bad-cover"); err == nil {
		t.Fatal("invalid embedded cover extracted successfully")
	}
	rec, err := db.GetArtworkRecord(ctx, "bad-cover")
	if err != nil || rec == nil || rec.ArtworkThumbPath == nil || *rec.ArtworkThumbPath != oldThumb || rec.ArtworkPreviewPath == nil || *rec.ArtworkPreviewPath != oldPreview {
		t.Fatalf("existing cover paths changed %#v: %v", rec, err)
	}
	for _, rel := range []string{oldThumb, oldPreview} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("existing cover file removed: %v", err)
		}
	}
}

func TestDeleteSongsQueuesCloudObjectsBeforeDeletingRows(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	if _, err := CreateRoot(remoteRoot); err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	filePath := "media/song.mp3"
	cdgPath := "media-g/song.cdg"
	if err := db.UpsertSong(ctx, &model.Song{Hash: "song", FilePath: &filePath, CdgPath: &cdgPath, AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStems(ctx, cache.StemCacheEntry{SongHash: "song", VocalsPath: "stems/song/vocals.wav", AccompPath: "stems/song/accompaniment.wav", SeparatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	thumb, preview := "artwork/aa/thumb.jpg", "artwork/aa/preview.jpg"
	if _, _, err := db.ReplaceArtworkPaths(ctx, "song", &thumb, &preview); err != nil {
		t.Fatal(err)
	}
	var queued []string
	svc.SetRemoteObjectDeletionQueue(func(_ context.Context, libraryID string, paths []string) error {
		if libraryID != "remote" {
			t.Fatalf("deletion library %q", libraryID)
		}
		queued = append([]string(nil), paths...)
		return nil
	})

	res, err := svc.DeleteSongs(ctx, []string{"song"})
	if err != nil || len(res.DeletedSongIDs) != 1 || len(res.Failed) != 0 {
		t.Fatalf("delete result %#v err %v", res, err)
	}
	want := map[string]bool{filePath: true, cdgPath: true, "stems/song/vocals.wav": true, "stems/song/accompaniment.wav": true, thumb: true, preview: true}
	if len(queued) != len(want) {
		t.Fatalf("queued paths %v", queued)
	}
	for _, path := range queued {
		if !want[path] {
			t.Fatalf("unexpected queued path %v in %v", path, queued)
		}
		delete(want, path)
	}
	if len(want) != 0 {
		t.Fatalf("missing queued paths %v from %v", want, queued)
	}
	song, err := db.GetSong(ctx, "song")
	if err != nil || song != nil {
		t.Fatalf("song still present %#v err %v", song, err)
	}
	deletedHash, err := db.DeletedMediaHash(ctx, filePath)
	if err != nil || deletedHash != "song" {
		t.Fatalf("deleted media tombstone %q err %v", deletedHash, err)
	}
}

func TestDeleteSongsKeepsLocalMediaWhenCloudDeletionCannotQueue(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	root, err := CreateRoot(remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	filePath := "media/song.mp3"
	cdgPath := "media-g/song.cdg"
	for _, rel := range []string{filePath, cdgPath} {
		abs := root.Resolve(rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "song", FilePath: &filePath, CdgPath: &cdgPath, AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	svc.SetRemoteObjectDeletionQueue(func(context.Context, string, []string) error {
		return errors.New("google drive authorization needs access to all files")
	})

	res, err := svc.DeleteSongs(ctx, []string{"song"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeletedSongIDs) != 0 || len(res.Failed) != 1 {
		t.Fatalf("delete result %#v", res)
	}
	for _, rel := range []string{filePath, cdgPath} {
		if _, err := os.Stat(root.Resolve(rel)); err != nil {
			t.Fatalf("local %s missing after failed queue: %v", rel, err)
		}
	}
	song, err := db.GetSong(ctx, "song")
	if err != nil || song == nil {
		t.Fatalf("song missing after failed queue %#v err %v", song, err)
	}
}

func TestCoverArtFetchesMissingArtworkFile(t *testing.T) {
	ctx := context.Background()
	libroot := filepath.Join(t.TempDir(), "library")
	r, err := CreateRoot(libroot)
	if err != nil {
		t.Fatal(err)
	}
	cdb, err := cache.Open(r.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	thumb, preview := "artwork/ab/thumb_ab_80.jpg", "artwork/ab/preview_ab_256.jpg"
	if err := cdb.UpsertSong(ctx, &model.Song{Hash: "h", AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cdb.ReplaceArtworkPaths(ctx, "h", &thumb, &preview); err != nil {
		t.Fatal(err)
	}
	cdb.Close()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddLocalLibrary(ctx, libroot); err != nil {
		t.Fatal(err)
	}
	var asked []string
	s.SetRemoteObjectReader(func(_ context.Context, rel string) ([]byte, error) {
		asked = append(asked, rel)
		return []byte("jpeg"), nil
	})
	for range 2 {
		got, err := s.CoverArt(ctx, "h", model.CoverArtThumb)
		if err != nil || string(got) != "jpeg" {
			t.Fatalf("cover: %v %q", err, got)
		}
	}
	if len(asked) != 1 || asked[0] != thumb {
		t.Fatalf("remote reads %v, want one read of %s", asked, thumb)
	}
}

func countWALCommitFrames(t *testing.T, walPath string, pageSize int) int {
	t.Helper()
	data, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read wal %s: %v", walPath, err)
	}
	const walHeaderSize = 32
	const frameHeaderSize = 24
	frameSize := frameHeaderSize + pageSize
	if len(data) < walHeaderSize {
		return 0
	}
	commits := 0
	for off := walHeaderSize; off+frameSize <= len(data); off += frameSize {
		dbSizeAfterCommit := binary.BigEndian.Uint32(data[off+4 : off+8])
		if dbSizeAfterCommit != 0 {
			commits++
		}
	}
	return commits
}

func TestDeleteSongsBulkUsesSingleCommitAndIndexedLookups(t *testing.T) {
	ctx := context.Background()
	svc, root, db := benchmarkService(t)
	targets := seedBenchmarkLibrary(t, root, db, 500, 100, true)

	var pageSize int
	if err := db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}

	res, err := svc.DeleteSongs(ctx, targets)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeletedSongIDs) != 100 || len(res.Failed) != 0 {
		t.Fatalf("DeleteSongs result: deleted=%d failed=%d", len(res.DeletedSongIDs), len(res.Failed))
	}

	commits := countWALCommitFrames(t, root.DBPath()+"-wal", pageSize)
	if commits != 1 {
		t.Fatalf("bulk DeleteSongs(100) produced %d SQLite commits, want 1", commits)
	}

	for name, query := range map[string]string{
		"CountArtworkPathReferences": `EXPLAIN QUERY PLAN SELECT COUNT(*) FROM songs WHERE artwork_thumb_path=? OR artwork_preview_path=?`,
		"CountCDGPathReferences":     `EXPLAIN QUERY PLAN SELECT COUNT(*) FROM songs WHERE cdg_path=?`,
	} {
		var args []any
		if name == "CountArtworkPathReferences" {
			args = []any{"artwork/ab/thumb_00001_80.jpg", "artwork/ab/thumb_00001_80.jpg"}
		} else {
			args = []any{"media-g/song-00001.cdg"}
		}
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		_ = rows.Close()
		joined := strings.Join(plan, "\n")
		if strings.Contains(joined, "SCAN songs") || !strings.Contains(joined, "INDEX") {
			t.Fatalf("%s did not use index lookup:\n%s", name, joined)
		}
	}
}

func TestDeleteSongsPartialFailuresAndSharedArtworkPreservation(t *testing.T) {
	ctx := context.Background()
	svc, libroot := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}

	writeManaged := func(rel string) {
		abs := filepath.Join(libroot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sharedThumb := "artwork/aa/shared_thumb.jpg"
	sharedPreview := "artwork/aa/shared_preview.jpg"
	orphanThumb := "artwork/bb/orphan_thumb.jpg"
	orphanPreview := "artwork/bb/orphan_preview.jpg"
	for _, rel := range []string{
		"media/a.mp3", "media/b.mp3", "media/c.mp3", "media/d.mp3",
		sharedThumb, sharedPreview, orphanThumb, orphanPreview,
	} {
		writeManaged(rel)
	}

	for _, item := range []cache.ImportBatchItem{
		{Song: &model.Song{Hash: "a", FilePath: strptr("media/a.mp3"), ArtworkThumbPath: &sharedThumb, ArtworkPreviewPath: sharedPreview, ImportedAt: 1}},
		{Song: &model.Song{Hash: "b", FilePath: strptr("media/b.mp3"), ArtworkThumbPath: &sharedThumb, ArtworkPreviewPath: sharedPreview, ImportedAt: 2}},
		{Song: &model.Song{Hash: "c", FilePath: strptr("media/c.mp3"), ArtworkThumbPath: &orphanThumb, ArtworkPreviewPath: orphanPreview, ImportedAt: 3}},
		{Song: &model.Song{Hash: "d", FilePath: strptr("media/d.mp3"), ArtworkThumbPath: &orphanThumb, ArtworkPreviewPath: orphanPreview, ImportedAt: 4}},
	} {
		if errs := db.BatchImportSongs(ctx, []cache.ImportBatchItem{item}); errs[0] != nil {
			t.Fatal(errs[0])
		}
	}

	res, err := svc.DeleteSongs(ctx, []string{"a", "missing", "a", "c", "d"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.DeletedSongIDs, []string{"a", "c", "d"}) {
		t.Fatalf("DeletedSongIDs = %v, want [a c d]", res.DeletedSongIDs)
	}
	if len(res.Failed) != 2 || res.Failed[0].SongID != "missing" || res.Failed[0].Error.Code != model.ErrSongNotFound ||
		res.Failed[1].SongID != "a" || res.Failed[1].Error.Code != model.ErrSongNotFound {
		t.Fatalf("unexpected Failed: %#v", res.Failed)
	}

	// Shared artwork with remaining song "b" must be preserved.
	for _, rel := range []string{sharedThumb, sharedPreview} {
		if _, err := os.Stat(filepath.Join(libroot, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("shared artwork %s was deleted while still referenced: %v", rel, err)
		}
	}
	// Artwork shared only by deleted songs "c" and "d" must be removed.
	for _, rel := range []string{orphanThumb, orphanPreview} {
		if _, err := os.Stat(filepath.Join(libroot, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("unreferenced artwork %s still exists: %v", rel, err)
		}
	}
}

func TestDeleteSongsRemotePartialQueueFailureAndDBFailure(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	root, err := CreateRoot(remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"ok1", "fail-queue", "ok2"} {
		rel := "media/" + h + ".mp3"
		abs := root.Resolve(rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertSong(ctx, &model.Song{Hash: h, FilePath: &rel, AudioSourceKind: model.AudioSourceOriginalRemote, ImportedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}

	svc.SetRemoteObjectDeletionQueue(func(_ context.Context, _ string, paths []string) error {
		for _, p := range paths {
			if strings.Contains(p, "fail-queue") {
				return errors.New("remote unavailable")
			}
		}
		return nil
	})

	res, err := svc.DeleteSongs(ctx, []string{"ok1", "fail-queue", "ok2"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.DeletedSongIDs, []string{"ok1", "ok2"}) {
		t.Fatalf("DeletedSongIDs = %v, want [ok1 ok2]", res.DeletedSongIDs)
	}
	if len(res.Failed) != 1 || res.Failed[0].SongID != "fail-queue" || res.Failed[0].Error.Code != model.ErrRemoteRepositoryUnavailable {
		t.Fatalf("unexpected Failed: %#v", res.Failed)
	}
	if song, err := db.GetSong(ctx, "fail-queue"); err != nil || song == nil {
		t.Fatalf("failed-queue song was removed from DB: %#v %v", song, err)
	}
	if _, err := os.Stat(root.Resolve("media/fail-queue.mp3")); err != nil {
		t.Fatalf("failed-queue local media was removed: %v", err)
	}
	for _, h := range []string{"ok1", "ok2"} {
		tombstone, err := db.DeletedMediaHash(ctx, "media/"+h+".mp3")
		if err != nil || tombstone != h {
			t.Fatalf("tombstone for %s = %q, %v", h, tombstone, err)
		}
	}

	// Verify DB failure maps to ErrDatabaseUnavailable and keeps local media.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	resDB, err := svc.DeleteSongs(ctx, []string{"fail-queue"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resDB.DeletedSongIDs) != 0 || len(resDB.Failed) != 1 || resDB.Failed[0].Error.Code != model.ErrDatabaseUnavailable {
		t.Fatalf("DB failure result = %#v", resDB)
	}
	if _, err := os.Stat(root.Resolve("media/fail-queue.mp3")); err != nil {
		t.Fatalf("local media removed on DB failure: %v", err)
	}
}

func TestRemoveMissingLibraryEntriesPreservesSharedCDGAndArtwork(t *testing.T) {
	ctx := context.Background()
	svc, libroot := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}

	writeManaged := func(rel string) {
		abs := filepath.Join(libroot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sharedCDG := "media-g/shared.cdg"
	orphanCDG := "media-g/orphan.cdg"
	sharedThumb := "artwork/aa/shared_thumb.jpg"
	orphanThumb := "artwork/bb/orphan_thumb.jpg"
	for _, rel := range []string{"media/keep.mp3", sharedCDG, orphanCDG, sharedThumb, orphanThumb} {
		writeManaged(rel)
	}

	for _, item := range []cache.ImportBatchItem{
		{Song: &model.Song{Hash: "keep", FilePath: strptr("media/keep.mp3"), CdgPath: &sharedCDG, ArtworkThumbPath: &sharedThumb, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1}},
		{Song: &model.Song{Hash: "broken-shared", FilePath: strptr("media/missing1.mp3"), CdgPath: &sharedCDG, ArtworkThumbPath: &sharedThumb, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 2}},
		{Song: &model.Song{Hash: "broken-orphan-1", FilePath: strptr("media/missing2.mp3"), CdgPath: &orphanCDG, ArtworkThumbPath: &orphanThumb, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 3}},
		{Song: &model.Song{Hash: "broken-orphan-2", FilePath: strptr("media/missing3.mp3"), CdgPath: &orphanCDG, ArtworkThumbPath: &orphanThumb, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 4}},
	} {
		if errs := db.BatchImportSongs(ctx, []cache.ImportBatchItem{item}); errs[0] != nil {
			t.Fatal(errs[0])
		}
	}

	res, err := svc.RemoveMissingLibraryEntries(ctx, []string{"broken-orphan-2", "keep", "broken-shared", "broken-orphan-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.DeletedSongHashes, []string{"broken-orphan-1", "broken-orphan-2", "broken-shared"}) {
		t.Fatalf("DeletedSongHashes = %v", res.DeletedSongHashes)
	}
	if !reflect.DeepEqual(res.SkippedSongHashes, []string{"keep"}) {
		t.Fatalf("SkippedSongHashes = %v", res.SkippedSongHashes)
	}
	for _, rel := range []string{sharedCDG, sharedThumb} {
		if _, err := os.Stat(filepath.Join(libroot, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("shared asset %s was deleted while still referenced: %v", rel, err)
		}
	}
	for _, rel := range []string{orphanCDG, orphanThumb} {
		if _, err := os.Stat(filepath.Join(libroot, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("unreferenced asset %s still exists: %v", rel, err)
		}
	}
}

func TestRemoveMissingLibraryEntriesBoundedConcurrentRemoteChecks(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	if _, err := CreateRoot(remoteRoot); err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}

	const total = 20
	hashes := make([]string, total)
	wantDeleted := []string{}
	wantSkipped := []string{}
	for i := 0; i < total; i++ {
		h := fmt.Sprintf("song-%02d", i)
		hashes[total-1-i] = h // Pass unsorted to verify deterministic sorted output.
		rel := "media/" + h + ".mp3"
		if err := db.UpsertSong(ctx, &model.Song{Hash: h, FilePath: &rel, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			wantDeleted = append(wantDeleted, h)
		} else {
			wantSkipped = append(wantSkipped, h)
		}
	}

	var inFlight, maxInFlight atomic.Int32
	svc.SetRemoteObjectExistsHook(func(_ context.Context, libraryID, objectPath string) (bool, error) {
		if libraryID != "remote" {
			return false, fmt.Errorf("unexpected library %q", libraryID)
		}
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		// Even songs are missing on remote, odd songs exist.
		var num int
		if _, err := fmt.Sscanf(filepath.Base(objectPath), "song-%02d.mp3", &num); err != nil {
			return false, err
		}
		return num%2 != 0, nil
	})

	res, err := svc.RemoveMissingLibraryEntries(ctx, hashes)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.DeletedSongHashes, wantDeleted) {
		t.Fatalf("DeletedSongHashes = %v, want %v", res.DeletedSongHashes, wantDeleted)
	}
	if !reflect.DeepEqual(res.SkippedSongHashes, wantSkipped) {
		t.Fatalf("SkippedSongHashes = %v, want %v", res.SkippedSongHashes, wantSkipped)
	}
	if peak := maxInFlight.Load(); peak < 2 || peak > maxRemoteExistsWorkers {
		t.Fatalf("peak remote concurrency = %d, want between 2 and %d", peak, maxRemoteExistsWorkers)
	}

	// Verify fail-fast error propagation cancels in-flight checks and leaves remaining rows intact.
	boom := errors.New("remote stat failed")
	siblingStarted := make(chan struct{}, len(wantSkipped))
	var sawCancel atomic.Bool
	svc.SetRemoteObjectExistsHook(func(checkCtx context.Context, _ string, objectPath string) (bool, error) {
		if strings.Contains(objectPath, "song-01") {
			<-siblingStarted
			return false, boom
		}
		siblingStarted <- struct{}{}
		select {
		case <-checkCtx.Done():
			sawCancel.Store(true)
			return false, checkCtx.Err()
		case <-time.After(2 * time.Second):
			return false, nil
		}
	})
	if _, err := svc.RemoveMissingLibraryEntries(ctx, wantSkipped); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	if !sawCancel.Load() {
		t.Fatal("expected sibling remote existence checks to observe context cancellation")
	}
	remaining, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != len(wantSkipped) {
		t.Fatalf("rows modified despite remote stat error: remaining=%d want=%d", len(remaining), len(wantSkipped))
	}
}

func TestRemoveMissingLibraryEntriesCancelsWhileRemoteChecksQueued(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	if _, err := CreateRoot(remoteRoot); err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}

	const total = maxRemoteExistsWorkers + 8
	hashes := make([]string, total)
	for i := 0; i < total; i++ {
		h := fmt.Sprintf("song-%02d", i)
		hashes[i] = h
		rel := "media/" + h + ".mp3"
		if err := db.UpsertSong(ctx, &model.Song{Hash: h, FilePath: &rel, AudioSourceKind: model.AudioSourceOriginal, ImportedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	started := make(chan struct{}, maxRemoteExistsWorkers)
	release := make(chan struct{})
	var checked atomic.Int32
	svc.SetRemoteObjectExistsHook(func(_ context.Context, _ string, _ string) (bool, error) {
		if checked.Add(1) <= maxRemoteExistsWorkers {
			started <- struct{}{}
			<-release
		}
		// Return missing with no error so workers only stop due to context cancellation
		// on subsequent queued jobs without recording firstErr.
		return false, nil
	})

	go func() {
		for range maxRemoteExistsWorkers {
			<-started
		}
		cancel()
		close(release)
	}()

	res, err := svc.RemoveMissingLibraryEntries(runCtx, hashes)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if len(res.DeletedSongHashes) != 0 || len(res.SkippedSongHashes) != 0 {
		t.Fatalf("expected empty result on cancellation, got deleted=%v skipped=%v", res.DeletedSongHashes, res.SkippedSongHashes)
	}
	if got := checked.Load(); got != maxRemoteExistsWorkers {
		t.Fatalf("checked = %d, want %d (queued checks should not start after cancellation)", got, maxRemoteExistsWorkers)
	}
	remaining, err := db.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != total {
		t.Fatalf("rows modified despite cancellation: remaining=%d want=%d", len(remaining), total)
	}
}

func TestRemoveMissingLibraryEntriesSkipsRowsRepairedDuringRemoteChecks(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	remoteRoot := filepath.Join(t.TempDir(), "remote")
	if _, err := CreateRoot(remoteRoot); err != nil {
		t.Fatal(err)
	}
	cachedDB := filepath.Join(remoteRoot, "openkara.db")
	if err := cfg.Update(func(app *config.AppConfig) {
		app.Libraries = append(app.Libraries, model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "remote", DisplayName: "Remote", CachedDBPath: &cachedDB})
		app.ActiveLibraryID = &app.Libraries[len(app.Libraries)-1].ID
	}); err != nil {
		t.Fatal(err)
	}
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	for hash, rel := range map[string]string{
		"repaired": "media/repaired-old.mp3",
		"stale":    "media/stale.mp3",
	} {
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: strptr(rel), AudioSourceKind: model.AudioSourceOriginal, ImportedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}

	svc.SetRemoteObjectExistsHook(func(_ context.Context, _ string, objectPath string) (bool, error) {
		if objectPath == "media/repaired-old.mp3" {
			if err := db.UpdateSongFilePath(ctx, "repaired", "media/repaired-new.mp3"); err != nil {
				return false, err
			}
		}
		return false, nil
	})

	res, err := svc.RemoveMissingLibraryEntries(ctx, []string{"repaired", "stale"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.DeletedSongHashes, []string{"stale"}) {
		t.Fatalf("DeletedSongHashes = %v, want [stale]", res.DeletedSongHashes)
	}
	if !reflect.DeepEqual(res.SkippedSongHashes, []string{"repaired"}) {
		t.Fatalf("SkippedSongHashes = %v, want [repaired]", res.SkippedSongHashes)
	}
	repaired, err := db.GetSong(ctx, "repaired")
	if err != nil || repaired == nil || repaired.FilePath == nil || *repaired.FilePath != "media/repaired-new.mp3" {
		t.Fatalf("repaired row %#v, %v", repaired, err)
	}
	if stale, err := db.GetSong(ctx, "stale"); err != nil || stale != nil {
		t.Fatalf("stale row %#v, %v", stale, err)
	}
}

func TestRotationStateCacheAndInvalidation(t *testing.T) {
	ctx := t.Context()
	svc, _ := testService(t)
	_, _, firstID, err := svc.activeWithID()
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.SetRotationState(ctx, model.RotationState{
		SingerNames: []string{"Aiko", "Ben"}, CurrentIndex: 0, Mode: model.RotationRoundRobin, Active: true,
	}); err != nil {
		t.Fatal(err)
	}

	// First read hits cache populated by SetRotationState; mutating returned slice must not corrupt cache.
	got, err := svc.RotationState(ctx)
	if err != nil || len(got.SingerNames) != 2 || got.SingerNames[0] != "Aiko" {
		t.Fatalf("initial rotation = %+v, err = %v", got, err)
	}
	got.SingerNames[0] = "Mutated"

	// Mutate SQLite directly behind the service to prove RotationState is served from memory cache.
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetRotationState(ctx, model.RotationState{SingerNames: []string{"SQLiteDirect"}, Active: true}); err != nil {
		t.Fatal(err)
	}
	cached, err := svc.RotationState(ctx)
	if err != nil || len(cached.SingerNames) != 2 || cached.SingerNames[0] != "Aiko" {
		t.Fatalf("expected cached rotation without SQLite query, got %+v err=%v", cached, err)
	}

	// SetRotationSingers updates cache.
	if err := svc.SetRotationSingers(ctx, []string{"Chen", "Dana"}); err != nil {
		t.Fatal(err)
	}
	got, err = svc.RotationState(ctx)
	if err != nil || len(got.SingerNames) != 2 || got.SingerNames[0] != "Chen" {
		t.Fatalf("after SetRotationSingers = %+v, err = %v", got, err)
	}

	// AdvanceRotation updates cache.
	advanced, err := svc.AdvanceRotation(ctx)
	if err != nil || advanced.CurrentIndex != 1 {
		t.Fatalf("AdvanceRotation = %+v, err = %v", advanced, err)
	}
	got, err = svc.RotationState(ctx)
	if err != nil || got.CurrentIndex != 1 {
		t.Fatalf("cached after AdvanceRotation = %+v, err = %v", got, err)
	}

	// Switching active library invalidates cache and reads the new library's rotation state.
	second, err := svc.AddLocalLibrary(ctx, t.TempDir())
	if err != nil || second.ActiveLibraryID == nil {
		t.Fatalf("AddLocalLibrary: %+v, %v", second, err)
	}
	got, err = svc.RotationState(ctx)
	if err != nil || len(got.SingerNames) != 0 || got.Active {
		t.Fatalf("new library rotation leaked previous cache: %+v, err = %v", got, err)
	}

	// Switching back to first library reloads first library's rotation state.
	if _, err := svc.SelectLibrary(ctx, &firstID); err != nil {
		t.Fatal(err)
	}
	got, err = svc.RotationState(ctx)
	if err != nil || len(got.SingerNames) != 2 || got.SingerNames[0] != "Chen" || got.CurrentIndex != 1 {
		t.Fatalf("first library rotation after switch back = %+v, err = %v", got, err)
	}
}

func TestDeleteSongsAnnouncesMutationBeforeAndAfterRowDeletion(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{Hash: "delete-me", ImportedAt: 1}); err != nil {
		t.Fatal(err)
	}
	rowPresentAtMutation := make([]bool, 0, 2)
	svc.SetMutationHook(func(string) {
		song, err := db.GetSong(ctx, "delete-me")
		rowPresentAtMutation = append(rowPresentAtMutation, err == nil && song != nil)
	})
	result, err := svc.DeleteSongs(ctx, []string{"delete-me"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.DeletedSongIDs) != 1 || len(rowPresentAtMutation) < 2 {
		t.Fatalf("delete result %+v mutation row states %v", result, rowPresentAtMutation)
	}
	if !rowPresentAtMutation[0] {
		t.Fatal("mutation was not announced before the first row deletion")
	}
	if rowPresentAtMutation[len(rowPresentAtMutation)-1] {
		t.Fatal("mutation was not announced after the row deletion committed")
	}
}

func TestCheckLibraryIntegrityDetectsMissingEmptySymlinkAndOrphanedAssets(t *testing.T) {
	ctx := context.Background()
	svc, libroot := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	writeFile := func(rel string, data []byte) {
		t.Helper()
		abs := filepath.Join(libroot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Clean local song with primary media, CDG, artwork, and stems.
	writeFile("media/clean.wav", []byte("audio"))
	writeFile("media-g/clean.cdg", []byte("cdg"))
	writeFile("artwork/aa/clean_thumb.jpg", []byte("thumb"))
	writeFile("artwork/aa/clean_preview.jpg", []byte("preview"))
	writeFile("stems/clean/vocals.wav", []byte("v"))
	writeFile("stems/clean/accomp.wav", []byte("a"))
	writeFile("stems/clean/drums.wav", []byte("d"))
	writeFile("stems/clean/bass.wav", []byte("b"))
	writeFile("stems/clean/other.wav", []byte("o"))

	// Zero-byte primary media and zero-byte optional assets (including shared artwork).
	writeFile("media/empty.wav", nil)
	writeFile("media-g/empty.cdg", nil)
	writeFile("artwork/ee/shared_empty.jpg", nil)
	writeFile("stems/empty/vocals.wav", nil)

	// Directory referenced as primary media.
	if err := os.MkdirAll(filepath.Join(libroot, "media", "as-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Outside target for symlinks.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "target.wav")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideSubdir := filepath.Join(outside, "stemdir")
	if err := os.MkdirAll(outsideSubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSubdir, "vocals.wav"), []byte("outside-v"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSubdir, "secret.wav"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlinked file (referenced), unreferenced symlinked file, and symlinked subdir.
	if err := os.Symlink(outsideFile, filepath.Join(libroot, "media", "linked.wav")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(libroot, "artwork", "orphan_link.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSubdir, filepath.Join(libroot, "stems", "linked-song")); err != nil {
		t.Fatal(err)
	}

	// Orphaned regular files across managed directories.
	writeFile("media/z_orphan.wav", []byte("orphan"))
	writeFile("media-g/a_orphan.cdg", []byte("orphan"))
	writeFile("stems/orphan-dir/extra.wav", []byte("orphan"))
	writeFile("artwork/bb/orphan.jpg", []byte("orphan"))

	batch := []cache.ImportBatchItem{
		{Song: &model.Song{
			Hash:               "clean",
			FilePath:           strptr("media/clean.wav"),
			CdgPath:            strptr("media-g/clean.cdg"),
			ArtworkThumbPath:   strptr("artwork/aa/clean_thumb.jpg"),
			ArtworkPreviewPath: "artwork/aa/clean_preview.jpg",
			AudioSourceKind:    model.AudioSourceOriginal,
			ImportedAt:         1,
		}},
		{Song: &model.Song{
			Hash:               "empty",
			FilePath:           strptr("media/empty.wav"),
			CdgPath:            strptr("media-g/empty.cdg"),
			ArtworkThumbPath:   strptr("artwork/ee/shared_empty.jpg"),
			ArtworkPreviewPath: "artwork/ee/shared_empty.jpg",
			AudioSourceKind:    model.AudioSourceOriginal,
			ImportedAt:         2,
		}},
		{Song: &model.Song{
			Hash:             "missing",
			FilePath:         strptr("media/missing.wav"),
			CdgPath:          strptr("media-g/missing.cdg"),
			ArtworkThumbPath: strptr("artwork/ee/shared_empty.jpg"),
			AudioSourceKind:  model.AudioSourceOriginal,
			ImportedAt:       3,
		}},
		{Song: &model.Song{
			Hash:            "invalid-and-dir",
			FilePath:        strptr("media/as-dir"),
			CdgPath:         strptr("../escape.cdg"),
			AudioSourceKind: model.AudioSourceOriginal,
			ImportedAt:      4,
		}},
		{Song: &model.Song{
			Hash:            "symlinked",
			FilePath:        strptr("media/linked.wav"),
			AudioSourceKind: model.AudioSourceOriginal,
			ImportedAt:      5,
		}},
		{Song: &model.Song{
			Hash:            "remote",
			FilePath:        strptr("media/does-not-exist-locally.wav"),
			AudioSourceKind: model.AudioSourceOriginalRemote,
			ImportedAt:      6,
		}},
	}
	for _, err := range db.BatchImportSongs(ctx, batch) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range []cache.StemCacheEntry{
		{
			SongHash:    "clean",
			VocalsPath:  "stems/clean/vocals.wav",
			AccompPath:  "stems/clean/accomp.wav",
			DrumsPath:   strptr("stems/clean/drums.wav"),
			BassPath:    strptr("stems/clean/bass.wav"),
			OtherPath:   strptr("stems/clean/other.wav"),
			SeparatedAt: 1,
		},
		{
			SongHash:    "empty",
			VocalsPath:  "stems/empty/vocals.wav",
			SeparatedAt: 1,
		},
		{
			SongHash:    "symlinked",
			VocalsPath:  "stems/linked-song/vocals.wav",
			SeparatedAt: 1,
		},
	} {
		if err := db.UpsertStems(ctx, st); err != nil {
			t.Fatal(err)
		}
	}

	report, err := svc.CheckLibraryIntegrity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.CheckedLocalSongs != 5 || report.SkippedRemoteSongs != 1 {
		t.Fatalf("counts: checked=%d skipped=%d", report.CheckedLocalSongs, report.SkippedRemoteSongs)
	}

	issueSet := func(issues []model.ManagedAssetIssue) map[model.ManagedAssetIssue]bool {
		m := make(map[model.ManagedAssetIssue]bool, len(issues))
		for _, issue := range issues {
			m[issue] = true
		}
		return m
	}

	wantMissingPrimary := map[model.ManagedAssetIssue]bool{
		{SongHash: "missing", AssetType: "primary_media", Path: "media/missing.wav"}:    true,
		{SongHash: "invalid-and-dir", AssetType: "primary_media", Path: "media/as-dir"}: true,
		{SongHash: "symlinked", AssetType: "primary_media", Path: "media/linked.wav"}:   true,
	}
	if got := issueSet(report.MissingPrimaryMedia); !reflect.DeepEqual(got, wantMissingPrimary) {
		t.Fatalf("MissingPrimaryMedia = %#v, want %#v", got, wantMissingPrimary)
	}

	wantEmptyPrimary := map[model.ManagedAssetIssue]bool{
		{SongHash: "empty", AssetType: "primary_media", Path: "media/empty.wav"}: true,
	}
	if got := issueSet(report.EmptyPrimaryMedia); !reflect.DeepEqual(got, wantEmptyPrimary) {
		t.Fatalf("EmptyPrimaryMedia = %#v, want %#v", got, wantEmptyPrimary)
	}

	wantMissingOptional := map[model.ManagedAssetIssue]bool{
		{SongHash: "missing", AssetType: "cdg", Path: "media-g/missing.cdg"}:                    true,
		{SongHash: "invalid-and-dir", AssetType: "cdg", Path: "../escape.cdg"}:                  true,
		{SongHash: "symlinked", AssetType: "stem_vocals", Path: "stems/linked-song/vocals.wav"}: true,
	}
	if got := issueSet(report.MissingOptionalAssets); !reflect.DeepEqual(got, wantMissingOptional) {
		t.Fatalf("MissingOptionalAssets = %#v, want %#v", got, wantMissingOptional)
	}

	wantEmptyOptional := map[model.ManagedAssetIssue]bool{
		{SongHash: "empty", AssetType: "cdg", Path: "media-g/empty.cdg"}:                       true,
		{SongHash: "empty", AssetType: "artwork_thumb", Path: "artwork/ee/shared_empty.jpg"}:   true,
		{SongHash: "empty", AssetType: "artwork_preview", Path: "artwork/ee/shared_empty.jpg"}: true,
		{SongHash: "empty", AssetType: "stem_vocals", Path: "stems/empty/vocals.wav"}:          true,
		{SongHash: "missing", AssetType: "artwork_thumb", Path: "artwork/ee/shared_empty.jpg"}: true,
	}
	if got := issueSet(report.EmptyOptionalAssets); !reflect.DeepEqual(got, wantEmptyOptional) {
		t.Fatalf("EmptyOptionalAssets = %#v, want %#v", got, wantEmptyOptional)
	}

	wantOrphans := []string{
		"artwork/bb/orphan.jpg",
		"artwork/orphan_link.jpg",
		"media-g/a_orphan.cdg",
		"media/linked.wav",
		"media/z_orphan.wav",
		"stems/linked-song",
		"stems/orphan-dir/extra.wav",
	}
	if !reflect.DeepEqual(report.OrphanedManagedFiles, wantOrphans) {
		t.Fatalf("OrphanedManagedFiles = %#v, want %#v", report.OrphanedManagedFiles, wantOrphans)
	}
}

func TestCheckLibraryIntegrityRefusesSymlinkedTopLevelRoot(t *testing.T) {
	ctx := context.Background()
	svc, libroot := testService(t)
	_, db, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "song.wav"), []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "outside-orphan.wav"), []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}
	mediaDir := filepath.Join(libroot, "media")
	if err := os.RemoveAll(mediaDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, mediaDir); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSong(ctx, &model.Song{
		Hash:            "s1",
		FilePath:        strptr("media/song.wav"),
		AudioSourceKind: model.AudioSourceOriginal,
		ImportedAt:      1,
	}); err != nil {
		t.Fatal(err)
	}

	report, err := svc.CheckLibraryIntegrity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.MissingPrimaryMedia) != 1 || report.MissingPrimaryMedia[0].SongHash != "s1" {
		t.Fatalf("MissingPrimaryMedia = %#v, want s1 missing", report.MissingPrimaryMedia)
	}
	if len(report.OrphanedManagedFiles) != 0 {
		t.Fatalf("OrphanedManagedFiles = %#v, want empty (must not descend into symlinked top-level root)", report.OrphanedManagedFiles)
	}
}

func TestCheckLibraryIntegrityHonorsCanceledContext(t *testing.T) {
	svc, _ := testService(t)
	root, _, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := svc.CheckLibraryIntegrity(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckLibraryIntegrity canceled err = %v, want context.Canceled", err)
	}
	if _, err := scanManagedAssetTrees(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("scanManagedAssetTrees canceled err = %v, want context.Canceled", err)
	}
}
