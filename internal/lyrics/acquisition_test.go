package lyrics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

const testTTML = `<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:02.000"><span begin="00:01.000" end="00:02.000">Hello</span></p></div></body></tt>`

func newLyricsService(t *testing.T, serverURL string) *Service {
	t.Helper()
	service, err := New(Options{DBPath: filepath.Join(t.TempDir(), "openkara.db"), AMLLBaseURL: serverURL, LRCLIBURL: serverURL, LrcAPIURL: serverURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	return service
}

func TestServiceSaveReadOffsetDelete(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "song1", "x.mp3", "Title", "Artist", 100000); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "song1", "[offset:250]\n[00:01.00]hello"); err != nil {
		t.Fatal(err)
	}
	doc, err := service.Lyrics(ctx, "song1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Timing != model.LyricsTimingLine || doc.Source == nil || *doc.Source != model.LyricsSourceManual || doc.OffsetMS != 250 {
		t.Fatalf("bad doc: %+v", doc)
	}
	if err := service.SetOffset(ctx, "song1", -30); err != nil {
		t.Fatal(err)
	}
	doc, err = service.Lyrics(ctx, "song1", nil)
	if err != nil || doc.OffsetMS != -30 {
		t.Fatalf("bad offset doc: %+v err=%v", doc, err)
	}
	if err := service.Delete(ctx, "song1"); err != nil {
		t.Fatal(err)
	}
	entry, err := service.cacheEntry(ctx, "song1")
	if err != nil || entry != nil {
		t.Fatalf("cache should be removed: %+v err=%v", entry, err)
	}
}

func TestAMLLFetchesConfidentWordTimedLyrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/lyrics/search":
			if r.URL.Query().Get("musicName") != "Yellow" || r.URL.Query().Get("artistName") != "Coldplay" {
				t.Errorf("bad query: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"status":200,"data":{"items":[{"id":42,"filename":"yellow.ttml","musicNames":["Yellow"],"artistNames":["Coldplay"]}],"pagination":{"page":1,"pageSize":5,"total":1,"totalPages":1,"hasMore":false}}}`)
		case "/v1/lyrics/get":
			if r.URL.Query().Get("id") != "42" {
				t.Errorf("bad id: %s", r.URL.RawQuery)
			}
			lyrics := strings.ReplaceAll(strconv.Quote(testTTML)[1:len(strconv.Quote(testTTML))-1], `\u003c`, `<`)
			fmt.Fprintf(w, `{"status":200,"data":{"id":42,"filename":"yellow.ttml","musicNames":["Yellow"],"artistNames":["Coldplay"],"lyrics":"%s"}}`, lyrics)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewAMLLClient(server.URL)
	raw, err := client.FetchByTrack(context.Background(), LookupQuery{TrackName: "Yellow", ArtistName: "Coldplay"})
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Fatal("expected ttml")
	}
}

