package remote

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/snapshot"
)

// A lookup cache hit alone is never consent to sync a duplicate snapshot.
type snapshotPin struct {
	Account, Folder, File string
	IDs                   []string
}

func snapshotIDs(files []driveFile) []string {
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	slices.Sort(ids)
	return ids
}

func (p *GoogleDriveProvider) snapshotChanged(files []driveFile) bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if len(p.snapshotSet) == 0 {
		return len(files) > 1
	}
	return !slices.Equal(p.snapshotSet, snapshotIDs(files))
}

func (p *GoogleDriveProvider) pinSnapshot(files []driveFile, id string) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	p.objectIDs[snapshotObject] = id
	p.snapshotSet = snapshotIDs(files)
}

func (p *GoogleDriveProvider) restoreSnapshotPin(lib model.RegisteredLibrary, pin *snapshotPin) {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	p.snapshotSet = nil
	if pin != nil && pin.Account == lib.AccountID && pin.Folder == lib.RemoteRootLocator && pin.File == p.objectIDs[snapshotObject] {
		p.snapshotSet = pin.IDs
	}
}

func snapshotRevisions(files []driveFile) map[string]string {
	revisions := map[string]string{}
	for _, f := range files {
		revisions[f.ID] = driveRevision(f)
	}
	return revisions
}

func (p *GoogleDriveProvider) offerMatches(files []driveFile) bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.offered == nil || maps.Equal(p.offered, snapshotRevisions(files))
}

// Inspect isolated copies without running migrations on an unknown schema.
// The shared snapshot package owns the rules so the desktop app and the
// mobile app always describe a candidate the same way.
var supportedSnapshotVersion = sync.OnceValues(func() (int, error) {
	db, err := cache.Open(":memory:")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	err = db.QueryRow("PRAGMA user_version").Scan(&v)
	if err != nil {
		return 0, err
	}
	if v != snapshot.SupportedSchemaVersion {
		// The build understands a different schema than the cache package
		// reports; the stricter of the two wins.
		return min(v, snapshot.SupportedSchemaVersion), nil
	}
	return v, nil
})

// previewSong is one song of a downloaded copy, identified by its hash.
type previewSong struct{ hash, label string }

// inspectSongs lists the songs of one downloaded copy by their stable hash.
func inspectSongs(ctx context.Context, path string) ([]previewSong, string) {
	songs, err := snapshot.ReadTitles(ctx, path)
	if err != nil {
		return nil, string(snapshot.ProblemOf(err))
	}
	out := make([]previewSong, 0, len(songs))
	for hash, label := range songs {
		out = append(out, previewSong{hash, label})
	}
	slices.SortFunc(out, func(a, b previewSong) int {
		if a.hash != b.hash {
			return strings.Compare(a.hash, b.hash)
		}
		return strings.Compare(a.label, b.label)
	})
	return out, ""
}

func removePreview(path string) { _ = os.Remove(path); _ = removeSQLiteSidecars(path) }

func (p *GoogleDriveProvider) downloadPreview(ctx context.Context, dir string, file driveFile) (string, []previewSong, string) {
	in, err := p.readRangeByID(ctx, file.ID, 0, -1)
	if errors.Is(err, ErrAuthRequired) {
		return "", nil, "forbidden"
	}
	if err != nil {
		return "", nil, "download"
	}
	defer in.Close()
	out, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return "", nil, "download"
	}
	path := out.Name()
	size := driveObjectChoice(file).Size
	checksum := md5.New() // Drive supplies an MD5 checksum for binary downloads.
	n, err := io.Copy(io.MultiWriter(out, checksum), io.LimitReader(in, size+1))
	if firstError(err, out.Sync(), out.Close()) != nil || n != size || file.MD5Checksum != "" && !strings.EqualFold(file.MD5Checksum, hex.EncodeToString(checksum.Sum(nil))) {
		removePreview(path)
		return "", nil, "download"
	}
	songs, problem := inspectSongs(ctx, path)
	if problem != "" {
		removePreview(path)
		return "", nil, problem
	}
	return path, songs, ""
}

func (p *GoogleDriveProvider) previewSnapshots(ctx context.Context, files []driveFile, choices []ObjectChoice) error {
	byID := map[string]driveFile{}
	for _, f := range files {
		byID[f.ID] = f
	}
	songs := make([]snapshot.SongSet, len(choices))
	partial := false
	for i := range choices {
		c := &choices[i]
		path, list, problem := p.downloadPreview(ctx, "", byID[c.ID])
		if path != "" {
			removePreview(path)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		c.Problem = problem
		partial = partial || problem != ""
		c.Count = len(list)
		set := snapshot.SongSet{}
		for _, song := range list {
			set[song.hash] = song.label
		}
		songs[i] = set
	}
	// The shared snapshot package owns the comparison rules, so the desktop
	// app and the mobile app describe a copy in exactly the same way.
	shared := make([]snapshot.Candidate, len(choices))
	for i, c := range choices {
		shared[i] = snapshot.Candidate{ID: c.ID, Count: c.Count}
	}
	snapshot.MarkUnique(shared, songs, partial)
	for i := range choices {
		choices[i].Unique = shared[i].Unique
		choices[i].Partial = shared[i].Partial
	}

	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	p.offered = snapshotRevisions(files)
	matches := slices.Equal(p.snapshotSet, snapshotIDs(files))
	for i := range choices {
		c := &choices[i]
		c.Changed = len(p.snapshotSet) > 0 && !matches
		c.Selected = matches && p.objectIDs[snapshotObject] == c.ID
		c.Partial = partial

	}
	return nil
}
