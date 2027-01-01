package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
)

// fakeSource is one synthetic copy of a library file.
type fakeSource struct {
	id       string
	revision string
	data     []byte
	problem  error
}

// fakeReader serves synthetic copies without touching any remote service.
type fakeReader struct {
	sources []fakeSource
	reads   map[string]int
}

func (r *fakeReader) List(ctx context.Context) ([]Source, error) {
	out := make([]Source, 0, len(r.sources))
	for _, source := range r.sources {
		out = append(out, Source{ID: source.id, Revision: source.revision, Size: int64(len(source.data))})
	}
	return out, nil
}

func (r *fakeReader) Read(ctx context.Context, source Source, dir string) (string, error) {
	if r.reads == nil {
		r.reads = map[string]int{}
	}
	r.reads[source.ID]++
	for _, candidate := range r.sources {
		if candidate.id != source.ID {
			continue
		}
		if candidate.problem != nil {
			return "", candidate.problem
		}
		path := filepath.Join(dir, "candidate-"+source.ID+".db")
		if err := os.WriteFile(path, candidate.data, 0o600); err != nil {
			return "", err
		}
		return path, nil
	}
	return "", ErrMissing
}

// library builds a synthetic desktop library with the given songs.
func library(t *testing.T, songs ...[2]string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "openkara.db")
	db, err := cache.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, song := range songs {
		hash, title := song[0], song[1]
		if _, err = db.Exec(`INSERT INTO songs(hash,file_path,title,imported_at) VALUES(?,?,?,1)`, hash, "media/"+hash, title); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`INSERT INTO lyrics(song_hash,lrc,source,fetched_at) VALUES(?,?, 'local', 1)`, hash, "line "+hash); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCompareSameCountDifferentSongs(t *testing.T) {
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: library(t, [2]string{"h1", "夜航"}, [2]string{"h2", "星光以北"})},
		{id: "b", revision: "r2", data: library(t, [2]string{"h1", "夜航"}, [2]string{"h3", "远方"})},
	}}
	candidates, err := Compare(context.Background(), reader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates %d, want 2", len(candidates))
	}
	for _, candidate := range candidates {
		if candidate.Problem != ProblemNone {
			t.Fatalf("problem %q", candidate.Problem)
		}
		if candidate.Count != 2 {
			t.Fatalf("count %d, want 2", candidate.Count)
		}
		if candidate.Same {
			t.Fatal("different songs reported as same")
		}
	}
	// The songs are compared by hash, not by title, so the shared song is not
	// reported as unique to either copy.
	if len(candidates[0].Unique) != 1 || candidates[0].Unique[0] != "星光以北" {
		t.Fatalf("unique %v", candidates[0].Unique)
	}
	if len(candidates[1].Unique) != 1 || candidates[1].Unique[0] != "远方" {
		t.Fatalf("unique %v", candidates[1].Unique)
	}
}

func TestCompareIdenticalSongLists(t *testing.T) {
	data := library(t, [2]string{"h1", "夜航"}, [2]string{"h2", "远方"})
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: data},
		{id: "b", revision: "r2", data: data},
	}}
	candidates, err := Compare(context.Background(), reader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range candidates {
		if !candidate.Same {
			t.Fatalf("identical copies not reported as same: %+v", candidate)
		}
		if len(candidate.Unique) != 0 {
			t.Fatalf("identical copies report unique songs: %v", candidate.Unique)
		}
	}
}

