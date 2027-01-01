// Package snapshot compares same-name OpenKara library snapshots and decides
// which copy a device should use.
//
// The desktop app and the mobile app share this package so both present the
// same candidate list, the same per-candidate reading outcome and the same
// "which songs are unique to this copy" answer. Nothing here writes to the
// remote: comparing and choosing never deletes, renames, merges or uploads.
package snapshot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
)

// Problem classifies why one candidate copy could not be read. The values are
// stable so every surface can map them to its own wording.
type Problem string

const (
	// ProblemNone means the copy was read completely.
	ProblemNone Problem = ""
	// ProblemFormat means the file is not a readable OpenKara library.
	ProblemFormat Problem = "format"
	// ProblemVersion means the library uses a newer schema than this build.
	ProblemVersion Problem = "version"
	// ProblemDownload means the copy could not be fetched.
	ProblemDownload Problem = "download"
	// ProblemForbidden means this account may not read the copy.
	ProblemForbidden Problem = "forbidden"
	// ProblemMissing means the copy no longer exists.
	ProblemMissing Problem = "missing"
	// ProblemChanged means the candidate set changed while comparing.
	ProblemChanged Problem = "changed"
)

// ErrNoDatabase means the folder holds no OpenKara library at all.
var ErrNoDatabase = errors.New("no OpenKara library in this folder")

// Candidate is one same-name library copy offered for selection.
type Candidate struct {
	// ID is the provider-stable identifier of the copy.
	ID string
	// Size is the byte size of the library file.
	Size int64
	// Modified is the provider-reported modification time.
	Modified time.Time
	// Count is the number of songs, or -1 when the count is unknown.
	Count int
	// Unique lists the songs that only this copy has, when it is known.
	Unique []string
	// Problem explains why the copy could not be read.
	Problem Problem
	// Partial is true when some candidate failed, so unique songs are unknown.
	Partial bool
	// Same is true when every candidate holds the same songs.
	Same bool
	// revision pins the copy to the exact file version that was compared.
	revision string
}

// Source is one readable copy of a library file.
type Source struct {
	// ID identifies the copy and must stay stable across listings.
	ID string
	// Size is the byte size of the library file.
	Size int64
	// Modified is the provider-reported modification time.
	Modified time.Time
	// Revision pins the copy to one exact file version.
	Revision string
}

// Reader downloads one candidate copy into a private directory and returns the
// path of the downloaded library file.
type Reader interface {
	// Read copies the source into dir and returns the local library path.
	Read(ctx context.Context, source Source, dir string) (string, error)
	// List returns every same-name copy in the folder, in a stable order.
	List(ctx context.Context) ([]Source, error)
}

// Compare reads every same-name copy and describes what each one holds.
//
// The copies are downloaded into a private directory under dir. A copy that
// cannot be read is reported with its Problem so the caller can still offer
// the readable ones.
func Compare(ctx context.Context, reader Reader, dir string) ([]Candidate, error) {
	sources, err := reader.List(ctx)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, ErrNoDatabase
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	candidates := make([]Candidate, len(sources))
	songs := make([]SongSet, len(sources))
	partial := false
	for i, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := Candidate{ID: source.ID, Size: source.Size, Modified: source.Modified, Count: -1, revision: source.Revision}
		path, readErr := reader.Read(ctx, source, dir)
		if path != "" {
			defer os.Remove(path)
		}
		if readErr != nil {
			candidate.Problem = ProblemOf(readErr)
			partial = true
			candidates[i] = candidate
			continue
		}
		titles, titlesErr := ReadTitles(ctx, path)
		if titlesErr != nil {
			candidate.Problem = ProblemOf(titlesErr)
			partial = true
			candidates[i] = candidate
			continue
		}
		candidate.Count = len(titles)
		songs[i] = titles
		candidates[i] = candidate
	}
	MarkUnique(candidates, songs, partial)
	return candidates, nil
}

