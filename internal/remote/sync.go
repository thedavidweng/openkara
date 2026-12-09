package remote

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	_ "modernc.org/sqlite"
)

const (
	ManifestPath          = ".openkara-repository.json"
	CurrentSchemaVersion  = 1
	SnapshotDownloadChunk = 8 << 20
)

type LocalState string

const (
	LocalStateClean          LocalState = "clean"
	LocalStateDirty          LocalState = "dirty"
	LocalStatePublishing     LocalState = "publishing"
	LocalStateConflicted     LocalState = "conflicted"
	LocalStateReauthRequired LocalState = "reauth_required"
)

func sequence(steps ...func() error) error {
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}
func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func openSQLiteReadOnly(path string) (*sql.DB, error) {
	return openSQLite("file:" + filepath.ToSlash(path) + "?mode=ro")
}
func sqliteQuoteLiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
func sqliteIdentifier(value string) string   { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
func sqliteTableExists(db *sql.DB, table string) (bool, error) {
	var count int
	err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count)
	return count > 0, err
}
func copyFileAtomic(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeFileAtomic(destination, data, 0o644)
}

func sha256File(path string) (string, uint64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	h := sha256.New()
	size, err := io.Copy(h, file)
	return hex.EncodeToString(h.Sum(nil)), uint64(size), err
}

func DatabasePathForGeneration(generation int64) string {
	return fmt.Sprintf(".openkara/databases/%d.sqlite", generation)
}
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	temporary := path + ".tmp-" + time.Now().Format("20060102150405.000000000")
	defer os.Remove(temporary)
	return sequence(
		func() error { return os.MkdirAll(filepath.Dir(path), 0o755) },
		func() error { return os.WriteFile(temporary, data, perm) },
		func() error { return os.Rename(temporary, path) },
	)
}
func verifySQLiteDatabase(path string) error {
	db, err := openSQLite(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("%w: sqlite integrity_check: %s", ErrIntegrity, result)
	}
	return nil
}
func ManifestToJSON(manifest model.RemoteManifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", "  ")
	return append(data, '\n'), err
}
func ParseManifest(data []byte) (model.RemoteManifest, error) {
	var manifest model.RemoteManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("%w: parse repository manifest: %v", ErrIntegrity, err)
	}
	return manifest, ValidateManifest(manifest)
}
func ValidateManifest(manifest model.RemoteManifest) error {
	if manifest.SchemaVersion != CurrentSchemaVersion || manifest.Generation <= 0 || manifest.RepositoryID == "" || manifest.WriterID == "" || manifest.DatabasePath != DatabasePathForGeneration(manifest.Generation) || len(manifest.DatabaseSHA256) != 64 {
		return fmt.Errorf("%w: invalid repository manifest", ErrIntegrity)
	}
	if _, err := hex.DecodeString(manifest.DatabaseSHA256); err != nil {
		return fmt.Errorf("%w: invalid manifest database digest", ErrIntegrity)
	}
	return ValidateObjectPath(manifest.DatabasePath)
}

type manifestProbe struct {
	Manifest *model.RemoteManifest
	Revision *string
	Meta     ObjectMeta
}

