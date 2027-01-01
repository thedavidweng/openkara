package remote

import (
	"context"
	"crypto/md5"
	"database/sql"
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
var supportedSnapshotVersion = sync.OnceValues(func() (int, error) {
	db, err := cache.Open(":memory:")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	err = db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
})

type previewSong struct{ hash, label string }

func inspectSongs(ctx context.Context, path string) ([]previewSong, string) {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(path))
	if err != nil {
		return nil, "format"
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var version int
	var check string
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil {
		return nil, "format"
	}
	supported, err := supportedSnapshotVersion()
	if err != nil || version > supported {
		return nil, "version"
	}
	if db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check) != nil || check != "ok" {
		return nil, "format"
	}
	rows, err := db.QueryContext(ctx, `SELECT hash,coalesce(title,''),coalesce(artist,'') FROM songs ORDER BY imported_at DESC, hash`)
	if err != nil {
		return nil, "format"
	}
	defer rows.Close()
	var songs []previewSong
	for rows.Next() {
		var hash, title, artist string
		if rows.Scan(&hash, &title, &artist) != nil {
			return nil, "format"
		}
		label := strings.TrimSpace(title)
		if artist = strings.TrimSpace(artist); artist != "" && label != "" {
			label += " — " + artist
		}
		songs = append(songs, previewSong{hash, label})
	}
	if rows.Err() != nil {
		return nil, "format"
	}
	return songs, ""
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
	songs := make([][]previewSong, len(choices))
	frequency := map[string]int{}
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
		songs[i] = list
		for _, song := range list {
			frequency[song.hash]++
		}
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
		if partial {
			continue
		}
		for _, song := range songs[i] {
			if frequency[song.hash] == 1 && song.label != "" {
				c.Unique = append(c.Unique, song.label)
			}
		}
	}
	return nil
}
