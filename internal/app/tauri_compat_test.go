package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
	_ "modernc.org/sqlite"
)

func copyCompatibilityTree(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			copyCompatibilityTree(t, from, to)
			continue
		}
		in, err := os.Open(from)
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			in.Close()
			t.Fatal(err)
		}
		_, copyErr := io.Copy(out, in)
		closeErr := errorsJoin(in.Close(), out.Close())
		if copyErr != nil || closeErr != nil {
			t.Fatalf("copy %s: %v %v", from, copyErr, closeErr)
		}
	}
}

func errorsJoin(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func prepareTauriFixture(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	fixture := filepath.Join("testdata", "tauri-fixture")
	root := filepath.Join(base, "library")
	appDir := filepath.Join(base, "appdata")
	copyCompatibilityTree(t, filepath.Join(fixture, "library"), root)
	copyCompatibilityTree(t, filepath.Join(fixture, "appdata"), appDir)
	configPath := filepath.Join(appDir, "config.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	libraries := raw["libraries"].([]any)
	libraries[0].(map[string]any)["root_path"] = root
	data, err = json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return root, appDir
}

func TestTauriEraLibraryConfigAndCachesRemainReadableAndEditable(t *testing.T) {
	ctx := context.Background()
	root, appDir := prepareTauriFixture(t)
	dbPath := filepath.Join(root, "openkara.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	const embeddedCovers = `SELECT COUNT(*) FROM songs WHERE length(cover_art) > 0`
	const cachedWaveforms = `SELECT COUNT(*) FROM waveforms`
	var versionBefore, covers, waveforms int
	if err := rawDB.QueryRow(`PRAGMA user_version`).Scan(&versionBefore); err != nil {
		t.Fatal(err)
	}
	if err := rawDB.QueryRow(embeddedCovers).Scan(&covers); err != nil {
		t.Fatal(err)
	}
	if err := rawDB.QueryRow(cachedWaveforms).Scan(&waveforms); err != nil {
		t.Fatal(err)
	}
	rawDB.Close()
	if covers == 0 || waveforms == 0 {
		t.Fatalf("fixture must exercise both legacy payloads: covers=%d waveforms=%d", covers, waveforms)
	}
	if versionBefore != 0 {
		t.Fatalf("fixture should exercise unversioned Tauri migration state, got user_version %d", versionBefore)
	}

	cfg, err := config.Open(appDir)
	if err != nil {
		t.Fatal(err)
	}
	settings := cfg.Config()
	if len(settings.Libraries) != 2 || settings.ActiveLibraryID == nil {
		t.Fatalf("library registry not loaded: %#v", settings)
	}
	remoteRegistration := settings.Libraries[1]
	if remoteRegistration.Kind != model.LibraryKindRemote || remoteRegistration.Provider == nil || *remoteRegistration.Provider != model.RemoteProviderDropbox || remoteRegistration.RemoteRootLocator != "OpenKara" || remoteRegistration.ConnectionConfig == nil || remoteRegistration.ConnectionConfig.AppKey != "fixture-app-key" || remoteRegistration.CachedDBPath == nil {
		t.Fatalf("remote library registration did not survive: %#v", remoteRegistration)
	}
	if settings.EffectiveStemMode() != model.StemModeFour || settings.EffectiveModelVariant() != model.ModelVariantHtdemucsFT || !settings.EffectiveEqEnabled() || !settings.EffectiveCrossfadeEnabled() || settings.EffectiveCrossfadeDurationMS() != 4500 {
		t.Fatalf("settings did not survive: %#v", settings)
	}
	if settings.LibrarySortMode == nil || *settings.LibrarySortMode != config.LibrarySortArtistAsc || settings.ThemePreference == nil || *settings.ThemePreference != config.ThemeLight || settings.UpdatePolicy == nil || *settings.UpdatePolicy != config.UpdateManual {
		t.Fatalf("preference fields did not survive: %#v", settings)
	}
	if !settings.EffectiveHideBatchSeparate() || settings.EffectiveCoverArtBackdrop() || !settings.EffectiveLyricsBlurInactive() || !settings.EffectiveHideUpgradeAll() || !settings.EffectiveYoutubeSourceEnabled() || settings.RemoteCacheBytesLimit == nil || *settings.RemoteCacheBytesLimit != 123456789 {
		t.Fatalf("feature settings did not survive: %#v", settings)
	}
	if err := cfg.Update(func(next *config.AppConfig) { value := true; next.CoverArtBackdrop = &value }); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Load(appDir)
	if err != nil || reloaded.CoverArtBackdrop == nil || !*reloaded.CoverArtBackdrop {
		t.Fatalf("config edit did not round-trip: %v %#v", err, reloaded.CoverArtBackdrop)
	}

	librarySvc, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer librarySvc.Close()
	if err := librarySvc.OpenActive(); err != nil {
		t.Fatal(err)
	}
	songs, err := librarySvc.ListSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 3 {
		t.Fatalf("songs %#v", songs)
	}
	byID := map[string]model.Song{}
	for _, song := range songs {
		byID[song.Hash] = song
	}
	regular := byID["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]
	if regular.Title == nil || *regular.Title != "Tauri Song" || len(regular.Languages) != 1 || regular.Languages[0] != "ja" || regular.ArtworkThumbPath == nil || !regular.HasCoverArt {
		t.Fatalf("regular song did not survive: %#v", regular)
	}
	paired := byID["bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"]
	if paired.CdgPath == nil || paired.MediaGContainer == nil || *paired.MediaGContainer != model.MediaGPaired {
		t.Fatalf("paired media+g song did not survive: %#v", paired)
	}
	zipped := byID["cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"]
	if zipped.MediaGContainer == nil || *zipped.MediaGContainer != model.MediaGZip || !zipped.Instrumental {
		t.Fatalf("zip media+g song did not survive: %#v", zipped)
	}
	for _, path := range []string{*regular.ArtworkThumbPath, regular.ArtworkPreviewPath} {
		if !strings.HasSuffix(path, ".jpg") {
			t.Fatalf("embedded cover was not moved to an artwork file: %s", path)
		}
		if st, err := os.Stat(path); err != nil || st.Size() == 0 {
			t.Fatalf("artwork file %s missing: %v", path, err)
		}
	}
	if cover, err := librarySvc.CoverArt(ctx, regular.Hash, model.CoverArtThumb); err != nil || len(cover) == 0 {
		t.Fatalf("cover art from file: %v %d", err, len(cover))
	}
	for portable := range map[string]bool{*regular.FilePath: true, *paired.CdgPath: true, *paired.FilePath: true, *zipped.FilePath: true} {
		if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(portable))); err != nil || st.Size() == 0 {
			t.Fatalf("media artifact %s missing: %v", portable, err)
		}
	}

	lyricsSvc, err := lyrics.New(lyrics.Options{DBPath: dbPath, LibraryRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	defer lyricsSvc.Close()
	doc, err := lyricsSvc.Lyrics(ctx, regular.Hash, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.RawLRC == "" || doc.OffsetMS != -350 || doc.Source == nil || *doc.Source != model.LyricsSourceManual {
		t.Fatalf("lyrics cache did not survive: %#v", doc)
	}
	if err := lyricsSvc.SetOffset(ctx, regular.Hash, -300); err != nil {
		t.Fatal(err)
	}
	doc, _ = lyricsSvc.Lyrics(ctx, regular.Hash, nil)
	if doc.OffsetMS != -300 {
		t.Fatalf("lyrics cache is not editable: %#v", doc)
	}
	probeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var probe sql.NullInt64
	if err := probeDB.QueryRow(`SELECT word_timed_checked_at FROM lyrics WHERE song_hash=?`, regular.Hash).Scan(&probe); err != nil {
		probeDB.Close()
		t.Fatal(err)
	}
	probeDB.Close()
	// Schema 10 looks up line-timed songs again because LRCLIB has word timing now.
	if probe.Valid {
		t.Fatalf("word-timed probe state survived: %#v", probe)
	}

	playlists, err := librarySvc.ListPlaylists(ctx)
	if err != nil || len(playlists) != 1 || playlists[0].Name != "Tauri Playlist" {
		t.Fatalf("playlists did not survive: %v %#v", err, playlists)
	}
	tracks, err := librarySvc.PlaylistSongs(ctx, playlists[0].ID)
	if err != nil || len(tracks) != 2 || tracks[0].Singer == nil || *tracks[0].Singer != "Alice" {
		t.Fatalf("playlist rows did not survive: %v %#v", err, tracks)
	}
	rotation, err := librarySvc.RotationState(ctx)
	if err != nil || !rotation.Active || rotation.CurrentIndex != 1 || len(rotation.SingerNames) != 2 {
		t.Fatalf("rotation did not survive: %v %#v", err, rotation)
	}
	if err := librarySvc.RenamePlaylist(ctx, playlists[0].ID, "Edited Fixture Playlist"); err != nil {
		t.Fatal(err)
	}

	sep := separator.NewService(separator.ServiceOptions{AppDataDir: t.TempDir(), StemMode: model.StemModeTwo, StemStore: librarySvc.SeparatorStemStore()})
	twoRecord, err := librarySvc.SeparatorStemStore().LoadStems(ctx, regular.Hash)
	if err != nil || twoRecord == nil || twoRecord.Mode != model.StemModeTwo || twoRecord.Paths.Accomp == nil {
		t.Fatalf("two-stem row did not survive: %v %#v", err, twoRecord)
	}
	fourRecord, err := librarySvc.SeparatorStemStore().LoadStems(ctx, paired.Hash)
	if err != nil || fourRecord == nil || fourRecord.Mode != model.StemModeFour || fourRecord.ModelVariant != model.ModelVariantHtdemucsFT || fourRecord.Paths.Other == nil {
		t.Fatalf("four-stem row did not survive: %v %#v", err, fourRecord)
	}
	status, err := sep.Status(ctx, regular.Hash)
	if err != nil || status.State != model.SeparationCompleted || !status.CacheHit {
		t.Fatalf("stem status was not hydrated: %v %#v", err, status)
	}

	rawDB, err = sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()
	var versionAfter, streamingRows, playlistStampRows, playableRows, legacyOutboxRows, ftsObjects, freePages, autoVacuum int
	if err := rawDB.QueryRow(`PRAGMA user_version`).Scan(&versionAfter); err != nil {
		t.Fatal(err)
	}
	for query, target := range map[string]*int{
		`SELECT COUNT(*) FROM streaming_track_identities`: &streamingRows,
		`SELECT COUNT(*) FROM playlist_origin_stamps`:     &playlistStampRows,
		`SELECT COUNT(*) FROM playable_matches`:           &playableRows,
		`SELECT COUNT(*) FROM remote_publish_outbox`:      &legacyOutboxRows,
		`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('songs_fts','songs_ai','songs_ad','songs_au') OR name LIKE 'songs_fts\_%' ESCAPE '\'`: &ftsObjects,
		embeddedCovers:          &covers,
		cachedWaveforms:         &waveforms,
		`PRAGMA freelist_count`: &freePages,
		`PRAGMA auto_vacuum`:    &autoVacuum,
	} {
		if err := rawDB.QueryRow(query).Scan(target); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	if covers != 0 || waveforms != 0 || freePages != 0 || autoVacuum != 1 {
		t.Fatalf("upgraded database: covers=%d waveforms=%d free=%d auto_vacuum=%d", covers, waveforms, freePages, autoVacuum)
	}
	if versionAfter != 11 || streamingRows != 1 || playlistStampRows != 1 || playableRows != 1 || legacyOutboxRows != 0 || ftsObjects != 0 {
		t.Fatalf("schema migration or legacy rows changed unexpectedly: version=%d streaming=%d stamps=%d matches=%d outbox=%d fts=%d", versionAfter, streamingRows, playlistStampRows, playableRows, legacyOutboxRows, ftsObjects)
	}
}