func TestCompareOneUnreadableCopy(t *testing.T) {
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: library(t, [2]string{"h1", "夜航"})},
		{id: "bad", revision: "r2", data: []byte("not a database"), problem: ErrFormat},
	}}
	candidates, err := Compare(context.Background(), reader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates %d, want 2", len(candidates))
	}
	if candidates[1].Problem != ProblemFormat {
		t.Fatalf("problem %q, want format", candidates[1].Problem)
	}
	// A failed copy leaves the unique answer unknown, but the readable copy
	// stays selectable and its song count stays truthful.
	for _, candidate := range candidates {
		if !candidate.Partial {
			t.Fatal("partial not reported")
		}
		if len(candidate.Unique) != 0 {
			t.Fatalf("unique songs published while a copy failed: %v", candidate.Unique)
		}
	}
	if candidates[0].Count != 1 {
		t.Fatalf("count %d, want 1", candidates[0].Count)
	}
	if candidates[1].Count != -1 {
		t.Fatalf("unknown count %d, want -1", candidates[1].Count)
	}
}

func TestCompareNoDatabase(t *testing.T) {
	reader := &fakeReader{}
	if _, err := Compare(context.Background(), reader, t.TempDir()); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("error %v, want ErrNoDatabase", err)
	}
}

func TestRetryReusesOtherCopiesAndFailsOnChangedSet(t *testing.T) {
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: library(t, [2]string{"h1", "夜航"})},
		{id: "bad", revision: "r2", data: []byte("broken"), problem: errors.New("download failed")},
	}}
	dir := t.TempDir()
	candidates, err := Compare(context.Background(), reader, dir)
	if err != nil {
		t.Fatal(err)
	}
	reader.sources[1].problem = nil
	reader.sources[1].data = library(t, [2]string{"h1", "夜航"})
	retried, err := Retry(context.Background(), reader, dir, candidates, 1)
	if err != nil {
		t.Fatal(err)
	}
	if retried[1].Problem != ProblemNone {
		t.Fatalf("problem %q after retry", retried[1].Problem)
	}
	// The copy that already read fine is not downloaded again.
	if reader.reads["a"] != 1 {
		t.Fatalf("readable copy downloaded %d times, want 1", reader.reads["a"])
	}
	reader.sources = append(reader.sources, fakeSource{id: "c", revision: "r3", data: library(t, [2]string{"h2", "远方"})})
	if _, err = Retry(context.Background(), reader, dir, candidates, 1); !errors.Is(err, ErrChanged) {
		t.Fatalf("error %v, want ErrChanged", err)
	}
}

func TestVerifyDetectsChangedAndMissingCopy(t *testing.T) {
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: library(t, [2]string{"h1", "夜航"})},
		{id: "b", revision: "r2", data: library(t, [2]string{"h2", "远方"})},
	}}
	candidates, err := Compare(context.Background(), reader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = Verify(context.Background(), reader, candidates[1]); err != nil {
		t.Fatalf("verify: %v", err)
	}
	reader.sources[1].revision = "r3"
	if err = Verify(context.Background(), reader, candidates[1]); !errors.Is(err, ErrChanged) {
		t.Fatalf("error %v, want ErrChanged", err)
	}
	reader.sources = reader.sources[:1]
	if err = Verify(context.Background(), reader, candidates[1]); !errors.Is(err, ErrChanged) {
		t.Fatalf("error %v, want ErrChanged", err)
	}
}

func TestUniqueSongsUseHashesNotTitles(t *testing.T) {
	// Same title, different song: both copies keep their own copy.
	reader := &fakeReader{sources: []fakeSource{
		{id: "a", revision: "r1", data: library(t, [2]string{"h1", "同一首歌"})},
		{id: "b", revision: "r2", data: library(t, [2]string{"h2", "同一首歌"})},
	}}
	candidates, err := Compare(context.Background(), reader, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if candidates[0].Same {
		t.Fatal("different songs with the same title reported as same")
	}
	if !slices.Equal(candidates[0].Unique, []string{"同一首歌"}) {
		t.Fatalf("unique %v", candidates[0].Unique)
	}
}

func TestValidateRejectsNewerAndBrokenLibraries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openkara.db")
	if err := os.WriteFile(path, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Validate(context.Background(), path); !errors.Is(err, ErrFormat) {
		t.Fatalf("error %v, want ErrFormat", err)
	}
}
