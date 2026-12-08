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
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/thedavidweng/openkara/internal/model"
)

const (
	ManifestPath          = ".openkara-repository.json"
	CurrentSchemaVersion  = 1
	SnapshotDownloadChunk = 8 << 20
	legacyDatabasePath    = "openkara.db"
)

var hardenedDatabasePathRE = regexp.MustCompile(`^\.openkara/databases/[0-9]+/[0-9a-f]{64}\.sqlite$`)

func DatabasePathForGeneration(generation int64) string {
	return fmt.Sprintf(".openkara/databases/%d.sqlite", generation)
}

func DatabaseDirectoryForGeneration(generation int64) string {
	return fmt.Sprintf(".openkara/databases/%d", generation)
}

func DatabasePathForOperation(generation int64, operationID string) string {
	sum := sha256.Sum256([]byte(operationID))
	return fmt.Sprintf("%s/%s.sqlite", DatabaseDirectoryForGeneration(generation), hex.EncodeToString(sum[:]))
}

func StagingDirForOperation(operationID string) string {
	return ".openkara/staging/" + operationID
}

func ManifestToJSON(manifest model.RemoteManifest) ([]byte, error) {
	if err := ValidateManifest(manifest); err != nil {
		return nil, err
	}
	return json.Marshal(manifest)
}

func ParseManifest(data []byte) (model.RemoteManifest, error) {
	var manifest model.RemoteManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("%w: parse repository manifest: %v", ErrIntegrity, err)
	}
	if err := ValidateManifest(manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func ValidateManifest(manifest model.RemoteManifest) error {
	if manifest.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("%w: unsupported manifest schema %d", ErrIntegrity, manifest.SchemaVersion)
	}
	if manifest.Generation < 1 {
		return fmt.Errorf("%w: manifest generation must be positive", ErrIntegrity)
	}
	if strings.TrimSpace(manifest.RepositoryID) == "" || strings.TrimSpace(manifest.DatabasePath) == "" || strings.TrimSpace(manifest.DatabaseSHA256) == "" || strings.TrimSpace(manifest.WriterID) == "" {
		return fmt.Errorf("%w: manifest identity fields must be nonempty", ErrIntegrity)
	}
	if err := validateManifestDatabasePath(manifest.DatabasePath, manifest.Generation); err != nil {
		return err
	}
	return nil
}

func validateManifestDatabasePath(path string, generation int64) error {
	legacy := fmt.Sprintf(".openkara/databases/%d.sqlite", generation)
	if path == legacy {
		return nil
	}
	if hardenedDatabasePathRE.MatchString(path) && strings.HasPrefix(path, DatabaseDirectoryForGeneration(generation)+"/") {
		return nil
	}
	return fmt.Errorf("%w: invalid manifest database path %q", ErrIntegrity, path)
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
	revision := meta.Revision
	return manifestProbe{Manifest: &manifest, Revision: &revision, Meta: meta}, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano())
	_ = os.Remove(tmp)
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func copyFileAtomic(src, dst string) error {
	input, err := os.Open(src)
	if err != nil {
		return err
	}
	defer input.Close()
	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	perm := os.FileMode(0o600)
	if err == nil {
		perm = info.Mode().Perm()
	}
	return writeFileAtomic(dst, data, perm)
}

func sha256File(path string) (string, uint64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	h := sha256.New()
	size, err := io.Copy(h, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), uint64(size), nil
}

func sqliteQuoteLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// freezeSQLiteCandidate creates a consistent outbox-free database snapshot.
// VACUUM INTO copies through SQLite rather than racing a live WAL file.
func freezeSQLiteCandidate(workingDatabase, candidatePath string) error {
	if _, err := os.Stat(workingDatabase); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(candidatePath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(candidatePath)
	db, err := openSQLite(workingDatabase)
	if err != nil {
		return err
	}
	if _, err := db.Exec("VACUUM INTO " + sqliteQuoteLiteral(candidatePath)); err != nil {
		_ = db.Close()
		return fmt.Errorf("freeze library database snapshot: %w", err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	return stripMachineLocalOutbox(candidatePath)
}

func stripMachineLocalOutbox(candidate string) error {
	db, err := openSQLite(candidate)
	if err != nil {
		return err
	}
	defer db.Close()
	exists, err := sqliteTableExists(db, "remote_publish_outbox")
	if err != nil || !exists {
		return err
	}
	if _, err := db.Exec("DELETE FROM remote_publish_outbox"); err != nil {
		return fmt.Errorf("clear machine-local publish outbox from candidate: %w", err)
	}
	var remaining int64
	if err := db.QueryRow("SELECT COUNT(*) FROM remote_publish_outbox").Scan(&remaining); err != nil {
		return err
	}
	if remaining != 0 {
		return fmt.Errorf("%w: candidate still has machine-local outbox rows", ErrIntegrity)
	}
	return nil
}

func sqliteTableExists(db *sql.DB, table string) (bool, error) {
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count); err != nil {
		return false, err
	}
	return count != 0, nil
}

func sqliteColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query("PRAGMA table_info(" + sqliteIdentifier(table) + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := make([]string, 0)
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

func sqliteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func verifySQLiteDatabase(path string) error {
	db, err := openSQLite(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query("PRAGMA integrity_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return err
		}
		if result != "ok" {
			return fmt.Errorf("%w: sqlite integrity_check: %s", ErrIntegrity, result)
		}
	}
	return rows.Err()
}

func contentDigestFromAssetPath(path string) (string, bool) {
	base := filepath.Base(strings.ReplaceAll(path, "/", string(filepath.Separator)))
	if index := strings.Index(base, "."); index > 0 {
		base = base[:index]
	}
	if len(base) != 64 {
		return "", false
	}
	for _, r := range base {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", false
		}
	}
	return base, true
}

func referencedAssetPaths(databasePath string, songIDs []string) ([]string, error) {
	db, err := openSQLite(databasePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	allowed := map[string]bool{"media": true, "media-g": true, "stems": true, "artwork": true}
	unique := make(map[string]bool)
	addPath := func(value any) {
		var path string
		switch v := value.(type) {
		case string:
			path = v
		case []byte:
			path = string(v)
		default:
			return
		}
		if path == "" {
			return
		}
		top, _, _ := strings.Cut(path, "/")
		if !allowed[top] {
			return
		}
		if err := ValidateObjectPath(path); err != nil {
			return
		}
		unique[path] = true
	}
	queryColumn := func(table, column string) error {
		exists, err := sqliteTableExists(db, table)
		if err != nil || !exists {
			return err
		}
		columns, err := sqliteColumns(db, table)
		if err != nil {
			return err
		}
		hasColumn := false
		hasSongHash := false
		for _, candidate := range columns {
			if candidate == column {
				hasColumn = true
			}
			if candidate == "song_hash" || candidate == "hash" {
				hasSongHash = true
			}
		}
		if !hasColumn {
			return nil
		}
		query := "SELECT " + sqliteIdentifier(column) + " FROM " + sqliteIdentifier(table)
		args := make([]any, 0)
		if len(songIDs) != 0 && hasSongHash {
			keyColumn := "song_hash"
			if table == "songs" {
				keyColumn = "hash"
			}
			placeholders := make([]string, len(songIDs))
			for i, id := range songIDs {
				placeholders[i] = "?"
				args = append(args, id)
			}
			query += " WHERE " + sqliteIdentifier(keyColumn) + " IN (" + strings.Join(placeholders, ",") + ")"
		}
		rows, err := db.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var value any
			if err := rows.Scan(&value); err != nil {
				return err
			}
			addPath(value)
		}
		return rows.Err()
	}
	for _, column := range []string{"file_path", "cdg_path", "artwork_thumb_path", "artwork_preview_path"} {
		if err := queryColumn("songs", column); err != nil {
			return nil, err
		}
	}
	for _, column := range []string{"vocals_path", "accomp_path", "drums_path", "bass_path", "other_path"} {
		if err := queryColumn("stems", column); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(unique))
	for path := range unique {
		out = append(out, path)
	}
	sort.Strings(out)
	return out, nil
}

type AssetProgressFunc func(path string, uploadedBytes, totalBytes uint64)

func ensureOneAsset(ctx context.Context, provider StorageProvider, workingRoot, relativePath string, progress AssetProgressFunc) error {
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
		if localErr != nil && !os.IsNotExist(localErr) {
			return localErr
		}
		return fmt.Errorf("referenced asset %q is missing locally and remotely", relativePath)
	}
	if info.IsDir() {
		return fmt.Errorf("referenced asset %q is a directory", relativePath)
	}
	localSize := uint64(info.Size())
	if remoteErr == nil && remoteMeta.Size == localSize {
		if progress != nil {
			progress(relativePath, localSize, localSize)
		}
		return nil
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	if remoteErr == nil && remoteMeta.Size != localSize {
		digest, ok := contentDigestFromAssetPath(relativePath)
		localDigest := sha256HexBytes(data)
		if !ok || digest != localDigest {
			return fmt.Errorf("%w: torn remote object %q cannot be proven to match local content", ErrIntegrity, relativePath)
		}
		if err := provider.Delete(ctx, relativePath); err != nil {
			return err
		}
	} else if remoteErr != nil && !errors.Is(remoteErr, ErrNotFound) {
		return remoteErr
	}
	if progress != nil {
		progress(relativePath, 0, localSize)
	}
	_, err = provider.PutImmutable(ctx, relativePath, data)
	if errors.Is(err, ErrConflict) {
		meta, statErr := statRemoteObject(ctx, provider, relativePath)
		if statErr == nil && meta.Size == localSize {
			return nil
		}
		if statErr != nil {
			return statErr
		}
		return err
	}
	if err != nil {
		return err
	}
	if progress != nil {
		progress(relativePath, localSize, localSize)
	}
	return nil
}

func statRemoteObject(ctx context.Context, provider StorageProvider, path string) (ObjectMeta, error) {
	_, meta, err := provider.GetRange(ctx, path, 0, 0)
	return meta, err
}

func EnsureReferencedAssets(ctx context.Context, provider StorageProvider, workingRoot, databasePath string, songIDs []string, progress AssetProgressFunc) error {
	paths, err := referencedAssetPaths(databasePath, songIDs)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := ensureOneAsset(ctx, provider, workingRoot, path, progress); err != nil {
			return err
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

type ConflictPolicy struct {
	KeepLocal *ApprovedConflict
}

func (p ConflictPolicy) forGeneration(generation int64) *ApprovedConflict {
	if p.KeepLocal != nil && p.KeepLocal.RemoteGeneration == generation {
		return p.KeepLocal
	}
	return nil
}

type ConflictingSong struct {
	SongID string
	Title  *string
	Artist *string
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
	RepositoryID       string
	WriterID           string
	OperationID        string
	ExpectedGeneration int64
	ExpectedBaseSHA256 *string
	Changes            ChangeSet
	ConflictPolicy     ConflictPolicy
	AssetProgress      AssetProgressFunc
}

type PublishStep string

const (
	PublishStepReadManifest    PublishStep = "read_manifest"
	PublishStepUploadAssets    PublishStep = "upload_assets"
	PublishStepPrepareSnapshot PublishStep = "prepare_snapshot"
	PublishStepRebase          PublishStep = "rebase"
	PublishStepUploadSnapshot  PublishStep = "upload_snapshot"
	PublishStepCommitManifest  PublishStep = "commit_manifest"
	PublishStepVerifyManifest  PublishStep = "verify_manifest"
)

type publishCandidate struct {
	Path    string
	Size    uint64
	SHA256  string
	Rebased bool
}

func isOwnCommit(manifest *model.RemoteManifest, request PublishRequest) bool {
	return manifest != nil && manifest.OperationID != "" && manifest.OperationID == request.OperationID && manifest.Generation > request.ExpectedGeneration
}

func prepareCandidate(workingRoot, workingDatabase, operationID string) (publishCandidate, error) {
	candidatePath := filepath.Join(workingRoot, ".openkara", "candidates", operationID+".sqlite")
	if err := freezeSQLiteCandidate(workingDatabase, candidatePath); err != nil {
		return publishCandidate{}, err
	}
	return verifyCandidate(candidatePath)
}

func verifyCandidate(path string) (publishCandidate, error) {
	if err := verifySQLiteDatabase(path); err != nil {
		return publishCandidate{}, err
	}
	digest, size, err := sha256File(path)
	if err != nil {
		return publishCandidate{}, err
	}
	return publishCandidate{Path: path, Size: size, SHA256: digest}, nil
}

func retainBaseSnapshot(workingRoot string, generation int64, candidatePath string) (string, error) {
	basePath := filepath.Join(workingRoot, ".openkara", "base", fmt.Sprintf("%d.sqlite", generation))
	if err := copyFileAtomic(candidatePath, basePath); err != nil {
		return "", err
	}
	return basePath, nil
}

func verifiedBaseSnapshot(workingRoot string, generation int64, expectedSHA256 *string) (string, bool, error) {
	basePath := filepath.Join(workingRoot, ".openkara", "base", fmt.Sprintf("%d.sqlite", generation))
	if _, err := os.Stat(basePath); err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if expectedSHA256 == nil || *expectedSHA256 == "" {
		return "", false, nil
	}
	digest, _, err := sha256File(basePath)
	if err != nil {
		return "", false, err
	}
	if digest != *expectedSHA256 {
		return "", false, nil
	}
	return basePath, true, nil
}

func baseRemoteDigest(probe manifestProbe, expected int64) *string {
	if probe.Manifest == nil || probe.Manifest.Generation != expected {
		return nil
	}
	digest := probe.Manifest.DatabaseSHA256
	return &digest
}

func commitCandidate(ctx context.Context, provider StorageProvider, request PublishRequest, probe manifestProbe, generation int64, candidate publishCandidate, step func(PublishStep)) (*CommittedSnapshot, error) {
	if step != nil {
		step(PublishStepUploadSnapshot)
	}
	databasePath := DatabasePathForOperation(generation, request.OperationID)
	candidateBytes, readErr := os.ReadFile(candidate.Path)
	if readErr != nil {
		return nil, readErr
	}
	_, err := provider.PutImmutable(ctx, databasePath, candidateBytes)
	if errors.Is(err, ErrConflict) {
		data, meta, readErr := provider.Get(ctx, databasePath)
		if readErr != nil {
			return nil, readErr
		}
		if meta.Size != candidate.Size || sha256HexBytes(data) != candidate.SHA256 {
			return nil, fmt.Errorf("%w: operation-scoped database object already exists with different content", ErrIntegrity)
		}
	} else if err != nil {
		return nil, err
	}
	if step != nil {
		step(PublishStepCommitManifest)
	}
	manifest := model.RemoteManifest{
		SchemaVersion:     CurrentSchemaVersion,
		RepositoryID:      request.RepositoryID,
		Generation:        generation,
		DatabasePath:      databasePath,
		DatabaseSizeBytes: candidate.Size,
		DatabaseSHA256:    candidate.SHA256,
		CommittedAtMS:     time.Now().UnixMilli(),
		WriterID:          request.WriterID,
		OperationID:       request.OperationID,
	}
	if probe.Manifest != nil && (probe.Revision == nil || *probe.Revision == "") {
		return nil, fmt.Errorf("%w: provider did not expose a usable manifest revision for compare-and-swap", ErrIntegrity)
	}
	manifestJSON, err := ManifestToJSON(manifest)
	if err != nil {
		return nil, err
	}
	meta, err := provider.PutCAS(ctx, ManifestPath, manifestJSON, probe.Revision)
	if err != nil {
		return nil, err
	}
	revision := meta.Revision
	if step != nil {
		step(PublishStepVerifyManifest)
	}
	verified, err := readManifest(ctx, provider)
	if err != nil {
		return nil, err
	}
	if verified.Manifest == nil || verified.Manifest.Generation != generation || verified.Manifest.DatabaseSHA256 != candidate.SHA256 || verified.Manifest.DatabasePath != databasePath || verified.Manifest.OperationID != request.OperationID {
		return nil, fmt.Errorf("%w: committed manifest verification failed", ErrIntegrity)
	}
	return &CommittedSnapshot{
		Generation:        generation,
		DatabasePath:      databasePath,
		DatabaseSizeBytes: candidate.Size,
		DatabaseSHA256:    candidate.SHA256,
		ManifestRevision:  &revision,
	}, nil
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

func prePublishTimeTravelError(expected, actual int64) error {
	return fmt.Errorf("%w: remote generation moved backwards (expected %d, manifest %d)", ErrConflict, expected, actual)
}

func PublishChanges(ctx context.Context, provider StorageProvider, workingRoot, workingDatabase string, request PublishRequest, step func(PublishStep)) (PublishOutcome, error) {
	if request.OperationID == "" || request.RepositoryID == "" || request.WriterID == "" {
		return PublishOutcome{}, fmt.Errorf("publish request requires repository, writer and operation identity")
	}
	if step != nil {
		step(PublishStepReadManifest)
	}
	initial, err := readManifest(ctx, provider)
	if err != nil {
		return PublishOutcome{}, err
	}
	if initial.Manifest != nil && isOwnCommit(initial.Manifest, request) {
		snapshot := snapshotFromManifest(initial.Manifest, initial.Revision)
		return PublishOutcome{Kind: PublishAlreadyCommitted, Snapshot: &snapshot}, nil
	}
	if initial.Manifest != nil && initial.Manifest.RepositoryID != request.RepositoryID {
		return PublishOutcome{}, fmt.Errorf("%w: remote manifest belongs to repository %q, not %q", ErrIntegrity, initial.Manifest.RepositoryID, request.RepositoryID)
	}
	if initial.Manifest != nil && initial.Manifest.Generation < request.ExpectedGeneration {
		return PublishOutcome{}, prePublishTimeTravelError(request.ExpectedGeneration, initial.Manifest.Generation)
	}
	if initial.Manifest == nil && request.ExpectedGeneration != 0 {
		return PublishOutcome{}, prePublishTimeTravelError(request.ExpectedGeneration, 0)
	}
	if step != nil {
		step(PublishStepUploadAssets)
	}
	if err := EnsureReferencedAssets(ctx, provider, workingRoot, workingDatabase, request.Changes.SongIDs, request.AssetProgress); err != nil {
		return PublishOutcome{}, err
	}
	if step != nil {
		step(PublishStepPrepareSnapshot)
	}
	local, err := prepareCandidate(workingRoot, workingDatabase, request.OperationID)
	if err != nil {
		return PublishOutcome{}, err
	}
	observed := initial
	baseDigest := baseRemoteDigest(initial, request.ExpectedGeneration)
	for rebases := 0; ; {
		candidate := local
		if observed.Manifest != nil && (observed.Manifest.Generation != request.ExpectedGeneration || baseDigest == nil || *baseDigest != observed.Manifest.DatabaseSHA256) {
			if rebases >= 3 {
				return PublishOutcome{}, fmt.Errorf("%w: remote repository kept moving during publish rebase", ErrRemoteContention)
			}
			rebases++
			if step != nil {
				step(PublishStepRebase)
			}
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
		snapshot, err := commitCandidate(ctx, provider, request, observed, targetGeneration, candidate, step)
		if err == nil {
			if err := finishCommit(workingRoot, workingDatabase, snapshot.Generation, candidate); err != nil {
				return PublishOutcome{}, err
			}
			return PublishOutcome{Kind: PublishCommitted, Snapshot: snapshot}, nil
		}
		if !errors.Is(err, ErrConflict) {
			return PublishOutcome{}, err
		}
		observed, err = readManifest(ctx, provider)
		if err != nil {
			return PublishOutcome{}, err
		}
		if observed.Manifest != nil && isOwnCommit(observed.Manifest, request) {
			accepted := snapshotFromManifest(observed.Manifest, observed.Revision)
			return PublishOutcome{Kind: PublishAlreadyCommitted, Snapshot: &accepted}, nil
		}
		if observed.Manifest != nil && observed.Manifest.RepositoryID != request.RepositoryID {
			return PublishOutcome{}, fmt.Errorf("%w: remote manifest belongs to repository %q, not %q", ErrIntegrity, observed.Manifest.RepositoryID, request.RepositoryID)
		}
		if observed.Manifest != nil && observed.Manifest.Generation < request.ExpectedGeneration {
			return PublishOutcome{}, prePublishTimeTravelError(request.ExpectedGeneration, observed.Manifest.Generation)
		}
	}
}

func snapshotFromManifest(manifest *model.RemoteManifest, revision *string) CommittedSnapshot {
	return CommittedSnapshot{
		Generation:        manifest.Generation,
		DatabasePath:      manifest.DatabasePath,
		DatabaseSizeBytes: manifest.DatabaseSizeBytes,
		DatabaseSHA256:    manifest.DatabaseSHA256,
		ManifestRevision:  revision,
	}
}
