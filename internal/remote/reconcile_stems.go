package remote

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

var remoteAudioExtensions = map[string]bool{
	"mp3": true, "flac": true, "wav": true, "ogg": true, "m4a": true,
	"aac": true, "wma": true, "opus": true, "aiff": true, "aif": true,
}

func remoteFileExt(path string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	return ext
}

type remoteStemFiles struct {
	vocals string
	accomp string
	drums  string
	bass   string
	other  string
}

func collectStemFiles(order []string) map[string]remoteStemFiles {
	out := make(map[string]remoteStemFiles, len(order)/2)
	for _, path := range order {
		if !strings.HasPrefix(path, "stems/") {
			continue
		}
		rest := path[len("stems/"):]
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 || strings.IndexByte(rest[slash+1:], '/') >= 0 {
			continue
		}
		filename := rest[slash+1:]
		dot := strings.LastIndexByte(filename, '.')
		if dot < 0 {
			continue
		}
		ext := filename[dot+1:]
		lowerExt := ext
		for i := 0; i < len(ext); i++ {
			if ext[i] >= 'A' && ext[i] <= 'Z' {
				lowerExt = strings.ToLower(ext)
				break
			}
		}
		if !remoteAudioExtensions[lowerExt] {
			continue
		}
		stem := filename[:dot]
		entry := out[rest[:slash]]
		switch stem {
		case "vocals":
			if entry.vocals == "" {
				entry.vocals = path
			}
		case "accompaniment":
			if entry.accomp == "" {
				entry.accomp = path
			}
		case "accomp":
			if entry.accomp == "" {
				entry.accomp = path
			}
		case "drums":
			if entry.drums == "" {
				entry.drums = path
			}
		case "bass":
			if entry.bass == "" {
				entry.bass = path
			}
		case "other":
			if entry.other == "" {
				entry.other = path
			}
		default:
			continue
		}
		out[rest[:slash]] = entry
	}
	return out
}

func desiredStemEntry(hash string, files remoteStemFiles, existing *cache.StemCacheEntry, now int64) *cache.StemCacheEntry {
	vocals := files.vocals
	if vocals == "" {
		return nil
	}
	entry := &cache.StemCacheEntry{SongHash: hash, VocalsPath: vocals, SeparatedAt: now, ModelVariant: string(model.ModelVariantHtdemucs)}
	if existing != nil {
		entry.SeparatedAt = existing.SeparatedAt
		entry.ModelVariant = existing.ModelVariant
	}
	if drums, bass, other := files.drums, files.bass, files.other; drums != "" && bass != "" && other != "" {
		entry.DrumsPath = &drums
		entry.BassPath = &bass
		entry.OtherPath = &other
		return entry
	}
	if files.accomp == "" {
		return nil
	}
	entry.AccompPath = files.accomp
	return entry
}

func sameStemEntry(a, b *cache.StemCacheEntry) bool {
	if a == nil || b == nil {
		return a == b
	}
	optionalEqual := func(x, y *string) bool {
		if x == nil || y == nil {
			return x == y
		}
		return *x == *y
	}
	return a.VocalsPath == b.VocalsPath && a.AccompPath == b.AccompPath && optionalEqual(a.DrumsPath, b.DrumsPath) && optionalEqual(a.BassPath, b.BassPath) && optionalEqual(a.OtherPath, b.OtherPath)
}