// compareWith re-reads one copy and reuses the songs of the copies that were
// already read, so a retry never downloads the healthy copies again.
func compareWith(ctx context.Context, reader Reader, dir string, previous []Candidate, index int) ([]Candidate, error) {
	sources, err := reader.List(ctx)
	if err != nil {
		return nil, err
	}
	candidates := make([]Candidate, len(sources))
	songs := make([]SongSet, len(sources))
	partial := false
	for i, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := Candidate{ID: source.ID, Size: source.Size, Modified: source.Modified, Count: -1, revision: source.Revision}
		if i != index {
			// Reuse the copy that was already read, but only while its
			// revision is unchanged.
			candidate.Count = previous[i].Count
			candidate.Problem = previous[i].Problem
			candidates[i] = candidate
			if candidate.Problem != ProblemNone {
				partial = true
			}
			continue
		}
		path, readErr := reader.Read(ctx, source, dir)
		if path != "" {
			defer os.Remove(path)
		}
		if readErr != nil {
			candidate.Problem = ProblemOf(readErr)
			partial = true
			candidates[i] = candidate
			continue
		}
		titles, titlesErr := ReadTitles(ctx, path)
		if titlesErr != nil {
			candidate.Problem = ProblemOf(titlesErr)
			partial = true
			candidates[i] = candidate
			continue
		}
		candidate.Count = len(titles)
		songs[i] = titles
		candidates[i] = candidate
	}
	if partial {
		// A copy that failed earlier is still unknown, so no unique song list
		// can be published for the whole set.
		for i := range candidates {
			if candidates[i].Problem != ProblemNone {
				songs[i] = nil
			}
		}
	}
	MarkUnique(candidates, songs, partial)
	return candidates, nil
}

// Retry re-reads one failed copy and re-compares the whole set.
//
// The other copies are reused, but only while the candidate set is unchanged.
// A changed set is reported as ProblemChanged so the caller asks again.
func Retry(ctx context.Context, reader Reader, dir string, previous []Candidate, index int) ([]Candidate, error) {
	if index < 0 || index >= len(previous) || previous[index].Problem == ProblemNone {
		return nil, fmt.Errorf("%w: candidate is readable", ErrChanged)
	}
	sources, err := reader.List(ctx)
	if err != nil {
		return nil, err
	}
	if len(sources) != len(previous) {
		return nil, fmt.Errorf("%w: candidate set changed", ErrChanged)
	}
	for i, source := range sources {
		if source.ID != previous[i].ID || source.Revision != previous[i].revision {
			return nil, fmt.Errorf("%w: candidate set changed", ErrChanged)
		}
	}
	return compareWith(ctx, reader, dir, previous, index)
}

// Verify reports whether the chosen copy is still the copy that was compared.
//
// It fails when the folder gained or lost copies, when a copy was replaced by
// a new version, or when the chosen copy itself is gone.
func Verify(ctx context.Context, reader Reader, chosen Candidate) error {
	sources, err := reader.List(ctx)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return fmt.Errorf("%w: no library left", ErrChanged)
	}
	found := false
	for _, source := range sources {
		if source.ID != chosen.ID {
			continue
		}
		found = true
		if source.Revision != chosen.revision {
			return fmt.Errorf("%w: copy was replaced", ErrChanged)
		}
	}
	if !found {
		return fmt.Errorf("%w: chosen copy is gone", ErrChanged)
	}
	return nil
}

// Revision exposes the compared file version so callers can store it.
func (c Candidate) Revision() string { return c.revision }

// SongSet holds the songs of one candidate copy, keyed by the stable song
// hash. A nil set means the copy could not be read.
type SongSet map[string]string