func TestLRCLIBAndLrcAPIClients(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/api/get":
			fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":100,"instrumental":false,"syncedLyrics":"[00:01.00]hi"}`)
		case "/jsonapi":
			fmt.Fprint(w, `[{"id":"a","title":"Song","artist":"Artist","duration":100,"score":0.9,"lrc":"[00:01.00]hi"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	duration := uint64(100)
	query := LookupQuery{TrackName: "Song", ArtistName: "Artist", DurationSeconds: &duration}
	lrclib, err := NewLRCLIBClient(server.URL).FetchByTrack(ctx, query)
	if err != nil || lrclib == nil || lrclib.SyncedLyrics == nil || !strings.Contains(*lrclib.SyncedLyrics, "hi") {
		t.Fatalf("bad lrclib: %+v err=%v", lrclib, err)
	}
	lrcapi, err := NewLrcAPIClient(server.URL).FetchByTrack(ctx, query)
	if err != nil || lrcapi == nil || lrcapi.LRC == "" {
		t.Fatalf("bad lrcapi: %+v err=%v", lrcapi, err)
	}
}

func TestServiceFetchOnlineWaterfall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if r.URL.Path == "/v1/lyrics/search" {
			fmt.Fprint(w, `{"status":200,"data":{"items":[],"pagination":{"page":1,"pageSize":5,"total":0,"totalPages":0,"hasMore":false}}}`)
			return
		}
		if r.URL.Path == "/api/get" {
			fmt.Fprint(w, `{"id":1,"trackName":"Song","artistName":"Artist","duration":100,"instrumental":false,"syncedLyrics":"[00:01.00]hi"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "song2", "x.mp3", "Song", "Artist", 100000); err != nil {
		t.Fatal(err)
	}
	result, err := service.FetchOnline(ctx, "song2")
	if err != nil {
		t.Fatal(err)
	}
	if result.Document.Source == nil || *result.Document.Source != model.LyricsSourceLRCLib || len(result.Document.Lines) != 1 || result.WordTimedCheckedAt == nil {
		t.Fatalf("bad result: %+v", result)
	}
}

func TestAMLLMatching(t *testing.T) {
	items := []amllSongItem{{ID: 1, MusicNames: []string{"Yellow (Official Video)"}, ArtistNames: []string{"Coldplay"}}, {ID: 2, MusicNames: []string{"Other"}, ArtistNames: []string{"Coldplay"}}}
	if got := selectConfidentAMLLIndex(LookupQuery{TrackName: "Yellow", ArtistName: "Coldplay"}, items); got != 0 {
		t.Fatalf("bad confident index %d", got)
	}
	if !amllArtistsOverlap("Coldplay feat. X", []string{"Coldplay"}) {
		t.Fatal("expected artist overlap")
	}
}

func TestRejectInvalidAndMalformedInputs(t *testing.T) {
	if _, err := ParseTTML("not xml"); err == nil {
		t.Fatal("expected malformed TTML error")
	}
	lines, err := ParseLRC("[00:xx]bad")
	if err != nil || len(lines) != 0 {
		t.Fatalf("malformed nonnumeric tag should be ignored: lines=%v err=%v", lines, err)
	}
	if _, err := ParseLRC("[00:99.00]bad"); err == nil {
		t.Fatal("invalid seconds should fail")
	}
	service := newLyricsService(t, httptest.NewServer(http.NotFoundHandler()).URL)
	if err := service.Save(context.Background(), "x", ""); err == nil {
		t.Fatal("empty save should fail")
	}
}

func TestBuildPageURLQueryEncoding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, _ := url.QueryUnescape(r.URL.RawQuery); !strings.Contains(got, "track_name=A+B") && !strings.Contains(got, "track_name=A%2BB") {
			t.Errorf("unexpected query encoding %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	_, _ = NewLRCLIBClient(server.URL).FetchByTrack(context.Background(), LookupQuery{TrackName: "A+B", ArtistName: "x"})
}

func TestFetchOnlineRejectsMismatchedLRCLIBMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if r.URL.Path == "/api/get" {
			fmt.Fprint(w, `{"id":1,"trackName":"Unrelated Real Song","artistName":"Someone Else","duration":180,"instrumental":false,"syncedLyrics":"[00:01.00]wrong"}`)
			return
		}
		if r.URL.Path == "/v1/lyrics/search" {
			fmt.Fprint(w, `{"status":200,"data":{"items":[],"pagination":{"page":1,"pageSize":5,"total":0,"totalPages":0,"hasMore":false}}}`)
			return
		}
		if r.URL.Path == "/jsonapi" {
			fmt.Fprint(w, `{"message":"未找到歌词"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "beta", "beta.mp3", "Beta Ballad", "Fixture Artist", 180000); err != nil {
		t.Fatal(err)
	}
	if _, err := service.FetchOnline(ctx, "beta"); err == nil {
		t.Fatal("mismatched LRCLIB lyrics were accepted")
	}
	doc, err := service.Lyrics(ctx, "beta", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Lines) != 0 || doc.RawLRC != "" {
		t.Fatalf("wrong lyrics were attached: %+v", doc)
	}
}

func writeID3LyricsFixture(t *testing.T, path, lyrics string) {
	t.Helper()
	payload := append([]byte{3, 'e', 'n', 'g', 0}, []byte(lyrics)...)
	size := len(payload)
	frame := []byte{'U', 'S', 'L', 'T', byte(size >> 24), byte(size >> 16), byte(size >> 8), byte(size), 0, 0}
	tagBytes := append(frame, payload...)
	tagSize := len(tagBytes)
	header := []byte{'I', 'D', '3', 4, 0, 0, byte(tagSize >> 21 & 0x7f), byte(tagSize >> 14 & 0x7f), byte(tagSize >> 7 & 0x7f), byte(tagSize & 0x7f)}
	data := append(header, tagBytes...)
	data = append(data, make([]byte, 128)...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteAllCachedLyricsReturnsCount(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	for _, id := range []string{"one", "two"} {
		if err := EnsureSongForTest(ctx, service.DB(), id, "x.mp3", "Title", "Artist", 100000); err != nil {
			t.Fatal(err)
		}
		if err := service.Save(ctx, id, "[00:01.00]hello"); err != nil {
			t.Fatal(err)
		}
	}
	count, err := service.DeleteAll(ctx)
	if err != nil || count != 2 {
		t.Fatalf("delete all count %d err %v", count, err)
	}
	for _, id := range []string{"one", "two"} {
		entry, err := service.cacheEntry(ctx, id)
		if err != nil || entry != nil {
			t.Fatalf("entry %s %#v %v", id, entry, err)
		}
	}
}

func TestExtractEmbeddedLyricsReplacesCache(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	libraryRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(libraryRoot, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeID3LyricsFixture(t, filepath.Join(libraryRoot, "media", "embedded.mp3"), "[offset:75]\n[00:01.00]embedded")
	service, err := New(Options{DBPath: filepath.Join(t.TempDir(), "openkara.db"), LibraryRoot: libraryRoot, AMLLBaseURL: server.URL, LRCLIBURL: server.URL, LrcAPIURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "embedded", "media/embedded.mp3", "Title", "Artist", 100000); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "embedded", "[00:02.00]manual"); err != nil {
		t.Fatal(err)
	}
	doc, err := service.ExtractEmbedded(ctx, "embedded")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source == nil || *doc.Source != model.LyricsSourceEmbedded || doc.OffsetMS != 75 || doc.RawLRC == "" {
		t.Fatalf("embedded doc %#v", doc)
	}
	entry, _ := service.cacheEntry(ctx, "embedded")
	if entry == nil || entry.source != "embedded" {
		t.Fatalf("cache was not replaced %#v", entry)
	}
}

func TestLyricsMutationsNotifyHook(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	var calls int
	service, err := New(Options{DBPath: filepath.Join(t.TempDir(), "openkara.db"), AMLLBaseURL: server.URL, LRCLIBURL: server.URL, LrcAPIURL: server.URL, OnMutation: func() { calls++ }})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	ctx := context.Background()
	if err := EnsureSongForTest(ctx, service.DB(), "song", "x.mp3", "Title", "Artist", 100000); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "song", "[00:01.00]hello"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetOffset(ctx, "song", 10); err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, "song"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("mutation calls %d", calls)
	}
}

func TestLyricsMemCacheAndInvalidation(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	service := newLyricsService(t, server.URL)
	ctx := context.Background()
	for _, id := range []string{"song1", "song2"} {
		if err := EnsureSongForTest(ctx, service.DB(), id, "x.mp3", "Title", "Artist", 100000); err != nil {
			t.Fatal(err)
		}
	}

	v0 := service.Version()
	if err := service.Save(ctx, "song1", "[00:01.00]first"); err != nil {
		t.Fatal(err)
	}
	v1 := service.Version()
	if v1 <= v0 {
		t.Fatalf("version did not advance on Save: %d -> %d", v0, v1)
	}

	// Subsequent read should hit in-memory cache without re-querying SQLite.
	doc, err := service.Lyrics(ctx, "song1", nil)
	if err != nil || len(doc.Lines) != 1 || doc.Lines[0].Text != "first" {
		t.Fatalf("cached doc = %+v, err = %v", doc, err)
	}
	if _, ok := service.getMemCache("song1"); !ok {
		t.Fatal("song1 should be present in memCache")
	}
	// Mutating DB behind the service would not be seen while cached, proving cache hit.
	if _, err := service.DB().ExecContext(ctx, `UPDATE lyrics SET offset_ms=999 WHERE song_hash='song1'`); err != nil {
		t.Fatal(err)
	}
	doc, err = service.Lyrics(ctx, "song1", nil)
	if err != nil || doc.OffsetMS != 0 {
		t.Fatalf("expected memCache hit with offset 0, got %+v err=%v", doc, err)
	}

	// SetOffset invalidates and updates cache + increments version.
	if err := service.SetOffset(ctx, "song1", 350); err != nil {
		t.Fatal(err)
	}
	v2 := service.Version()
	if v2 <= v1 {
		t.Fatalf("version did not advance on SetOffset: %d -> %d", v1, v2)
	}
	doc, err = service.Lyrics(ctx, "song1", nil)
	if err != nil || doc.OffsetMS != 350 {
		t.Fatalf("after SetOffset doc = %+v err=%v", doc, err)
	}

	// Save overwrites cache + increments version.
	if err := service.Save(ctx, "song1", "[00:02.00]second"); err != nil {
		t.Fatal(err)
	}
	v3 := service.Version()
	if v3 <= v2 {
		t.Fatalf("version did not advance on second Save: %d -> %d", v2, v3)
	}
	doc, err = service.Lyrics(ctx, "song1", nil)
	if err != nil || len(doc.Lines) != 1 || doc.Lines[0].Text != "second" {
		t.Fatalf("after second Save doc = %+v err=%v", doc, err)
	}

	// Delete evicts from memCache + increments version.
	if err := service.Delete(ctx, "song1"); err != nil {
		t.Fatal(err)
	}
	v4 := service.Version()
	if v4 <= v3 {
		t.Fatalf("version did not advance on Delete: %d -> %d", v3, v4)
	}
	if _, ok := service.getMemCache("song1"); ok {
		t.Fatal("song1 should be evicted after Delete")
	}

	// DeleteAll clears memCache + increments version.
	if err := service.Save(ctx, "song1", "[00:01.00]a"); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "song2", "[00:01.00]b"); err != nil {
		t.Fatal(err)
	}
	vBeforeDelAll := service.Version()
	if _, err := service.DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if service.Version() <= vBeforeDelAll {
		t.Fatal("version did not advance on DeleteAll")
	}
	if _, ok := service.getMemCache("song1"); ok {
		t.Fatal("song1 should be evicted after DeleteAll")
	}
	if _, ok := service.getMemCache("song2"); ok {
		t.Fatal("song2 should be evicted after DeleteAll")
	}

	// InvalidateDeletedSongs evicts from memCache + increments version.
	if err := service.Save(ctx, "song2", "[00:01.00]b"); err != nil {
		t.Fatal(err)
	}
	vBeforeInv := service.Version()
	if err := service.InvalidateDeletedSongs(ctx, []string{"song2"}); err != nil {
		t.Fatal(err)
	}
	if service.Version() <= vBeforeInv {
		t.Fatal("version did not advance on InvalidateDeletedSongs")
	}
	if _, ok := service.getMemCache("song2"); ok {
		t.Fatal("song2 should be evicted after InvalidateDeletedSongs")
	}
}

func TestInvalidateMemoryPicksUpBulkLyricsReplacement(t *testing.T) {
	ctx := context.Background()
	service := newLyricsService(t, "")

	if err := EnsureSongForTest(ctx, service.DB(), "song1", "song.mp3", "Song", "Artist", 100000); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(ctx, "song1", "[offset:0]\n[00:01.00]old"); err != nil {
		t.Fatal(err)
	}
	before, err := service.Lyrics(ctx, "song1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if before.OffsetMS != 0 || len(before.Lines) != 1 || before.Lines[0].Text != "old" {
		t.Fatalf("initial lyrics = %+v", before)
	}

	replacement := "[offset:500]\n[00:01.00]replacement"
	if err := service.db.BatchUpsertLyrics(ctx, []cache.LyricsCacheEntry{{SongHash: "song1", LRC: replacement, Source: "manual", OffsetMS: 500, FetchedAt: unixNow()}}); err != nil {
		t.Fatal(err)
	}
	cached, err := service.Lyrics(ctx, "song1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if cached.OffsetMS != 0 || cached.Lines[0].Text != "old" {
		t.Fatalf("test setup expected memory-cached old lyrics, got %+v", cached)
	}

	service.InvalidateMemory()
	after, err := service.Lyrics(ctx, "song1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if after.OffsetMS != 500 || len(after.Lines) != 1 || after.Lines[0].Text != "replacement" {
		t.Fatalf("replacement lyrics after invalidation = %+v", after)
	}
	if got := after.OffsetMS + 100; got != 600 {
		t.Fatalf("relative phone adjustment against replacement = %d, want 600", got)
	}
}