func localStemFile(root, portable string) bool {
	if portable == "" {
		return false
	}
	path := filepath.Join(root, filepath.FromSlash(portable))
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func stemPathListed(listed map[string]bool, portable string) bool {
	return listed[portable]
}

func stemPathAvailable(libraryRoot string, listed map[string]bool, portable string) bool {
	return localStemFile(libraryRoot, portable) || stemPathListed(listed, portable)
}

func stemEntryPaths(entry *cache.StemCacheEntry) []string {
	if entry == nil || entry.VocalsPath == "" {
		return nil
	}
	paths := []string{entry.VocalsPath}
	if entry.DrumsPath != nil && entry.BassPath != nil && entry.OtherPath != nil {
		return append(paths, *entry.DrumsPath, *entry.BassPath, *entry.OtherPath)
	}
	if entry.AccompPath == "" {
		return nil
	}
	return append(paths, entry.AccompPath)
}

func stemEntryHasUnpublishedLocalFiles(root string, entry *cache.StemCacheEntry, uploaded map[string]bool) bool {
	paths := stemEntryPaths(entry)
	if len(paths) == 0 {
		return false
	}
	unpublished := false
	for _, path := range paths {
		if !localStemFile(root, path) {
			return false
		}
		if !uploaded[path] {
			unpublished = true
		}
	}
	return unpublished
}

func putStemSnapshotCompareArgs(args []any, at int, snapshot *cache.StemCacheEntry) {
	args[at] = snapshot.VocalsPath
	args[at+1] = snapshot.AccompPath
	args[at+2] = snapshot.SeparatedAt
	args[at+3] = snapshot.DrumsPath
	args[at+4] = snapshot.BassPath
	args[at+5] = snapshot.OtherPath
	args[at+6] = snapshot.ModelVariant
}

const (
	stemSnapshotMatchSQL   = `song_hash=? AND vocals_path IS ? AND accomp_path IS ? AND separated_at IS ? AND drums_path IS ? AND bass_path IS ? AND other_path IS ? AND COALESCE(model_variant,'htdemucs') IS ?`
	stemReconcileBatchSize = 250
)

type stemReconcileOp struct {
	hash     string
	desired  *cache.StemCacheEntry
	snapshot *cache.StemCacheEntry
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func stemSnapshotCompareArgs(snapshot *cache.StemCacheEntry) []any {
	args := make([]any, 7)
	putStemSnapshotCompareArgs(args, 0, snapshot)
	return args
}

func deleteStemIfUnchanged(ctx context.Context, exec sqlExecer, hash string, snapshot *cache.StemCacheEntry) (bool, error) {
	args := append([]any{hash}, stemSnapshotCompareArgs(snapshot)...)
	result, err := exec.ExecContext(ctx, `DELETE FROM stems WHERE `+stemSnapshotMatchSQL, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

func upsertStemIfUnchanged(ctx context.Context, exec sqlExecer, desired cache.StemCacheEntry, snapshot *cache.StemCacheEntry) (bool, error) {
	if snapshot == nil {
		result, err := exec.ExecContext(ctx, `INSERT INTO stems (song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,model_variant) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(song_hash) DO NOTHING`,
			desired.SongHash, desired.VocalsPath, desired.AccompPath, desired.SeparatedAt, desired.DrumsPath, desired.BassPath, desired.OtherPath, desired.ModelVariant)
		if err != nil {
			return false, err
		}
		rows, err := result.RowsAffected()
		return rows == 1, err
	}
	args := []any{desired.VocalsPath, desired.AccompPath, desired.SeparatedAt, desired.DrumsPath, desired.BassPath, desired.OtherPath, desired.ModelVariant, desired.SongHash}
	args = append(args, stemSnapshotCompareArgs(snapshot)...)
	result, err := exec.ExecContext(ctx, `UPDATE stems SET vocals_path=?,accomp_path=?,separated_at=?,drums_path=?,bass_path=?,other_path=?,model_variant=? WHERE `+stemSnapshotMatchSQL, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

func execStemStatement(ctx context.Context, stmt *sql.Stmt, args []any) (bool, error) {
	result, err := stmt.ExecContext(ctx, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

func applyStemReconcileBatch(ctx context.Context, db *cache.DB, batch []stemReconcileOp) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	deleteStmt, err := tx.PrepareContext(ctx, `DELETE FROM stems WHERE `+stemSnapshotMatchSQL)
	if err != nil {
		return false, err
	}
	defer deleteStmt.Close()
	insertStmt, err := tx.PrepareContext(ctx, `INSERT INTO stems (song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,model_variant) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(song_hash) DO NOTHING`)
	if err != nil {
		return false, err
	}
	defer insertStmt.Close()
	updateStmt, err := tx.PrepareContext(ctx, `UPDATE stems SET vocals_path=?,accomp_path=?,separated_at=?,drums_path=?,bass_path=?,other_path=?,model_variant=? WHERE `+stemSnapshotMatchSQL)
	if err != nil {
		return false, err
	}
	defer updateStmt.Close()
	batchChanged := false
	var args [16]any
	for _, op := range batch {
		var ok bool
		if op.desired == nil {
			args[0] = op.hash
			putStemSnapshotCompareArgs(args[:], 1, op.snapshot)
			ok, err = execStemStatement(ctx, deleteStmt, args[:8])
		} else {
			desired := op.desired
			if op.snapshot == nil {
				args[0] = desired.SongHash
				args[1] = desired.VocalsPath
				args[2] = desired.AccompPath
				args[3] = desired.SeparatedAt
				args[4] = desired.DrumsPath
				args[5] = desired.BassPath
				args[6] = desired.OtherPath
				args[7] = desired.ModelVariant
				ok, err = execStemStatement(ctx, insertStmt, args[:8])
			} else {
				args[0] = desired.VocalsPath
				args[1] = desired.AccompPath
				args[2] = desired.SeparatedAt
				args[3] = desired.DrumsPath
				args[4] = desired.BassPath
				args[5] = desired.OtherPath
				args[6] = desired.ModelVariant
				args[7] = desired.SongHash
				putStemSnapshotCompareArgs(args[:], 8, op.snapshot)
				ok, err = execStemStatement(ctx, updateStmt, args[:15])
			}
		}
		if err != nil {
			return false, err
		}
		if ok {
			batchChanged = true
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	tx = nil
	return batchChanged, nil
}

func reconcileStemRows(ctx context.Context, db *cache.DB, songs []model.Song, order []string, libraryRoot string, uploaded map[string]bool, mutation func()) (bool, error) {
	stemFiles := collectStemFiles(order)
	var listed map[string]bool
	listedPaths := func() map[string]bool {
		if listed == nil {
			listed = make(map[string]bool, len(order))
			for _, objectPath := range order {
				listed[objectPath] = true
			}
		}
		return listed
	}
	stemRows, err := db.ListStems(ctx)
	if err != nil {
		return false, err
	}
	existingRows := make(map[string]cache.StemCacheEntry, len(stemRows))
	for _, row := range stemRows {
		existingRows[row.SongHash] = row
	}
	var ops []stemReconcileOp
	now := time.Now().Unix()
	for _, song := range songs {
		var existing *cache.StemCacheEntry
		if row, ok := existingRows[song.Hash]; ok {
			row := row
			existing = &row
		}
		desired := desiredStemEntry(song.Hash, stemFiles[song.Hash], existing, now)
		if desired == nil {
			if existing != nil {
				// A separation that finishes after the remote listing is absent from
				// that listing. Its files are local and must not be deleted by stale
				// remote state; publishing uploads them instead.
				if stemEntryHasUnpublishedLocalFiles(libraryRoot, existing, uploaded) {
					continue
				}
				ops = append(ops, stemReconcileOp{hash: song.Hash, snapshot: existing})
			}
			continue
		}
		if !sameStemEntry(existing, desired) {
			if existing != nil && existing.AccompPath != "" && existing.DrumsPath == nil && existing.BassPath == nil && existing.OtherPath == nil && desired.DrumsPath != nil {
				// Optional objects left by an earlier four-stem separation must not
				// resurrect that row after the authoritative record was downgraded.
				// Keep the two-stem row only while both of its files remain usable.
				stemListed := listedPaths()
				if stemPathAvailable(libraryRoot, stemListed, existing.VocalsPath) && stemPathAvailable(libraryRoot, stemListed, existing.AccompPath) {
					continue
				}
			}
			if stemEntryHasUnpublishedLocalFiles(libraryRoot, existing, uploaded) {
				continue
			}
			ops = append(ops, stemReconcileOp{hash: song.Hash, desired: desired, snapshot: existing})
		}
	}
	if len(ops) == 0 {
		return false, nil
	}
	changed := false
	for start := 0; start < len(ops); start += stemReconcileBatchSize {
		end := start + stemReconcileBatchSize
		if end > len(ops) {
			end = len(ops)
		}
		batchChanged, err := applyStemReconcileBatch(ctx, db, ops[start:end])
		if err != nil {
			return changed, err
		}
		if batchChanged {
			changed = true
			if mutation != nil {
				mutation()
			}
		}
	}
	return changed, nil
}