// MarkUnique records which songs only one candidate has.
//
// Songs are compared by hash, never by title or by how many songs a copy
// holds. When any candidate failed, no unique list is published: the answer
// would be wrong.
func MarkUnique(candidates []Candidate, songs []SongSet, partial bool) {
	frequency := map[string]int{}
	for _, titles := range songs {
		for hash := range titles {
			frequency[hash]++
		}
	}
	same := !partial && len(candidates) > 1
	for _, count := range frequency {
		if count != len(candidates) {
			same = false
			break
		}
	}
	for i := range candidates {
		candidate := &candidates[i]
		candidate.Partial = partial
		candidate.Same = same
		candidate.Unique = nil
		if partial {
			continue
		}
		for hash, title := range songs[i] {
			if frequency[hash] == 1 {
				candidate.Unique = append(candidate.Unique, title)
			}
		}
		slices.Sort(candidate.Unique)
	}
}

// ReadTitles lists the songs of one library copy by their stable hash.
//
// The map key is the song hash, so callers compare copies by identity rather
// than by title or by how many songs a copy happens to hold.
func ReadTitles(ctx context.Context, path string) (SongSet, error) {
	// Reject an unknown or newer schema before opening the file, so a copy
	// this build cannot read is reported instead of being migrated.
	if err := Validate(ctx, path); err != nil {
		return nil, err
	}
	db, err := cache.Open(path)
	if err != nil {
		return nil, ErrFormat
	}
	defer db.Close()
	list, err := db.ListSongTitleArtists(ctx)
	if err != nil {
		return nil, ErrFormat
	}
	titles := make(SongSet, len(list))
	for _, song := range list {
		title := song.Hash
		if song.Title != nil && *song.Title != "" {
			title = *song.Title
		}
		if song.Artist != nil && *song.Artist != "" {
			title += " — " + *song.Artist
		}
		titles[song.Hash] = title
	}
	return titles, nil
}

// ProblemOf maps a reader error to a stable problem value.
func ProblemOf(err error) Problem {
	switch {
	case errors.Is(err, ErrForbidden):
		return ProblemForbidden
	case errors.Is(err, ErrMissing):
		return ProblemMissing
	case errors.Is(err, ErrVersion):
		return ProblemVersion
	case errors.Is(err, ErrFormat):
		return ProblemFormat
	case errors.Is(err, ErrChanged):
		return ProblemChanged
	default:
		return ProblemDownload
	}
}

// ErrForbidden means this account may not read the copy.
var ErrForbidden = errors.New("access denied")

// ErrMissing means the copy no longer exists.
var ErrMissing = errors.New("library copy is gone")

// ErrVersion means the copy uses a newer schema than this build.
var ErrVersion = errors.New("library schema is newer than this build")

// ErrFormat means the copy is not a readable OpenKara library.
var ErrFormat = errors.New("not a readable OpenKara library")

// ErrChanged means the candidate set changed while comparing.
var ErrChanged = errors.New("the library copies changed")

// Validate reports whether a downloaded library file is a usable OpenKara
// library of a supported schema version.
func Validate(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(path))
	if err != nil {
		return ErrFormat
	}
	defer db.Close()
	var version int
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version < 0 {
		return ErrFormat
	}
	if version > SupportedSchemaVersion {
		return ErrVersion
	}
	var check string
	if db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check) != nil || check != "ok" {
		return ErrFormat
	}
	var count int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('songs','lyrics','stems')").Scan(&count) != nil || count != 3 {
		return ErrFormat
	}
	return nil
}

// SupportedSchemaVersion is the newest library schema this build understands.
const SupportedSchemaVersion = 11

// LibraryFileName is the name of the library file inside a library folder.
const LibraryFileName = "openkara.db"

// LibraryPath joins a directory with the library file name.
func LibraryPath(dir string) string { return filepath.Join(dir, LibraryFileName) }

// TitleLabel joins a song title and artist for display.
func TitleLabel(title, artist string) string {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	if title == "" {
		return artist
	}
	if artist == "" {
		return title
	}
	return title + " — " + artist
}