func readManifest(ctx context.Context, provider StorageProvider) (manifestProbe, error) {
	data, meta, err := provider.Get(ctx, ManifestPath)
	if errors.Is(err, ErrNotFound) {
		return manifestProbe{}, nil
	}
	if err != nil {
		return manifestProbe{}, err
	}
	manifest, err := ParseManifest(data)
	if err != nil {
		return manifestProbe{}, err
	}
	return manifestProbe{Manifest: &manifest, Revision: &meta.Revision, Meta: meta}, nil
}
func freezeSQLiteCandidate(workingDatabase, candidatePath string) error {
	if err := os.MkdirAll(filepath.Dir(candidatePath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(candidatePath)
	db, err := openSQLite(workingDatabase)
	if err != nil {
		return err
	}
	_, execErr := db.Exec("VACUUM INTO " + sqliteQuoteLiteral(candidatePath))
	closeErr := db.Close()
	if execErr != nil {
		return fmt.Errorf("freeze library database snapshot: %w", execErr)
	}
	if closeErr != nil {
		return closeErr
	}
	candidate, err := openSQLite(candidatePath)
	if err != nil {
		return err
	}
	defer candidate.Close()
	_, err = candidate.Exec("DELETE FROM remote_publish_outbox")
	return err
}

var songGroupColumns = map[string]string{
	"songs":  "hash,file_path,title,artist,album,duration_ms,cover_art,imported_at,original_ext,cdg_path,media_g_container,instrumental,language,audio_source_kind,artwork_thumb_path,artwork_preview_path",
	"stems":  "song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,model_variant",
	"lyrics": "song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at",
}
var sharedTables = []struct{ name, columns, order string }{
	{"library_meta", "key,value", "key"},
	{"playlists", "id,name,created_at,updated_at,sort_order", "id"},
	{"playlist_songs", "playlist_id,song_hash,added_at,sort_order,singer", "playlist_id,song_hash"},
	{"rotation_state", "id,singer_names,current_index,mode,active", "id"},
	{"streaming_track_identities", "source,remote_track_id,song_hash", "source,remote_track_id"},
	{"playlist_origin_stamps", "source,remote_playlist_id,playlist_id", "source,remote_playlist_id"},
	{"playable_matches", "source,remote_track_id,match_source,match_remote_track_id,matched_at_ms", "source,remote_track_id"},
}

func quotedColumnList(columns string) string {
	parts := strings.Split(columns, ",")
	for i, part := range parts {
		parts[i] = "quote(" + sqliteIdentifier(part) + ")"
	}
	return strings.Join(parts, "||char(31)||")
}
func queryKeyedBodies(db *sql.DB, table, columns string) (map[string]string, error) {
	exists, err := sqliteTableExists(db, table)
	if err != nil || !exists {
		return map[string]string{}, err
	}
	key := strings.Split(columns, ",")[0]
	rows, err := db.Query("SELECT " + sqliteIdentifier(key) + "," + quotedColumnList(columns) + " AS body FROM " + sqliteIdentifier(table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, body string
		if err := rows.Scan(&key, &body); err != nil {
			return nil, err
		}
		out[key] = body
	}
	return out, rows.Err()
}

type dbFingerprint struct {
	Songs  map[string]string
	Shared string
}

func fingerprintSnapshot(path string) (dbFingerprint, error) {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return dbFingerprint{}, err
	}
	defer db.Close()
	bodies := map[string]map[string]string{}
	for table, columns := range songGroupColumns {
		if bodies[table], err = queryKeyedBodies(db, table, columns); err != nil {
			return dbFingerprint{}, err
		}
	}
	keys := map[string]bool{}
	for _, rows := range bodies {
		for key := range rows {
			keys[key] = true
		}
	}
	songs := map[string]string{}
	for key := range keys {
		parts := []string{}
		for _, table := range []string{"songs", "stems", "lyrics"} {
			if body, ok := bodies[table][key]; ok {
				parts = append(parts, table+":"+body)
			}
		}
		songs[key] = sha256HexBytes([]byte(strings.Join(parts, "\x1e")))
	}
	h := sha256.New()
	for _, spec := range sharedTables {
		exists, err := sqliteTableExists(db, spec.name)
		if err != nil {
			return dbFingerprint{}, err
		}
		if !exists {
			continue
		}
		rows, err := db.Query("SELECT " + quotedColumnList(spec.columns) + " AS body FROM " + sqliteIdentifier(spec.name) + " ORDER BY " + spec.order)
		if err != nil {
			return dbFingerprint{}, err
		}
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				_ = rows.Close()
				return dbFingerprint{}, err
			}
			_, _ = fmt.Fprintf(h, "%s\x1e%s\x1e", spec.name, body)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return dbFingerprint{}, err
		}
		_ = rows.Close()
	}
	return dbFingerprint{Songs: songs, Shared: hex.EncodeToString(h.Sum(nil))}, nil
}
func sameSongFingerprint(a, b dbFingerprint, songID string) bool {
	av, aOK := a.Songs[songID]
	bv, bOK := b.Songs[songID]
	return aOK == bOK && (!aOK || av == bv)
}
func songIDsUnion(fps ...dbFingerprint) []string {
	seen := map[string]bool{}
	for _, fp := range fps {
		for songID := range fp.Songs {
			seen[songID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for songID := range seen {
		out = append(out, songID)
	}
	sort.Strings(out)
	return out
}
func approvalCoversSong(approval *ApprovedConflict, songID string) bool {
	if approval == nil {
		return false
	}
	if approval.WholeRepository {
		return true
	}
	for _, approved := range approval.SongIDs {
		if approved == songID {
			return true
		}
	}
	return false
}
func scanNullableString(value any) *string {
	switch v := value.(type) {
	case string:
		if v != "" {
			return &v
		}
	case []byte:
		if len(v) != 0 {
			s := string(v)
			return &s
		}
	}
	return nil
}
func describeConflictSongs(songIDs []string, sources []string) []ConflictingSong {
	out := make([]ConflictingSong, 0, len(songIDs))
	for _, songID := range songIDs {
		song := ConflictingSong{SongID: songID}
		for _, path := range sources {
			db, err := openSQLiteReadOnly(path)
			if err != nil {
				continue
			}
			var title, artist any
			err = db.QueryRow("SELECT title, artist FROM songs WHERE hash=?", songID).Scan(&title, &artist)
			_ = db.Close()
			if err == nil {
				song.Title, song.Artist = scanNullableString(title), scanNullableString(artist)
				break
			}
		}
		out = append(out, song)
	}
	return out
}

// MergeOntoRemote applies locally changed song groups to a copy of the remote
// snapshot. SQLite's ATTACH moves rows; Go only decides which logical groups
// changed on either side of the verified base.
func MergeOntoRemote(basePath, remotePath, localPath, outputPath string, approval *ApprovedConflict) (*PrePublishConflict, error) {
	base, err := fingerprintSnapshot(basePath)
	if err != nil {
		return nil, err
	}
	remote, err := fingerprintSnapshot(remotePath)
	if err != nil {
		return nil, err
	}
	local, err := fingerprintSnapshot(localPath)
	if err != nil {
		return nil, err
	}
	conflictIDs, applySongs := []string{}, []string{}
	for _, songID := range songIDsUnion(base, remote, local) {
		localChanged := !sameSongFingerprint(local, base, songID)
		remoteChanged := !sameSongFingerprint(remote, base, songID)
		switch {
		case localChanged && remoteChanged && approvalCoversSong(approval, songID):
			applySongs = append(applySongs, songID)
		case localChanged && remoteChanged:
			conflictIDs = append(conflictIDs, songID)
		case localChanged:
			applySongs = append(applySongs, songID)
		}
	}
	sharedLocalChanged := local.Shared != base.Shared
	sharedRemoteChanged := remote.Shared != base.Shared
	sharedConflict := sharedLocalChanged && sharedRemoteChanged && (approval == nil || !approval.WholeRepository)
	if len(conflictIDs) != 0 || sharedConflict {
		return &PrePublishConflict{Songs: describeConflictSongs(conflictIDs, []string{localPath, remotePath, basePath}), WholeRepository: sharedConflict}, nil
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(outputPath)
	if err := copyFileAtomic(remotePath, outputPath); err != nil {
		return nil, err
	}
	db, err := openSQLite(outputPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		return nil, err
	}
	if _, err := db.Exec("ATTACH DATABASE ? AS local", localPath); err != nil {
		return nil, err
	}
	defer db.Exec("DETACH DATABASE local")
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, songID := range applySongs {
		for _, statement := range []string{
			"DELETE FROM stems WHERE song_hash=?",
			"DELETE FROM lyrics WHERE song_hash=?",
			"DELETE FROM songs WHERE hash=?",
			"INSERT OR REPLACE INTO songs SELECT * FROM local.songs WHERE hash=?",
			"INSERT OR REPLACE INTO stems SELECT * FROM local.stems WHERE song_hash=?",
			"INSERT OR REPLACE INTO lyrics SELECT * FROM local.lyrics WHERE song_hash=?",
		} {
			if _, err := tx.Exec(statement, songID); err != nil {
				return nil, err
			}
		}
	}
	if sharedLocalChanged || (approval != nil && approval.WholeRepository && sharedRemoteChanged) {
		for _, spec := range sharedTables {
			quoted := sqliteIdentifier(spec.name)
			if _, err := tx.Exec("DELETE FROM " + quoted); err != nil {
				return nil, err
			}
			if _, err := tx.Exec("INSERT INTO " + quoted + " SELECT * FROM local." + quoted); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return nil, nil
}
func downloadObjectAtomic(ctx context.Context, provider StorageProvider, remotePath, destination string, expectedSize uint64, expectedSHA256 string) error {
	data, meta, err := provider.Get(ctx, remotePath)
	if err != nil {
		return err
	}
	if expectedSize != 0 && meta.Size != expectedSize || uint64(len(data)) != meta.Size || expectedSHA256 != "" && sha256HexBytes(data) != expectedSHA256 {
		return fmt.Errorf("%w: downloaded database digest/size mismatch", ErrIntegrity)
	}
	if err := writeFileAtomic(destination, data, 0o600); err != nil {
		return err
	}
	return verifySQLiteDatabase(destination)
}
func carryOutboxRows(replacement, workingDatabase string) error {
	if _, err := os.Stat(workingDatabase); err != nil {
		return nil
	}
	db, err := openSQLite(replacement)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("ATTACH DATABASE ? AS old", workingDatabase); err != nil {
		return err
	}
	defer db.Exec("DETACH DATABASE old")
	var oldExists int
	if err := db.QueryRow("SELECT COUNT(*) FROM old.sqlite_master WHERE type='table' AND name='remote_publish_outbox'").Scan(&oldExists); err != nil {
		return err
	}
	if oldExists == 0 {
		return nil
	}
	_, err = db.Exec("INSERT OR REPLACE INTO remote_publish_outbox SELECT * FROM old.remote_publish_outbox")
	if err != nil && strings.Contains(err.Error(), "no such column") {
		return nil
	}
	return err
}
func installDatabaseSnapshot(snapshot, destination string, preserveOutbox bool) error {
	if preserveOutbox {
		if err := carryOutboxRows(snapshot, destination); err != nil {
			return err
		}
	}
	return copyFileAtomic(snapshot, destination)
}
func retainBaseSnapshot(workingRoot string, generation int64, candidatePath string) (string, error) {
	basePath := filepath.Join(workingRoot, ".openkara", "base", fmt.Sprintf("%d.sqlite", generation))
	return basePath, copyFileAtomic(candidatePath, basePath)
}
func verifiedBaseSnapshot(workingRoot string, generation int64, expectedSHA256 *string) (string, bool, error) {
	basePath := filepath.Join(workingRoot, ".openkara", "base", fmt.Sprintf("%d.sqlite", generation))
	if expectedSHA256 == nil || *expectedSHA256 == "" {
		return "", false, nil
	}
	if _, err := os.Stat(basePath); err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	digest, _, err := sha256File(basePath)
	return basePath, err == nil && digest == *expectedSHA256, err
}
func addAssetPath(paths map[string]bool, value sql.NullString) {
	if !value.Valid {
		return
	}
	top, _, _ := strings.Cut(value.String, "/")
	if map[string]bool{"media": true, "media-g": true, "stems": true, "artwork": true}[top] && ValidateObjectPath(value.String) == nil {
		paths[value.String] = true
	}
}
func scanAssetRows(rows *sql.Rows, paths map[string]bool, count int) error {
	for rows.Next() {
		values := make([]sql.NullString, count)
		dest := make([]any, count)
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		for _, value := range values {
			addAssetPath(paths, value)
		}
	}
	return rows.Err()
}
func referencedAssetPaths(databasePath string, songIDs []string) ([]string, error) {
	db, err := openSQLite(databasePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	paths := map[string]bool{}
	filter := ""
	args := []any{}
	if len(songIDs) != 0 {
		marks := make([]string, len(songIDs))
		for i, songID := range songIDs {
			marks[i] = "?"
			args = append(args, songID)
		}
		filter = " WHERE %s IN (" + strings.Join(marks, ",") + ")"
	}
	queries := []struct {
		sql   string
		count int
		key   string
	}{
		{"SELECT file_path,cdg_path,artwork_thumb_path,artwork_preview_path FROM songs", 4, "hash"},
		{"SELECT vocals_path,accomp_path,drums_path,bass_path,other_path FROM stems", 5, "song_hash"},
	}
	for _, query := range queries {
		where := ""
		if filter != "" {
			where = fmt.Sprintf(filter, sqliteIdentifier(query.key))
		}
		rows, err := db.Query(query.sql+where, args...)
		if err != nil {
			return nil, err
		}
		if err := scanAssetRows(rows, paths, query.count); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out, nil
}

type AssetProgressFunc func(path string, uploadedBytes, totalBytes uint64)

func statRemoteObject(ctx context.Context, provider StorageProvider, path string) (ObjectMeta, error) {
	_, meta, err := provider.GetRange(ctx, path, 0, 0)
	return meta, err
}
func ensureOneAsset(ctx context.Context, provider StorageProvider, workingRoot, relativePath string) error {
	if err := ValidateObjectPath(relativePath); err != nil {
		return err
	}
	localPath := filepath.Join(workingRoot, filepath.FromSlash(relativePath))
	info, localErr := os.Stat(localPath)
	remoteMeta, remoteErr := statRemoteObject(ctx, provider, relativePath)
	if localErr != nil {
		if os.IsNotExist(localErr) && remoteErr == nil {
			return nil
		}
		if os.IsNotExist(localErr) {
			return fmt.Errorf("referenced asset %q is missing locally and remotely", relativePath)
		}
		return localErr
	}
	if info.IsDir() {
		return fmt.Errorf("referenced asset %q is a directory", relativePath)
	}
	if remoteErr == nil && remoteMeta.Size == uint64(info.Size()) {
		return nil
	}
	if remoteErr != nil && !errors.Is(remoteErr, ErrNotFound) {
		return remoteErr
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	_, err = provider.PutImmutable(ctx, relativePath, data)
	if errors.Is(err, ErrConflict) {
		if meta, statErr := statRemoteObject(ctx, provider, relativePath); statErr == nil && meta.Size == uint64(len(data)) {
			return nil
		} else if statErr != nil {
			return statErr
		}
	}
	return err
}
func EnsureReferencedAssets(ctx context.Context, provider StorageProvider, workingRoot, databasePath string, songIDs []string, progress AssetProgressFunc) error {
	paths, err := referencedAssetPaths(databasePath, songIDs)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := ensureOneAsset(ctx, provider, workingRoot, path); err != nil {
			return err
		}
		if progress != nil {
			if info, statErr := os.Stat(filepath.Join(workingRoot, filepath.FromSlash(path))); statErr == nil {
				progress(path, uint64(info.Size()), uint64(info.Size()))
			}
		}
	}
	return nil
}

type ChangeSet struct {
	SongIDs         []string
	WholeRepository bool
}
type ApprovedConflict struct {
	RemoteGeneration int64
	SongIDs          []string
	WholeRepository  bool
}
type ConflictPolicy struct{ KeepLocal *ApprovedConflict }

func (p ConflictPolicy) forGeneration(generation int64) *ApprovedConflict {
	if p.KeepLocal != nil && p.KeepLocal.RemoteGeneration == generation {
		return p.KeepLocal
	}
	return nil
}

type ConflictingSong struct {
	SongID        string
	Title, Artist *string
}
type PrePublishConflict struct {
	RemoteGeneration int64
	Songs            []ConflictingSong
	WholeRepository  bool
}
type CommittedSnapshot struct {
	Generation        int64
	DatabasePath      string
	DatabaseSizeBytes uint64
	DatabaseSHA256    string
	ManifestRevision  *string
}
type PublishOutcomeKind string

const (
	PublishCommitted        PublishOutcomeKind = "committed"
	PublishAlreadyCommitted PublishOutcomeKind = "already_committed"
	PublishConflicted       PublishOutcomeKind = "conflicted"
)

type PublishOutcome struct {
	Kind     PublishOutcomeKind
	Snapshot *CommittedSnapshot
	Conflict *PrePublishConflict
}
type PublishRequest struct {
	RepositoryID, WriterID, OperationID string
	ExpectedGeneration                  int64
	ExpectedBaseSHA256                  *string
	Changes                             ChangeSet
	ConflictPolicy                      ConflictPolicy
	AssetProgress                       AssetProgressFunc
}
type publishCandidate struct {
	Path    string
	Size    uint64
	SHA256  string
	Rebased bool
}

func isOwnCommit(manifest *model.RemoteManifest, request PublishRequest) bool {
	return manifest != nil && manifest.OperationID != "" && manifest.OperationID == request.OperationID && manifest.Generation > request.ExpectedGeneration
}
func verifyCandidate(path string) (publishCandidate, error) {
	if err := verifySQLiteDatabase(path); err != nil {
		return publishCandidate{}, err
	}
	digest, size, err := sha256File(path)
	return publishCandidate{Path: path, Size: size, SHA256: digest}, err
}
func prepareCandidate(workingRoot, workingDatabase, operationID string) (publishCandidate, error) {
	path := filepath.Join(workingRoot, ".openkara", "candidates", operationID+".sqlite")
	if err := freezeSQLiteCandidate(workingDatabase, path); err != nil {
		return publishCandidate{}, err
	}
	return verifyCandidate(path)
}
func snapshotFromManifest(manifest *model.RemoteManifest, revision *string) CommittedSnapshot {
	return CommittedSnapshot{Generation: manifest.Generation, DatabasePath: manifest.DatabasePath, DatabaseSizeBytes: manifest.DatabaseSizeBytes, DatabaseSHA256: manifest.DatabaseSHA256, ManifestRevision: revision}
}
func prePublishTimeTravelError(expected, actual int64) error {
	return fmt.Errorf("%w: remote generation moved backwards (expected %d, manifest %d)", ErrConflict, expected, actual)
}
func commitCandidate(ctx context.Context, provider StorageProvider, request PublishRequest, probe manifestProbe, generation int64, candidate publishCandidate) (*CommittedSnapshot, error) {
	databasePath := DatabasePathForGeneration(generation)
	data, err := os.ReadFile(candidate.Path)
	if err != nil {
		return nil, err
	}
	if _, err = provider.PutImmutable(ctx, databasePath, data); errors.Is(err, ErrConflict) {
		remoteData, meta, getErr := provider.Get(ctx, databasePath)
		if getErr != nil {
			return nil, getErr
		}
		if meta.Size != candidate.Size || sha256HexBytes(remoteData) != candidate.SHA256 {
			return nil, fmt.Errorf("%w: immutable database object already exists with different content", ErrIntegrity)
		}
	} else if err != nil {
		return nil, err
	}
	if probe.Manifest != nil && (probe.Revision == nil || *probe.Revision == "") {
		return nil, fmt.Errorf("%w: provider did not expose a manifest CAS revision", ErrIntegrity)
	}
	manifest := model.RemoteManifest{SchemaVersion: CurrentSchemaVersion, RepositoryID: request.RepositoryID, Generation: generation, DatabasePath: databasePath, DatabaseSizeBytes: candidate.Size, DatabaseSHA256: candidate.SHA256, CommittedAtMS: time.Now().UnixMilli(), WriterID: request.WriterID, OperationID: request.OperationID}
	manifestJSON, err := ManifestToJSON(manifest)
	if err != nil {
		return nil, err
	}
	meta, err := provider.PutCAS(ctx, ManifestPath, manifestJSON, probe.Revision)
	if err != nil {
		return nil, err
	}
	verified, err := readManifest(ctx, provider)
	if err != nil {
		return nil, err
	}
	if verified.Manifest == nil || verified.Manifest.Generation != generation || verified.Manifest.DatabaseSHA256 != candidate.SHA256 || verified.Manifest.DatabasePath != databasePath || verified.Manifest.OperationID != request.OperationID {
		return nil, fmt.Errorf("%w: committed manifest verification failed", ErrIntegrity)
	}
	return &CommittedSnapshot{Generation: generation, DatabasePath: databasePath, DatabaseSizeBytes: candidate.Size, DatabaseSHA256: candidate.SHA256, ManifestRevision: &meta.Revision}, nil
}
func finishCommit(workingRoot, workingDatabase string, generation int64, candidate publishCandidate) error {
	if candidate.Rebased {
		if err := installDatabaseSnapshot(candidate.Path, workingDatabase, true); err != nil {
			return err
		}
	}
	_, err := retainBaseSnapshot(workingRoot, generation, candidate.Path)
	return err
}
func wholeConflict(request PublishRequest, generation int64, sources ...string) *PrePublishConflict {
	return &PrePublishConflict{RemoteGeneration: generation, Songs: describeConflictSongs(request.Changes.SongIDs, sources), WholeRepository: true}
}
func rebaseCandidate(ctx context.Context, provider StorageProvider, workingRoot string, request PublishRequest, remoteManifest model.RemoteManifest, local publishCandidate) (publishCandidate, *PrePublishConflict, error) {
	policy := request.ConflictPolicy.forGeneration(remoteManifest.Generation)
	basePath, verified, err := verifiedBaseSnapshot(workingRoot, request.ExpectedGeneration, request.ExpectedBaseSHA256)
	if err != nil {
		return publishCandidate{}, nil, err
	}
	if !verified {
		if policy != nil && policy.WholeRepository {
			return local, nil, nil
		}
		return publishCandidate{}, wholeConflict(request, remoteManifest.Generation, local.Path), nil
	}
	remotePath := filepath.Join(workingRoot, ".openkara", "rebase", request.OperationID+".remote.sqlite")
	if err := downloadObjectAtomic(ctx, provider, remoteManifest.DatabasePath, remotePath, remoteManifest.DatabaseSizeBytes, remoteManifest.DatabaseSHA256); err != nil {
		return publishCandidate{}, nil, err
	}
	mergedPath := filepath.Join(workingRoot, ".openkara", "rebase", request.OperationID+".merged.sqlite")
	conflict, err := MergeOntoRemote(basePath, remotePath, local.Path, mergedPath, policy)
	if err != nil {
		if errors.Is(err, ErrUnmergeable) && policy != nil && policy.WholeRepository {
			return local, nil, nil
		}
		return publishCandidate{}, nil, err
	}
	if conflict != nil {
		conflict.RemoteGeneration = remoteManifest.Generation
		return publishCandidate{}, conflict, nil
	}
	candidate, err := verifyCandidate(mergedPath)
	if err != nil {
		return publishCandidate{}, nil, err
	}
	candidate.Rebased = true
	return candidate, nil, nil
}

// PublishChanges commits an immutable database snapshot behind the CAS
// manifest. A newer remote is rebased with SQLite ATTACH; a CAS race is
// returned as contention and retried by the caller's next sync.
func PublishChanges(ctx context.Context, provider StorageProvider, workingRoot, workingDatabase string, request PublishRequest) (PublishOutcome, error) {
	if request.OperationID == "" || request.RepositoryID == "" || request.WriterID == "" {
		return PublishOutcome{}, fmt.Errorf("publish request requires repository, writer and operation identity")
	}
	observed, err := readManifest(ctx, provider)
	if err != nil {
		return PublishOutcome{}, err
	}
	if isOwnCommit(observed.Manifest, request) {
		snapshot := snapshotFromManifest(observed.Manifest, observed.Revision)
		return PublishOutcome{Kind: PublishAlreadyCommitted, Snapshot: &snapshot}, nil
	}
	if observed.Manifest != nil && observed.Manifest.RepositoryID != request.RepositoryID {
		return PublishOutcome{}, fmt.Errorf("%w: remote manifest belongs to repository %q, not %q", ErrIntegrity, observed.Manifest.RepositoryID, request.RepositoryID)
	}
	if observed.Manifest != nil && observed.Manifest.Generation < request.ExpectedGeneration {
		return PublishOutcome{}, prePublishTimeTravelError(request.ExpectedGeneration, observed.Manifest.Generation)
	}
	if observed.Manifest == nil && request.ExpectedGeneration != 0 {
		return PublishOutcome{}, prePublishTimeTravelError(request.ExpectedGeneration, 0)
	}
	if err := EnsureReferencedAssets(ctx, provider, workingRoot, workingDatabase, request.Changes.SongIDs, request.AssetProgress); err != nil {
		return PublishOutcome{}, err
	}
	local, err := prepareCandidate(workingRoot, workingDatabase, request.OperationID)
	if err != nil {
		return PublishOutcome{}, err
	}
	candidate := local
	baseDigest := (*string)(nil)
	if observed.Manifest != nil && observed.Manifest.Generation == request.ExpectedGeneration {
		baseDigest = &observed.Manifest.DatabaseSHA256
	}
	if observed.Manifest != nil && (observed.Manifest.Generation != request.ExpectedGeneration || baseDigest == nil || *baseDigest != observed.Manifest.DatabaseSHA256) {
		merged, conflict, err := rebaseCandidate(ctx, provider, workingRoot, request, *observed.Manifest, local)
		if err != nil {
			return PublishOutcome{}, err
		}
		if conflict != nil {
			return PublishOutcome{Kind: PublishConflicted, Conflict: conflict}, nil
		}
		candidate = merged
	}
	targetGeneration := int64(1)
	if observed.Manifest != nil {
		targetGeneration = observed.Manifest.Generation + 1
	}
	snapshot, err := commitCandidate(ctx, provider, request, observed, targetGeneration, candidate)
	if err != nil {
		return PublishOutcome{}, err
	}
	if err := finishCommit(workingRoot, workingDatabase, snapshot.Generation, candidate); err != nil {
		return PublishOutcome{}, err
	}
	return PublishOutcome{Kind: PublishCommitted, Snapshot: snapshot}, nil
}

type PullResult struct {
	Changed          bool
	Manifest         *model.RemoteManifest
	ManifestRevision *string
	DatabaseSHA256   string
	Generation       int64
}

// PullRemoteSnapshot downloads, verifies, atomically installs, and retains the
// manifest-selected database as the new three-way merge base.
func PullRemoteSnapshot(ctx context.Context, provider StorageProvider, workingRoot, workingDatabase string) (PullResult, error) {
	probe, err := readManifest(ctx, provider)
	if err != nil || probe.Manifest == nil {
		return PullResult{Changed: false}, err
	}
	manifest := *probe.Manifest
	operationID, err := randomToken(8)
	if err != nil {
		return PullResult{}, err
	}
	destination := filepath.Join(workingRoot, ".openkara", "pull", operationID+".sqlite")
	if err := downloadObjectAtomic(ctx, provider, manifest.DatabasePath, destination, manifest.DatabaseSizeBytes, manifest.DatabaseSHA256); err != nil {
		return PullResult{}, err
	}
	defer os.Remove(destination)
	if err := installDatabaseSnapshot(destination, workingDatabase, true); err != nil {
		return PullResult{}, err
	}
	if _, err := retainBaseSnapshot(workingRoot, manifest.Generation, destination); err != nil {
		return PullResult{}, err
	}
	return PullResult{Changed: true, Manifest: &manifest, ManifestRevision: probe.Revision, DatabaseSHA256: manifest.DatabaseSHA256, Generation: manifest.Generation}, nil
}
func databaseDigest(path string) (string, error) {
	digest, _, err := sha256File(path)
	return digest, err
}
