package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/thedavidweng/openkara/internal/model"
)

const ControlDBFilename = "remote-state.db"

type LocalState string

const (
	LocalStateClean          LocalState = "clean"
	LocalStateDirty          LocalState = "dirty"
	LocalStatePublishing     LocalState = "publishing"
	LocalStateConflicted     LocalState = "conflicted"
	LocalStateReauthRequired LocalState = "reauth_required"
)

type TransferDirection string

const (
	TransferUpload   TransferDirection = "upload"
	TransferDownload TransferDirection = "download"
)

type RepositoryStateRow struct {
	LibraryID                 string
	CommittedGeneration       int64
	CommittedManifestRevision *string
	LocalBaseGeneration       int64
	LocalDBDigest             *string
	LocalState                LocalState
	ActiveOperationID         *string
	LastSuccessAtMS           *int64
	LastErrorCode             *string
	UpdatedAtMS               int64
	RepositoryID              *string
	WriterID                  *string
	LocalBaseSHA256           *string
}

type OperationRow struct {
	OperationID        string
	LibraryID          string
	Kind               model.RemoteOperationKind
	State              model.RemoteOperationState
	ExpectedGeneration *int64
	TargetGeneration   *int64
	SourceDBDigest     *string
	CandidateDBDigest  *string
	PayloadJSON        string
	AttemptCount       int64
	NextAttemptAtMS    *int64
	ErrorCode          *string
	ErrorDetail        *string
	CreatedAtMS        int64
	UpdatedAtMS        int64
}

type TransferPartRow struct {
	OperationID       string
	RelativePath      string
	Direction         TransferDirection
	ExpectedSize      *int64
	ExpectedDigest    *string
	ProviderRevision  *string
	ProviderSessionID *string
	TransferredBytes  int64
	State             string
	UpdatedAtMS       int64
}

type CacheEntryRow struct {
	CacheKey             string
	LibraryID            string
	RelativePath         string
	ProviderRevision     *string
	ContentDigest        *string
	ExpectedSize         uint64
	DownloadedRangesJSON string
	Complete             bool
	PinnedCount          int64
	LastAccessAtMS       int64
	VerifiedAtMS         *int64
	DataPath             string
}

type ConflictSongRecord struct {
	SongID string  `json:"song_id"`
	Title  *string `json:"title"`
	Artist *string `json:"artist"`
}

type ConflictRecord struct {
	RemoteGeneration int64                `json:"remote_generation"`
	Songs            []ConflictSongRecord `json:"songs"`
	WholeRepository  bool                 `json:"whole_repository"`
}

type OperationPayload struct {
	SongIDs                    []string        `json:"song_ids,omitempty"`
	WholeRepository            bool            `json:"whole_repository,omitempty"`
	Percent                    uint8           `json:"percent,omitempty"`
	Detail                     *string         `json:"detail,omitempty"`
	ProtocolStep               *string         `json:"protocol_step,omitempty"`
	CandidateRelativePath      *string         `json:"candidate_relative_path,omitempty"`
	CandidateSize              *uint64         `json:"candidate_size,omitempty"`
	CandidateSHA256            *string         `json:"candidate_sha256,omitempty"`
	CandidateAssetsFingerprint *string         `json:"candidate_assets_fingerprint,omitempty"`
	PrePublishConflict         *ConflictRecord `json:"pre_publish_conflict,omitempty"`
	KeepLocalApproval          *ConflictRecord `json:"keep_local_approval,omitempty"`
}

func (p OperationPayload) JSON() (string, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func ParseOperationPayload(raw string) (OperationPayload, error) {
	var payload OperationPayload
	if raw == "" {
		return payload, nil
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return payload, err
	}
	return payload, nil
}

// ControlDB is the machine-local durable remote control plane. It is never
// uploaded and contains no provider secrets.
type ControlDB struct {
	db *sql.DB
}

func OpenControlDB(path string) (*ControlDB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	control := &ControlDB{db: db}
	if err := control.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return control, nil
}

func (c *ControlDB) Close() error { return c.db.Close() }

func (c *ControlDB) migrate() error {
	statements := []string{
		`PRAGMA journal_mode=WAL`,
		`PRAGMA foreign_keys=ON`,
		`PRAGMA busy_timeout=5000`,
		`CREATE TABLE IF NOT EXISTS remote_repository_state (
		  library_id TEXT PRIMARY KEY,
		  committed_generation INTEGER NOT NULL,
		  committed_manifest_revision TEXT,
		  local_base_generation INTEGER NOT NULL,
		  local_db_digest TEXT,
		  local_state TEXT NOT NULL CHECK (
		    local_state IN ('clean', 'dirty', 'publishing', 'conflicted', 'reauth_required')
		  ),
		  active_operation_id TEXT,
		  last_success_at_ms INTEGER,
		  last_error_code TEXT,
		  updated_at_ms INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS remote_operations (
		  operation_id TEXT PRIMARY KEY,
		  library_id TEXT NOT NULL,
		  operation_kind TEXT NOT NULL CHECK (
		    operation_kind IN ('publish', 'pull', 'download_asset', 'delete_asset', 'gc')
		  ),
		  state TEXT NOT NULL CHECK (
		    state IN (
		      'prepared', 'pending', 'running', 'retry_wait', 'committing',
		      'verifying', 'completed', 'failed', 'conflicted', 'cancelled'
		    )
		  ),
		  expected_generation INTEGER,
		  target_generation INTEGER,
		  source_db_digest TEXT,
		  candidate_db_digest TEXT,
		  payload_json TEXT NOT NULL,
		  attempt_count INTEGER NOT NULL DEFAULT 0,
		  next_attempt_at_ms INTEGER,
		  error_code TEXT,
		  error_detail TEXT,
		  created_at_ms INTEGER NOT NULL,
		  updated_at_ms INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS remote_transfer_parts (
		  operation_id TEXT NOT NULL,
		  relative_path TEXT NOT NULL,
		  direction TEXT NOT NULL CHECK (direction IN ('upload', 'download')),
		  expected_size INTEGER,
		  expected_digest TEXT,
		  provider_revision TEXT,
		  provider_session_id TEXT,
		  transferred_bytes INTEGER NOT NULL DEFAULT 0,
		  state TEXT NOT NULL,
		  updated_at_ms INTEGER NOT NULL,
		  PRIMARY KEY (operation_id, relative_path, direction)
		)`,
		`CREATE TABLE IF NOT EXISTS remote_cache_entries (
		  cache_key TEXT PRIMARY KEY,
		  library_id TEXT NOT NULL,
		  relative_path TEXT NOT NULL,
		  provider_revision TEXT,
		  content_digest TEXT,
		  expected_size INTEGER NOT NULL,
		  downloaded_ranges_json TEXT NOT NULL,
		  complete INTEGER NOT NULL,
		  pinned_count INTEGER NOT NULL DEFAULT 0,
		  last_access_at_ms INTEGER NOT NULL,
		  verified_at_ms INTEGER,
		  data_path TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS remote_cache_pins (
		  library_id TEXT NOT NULL,
		  song_id TEXT NOT NULL,
		  relative_path TEXT NOT NULL,
		  pinned_at_ms INTEGER NOT NULL,
		  PRIMARY KEY (library_id, song_id, relative_path)
		)`,
	}
	for _, statement := range statements {
		if _, err := c.db.Exec(statement); err != nil {
			return fmt.Errorf("remote control migration: %w", err)
		}
	}
	for _, column := range []string{"repository_id TEXT", "writer_id TEXT", "local_base_sha256 TEXT"} {
		if err := c.addColumnIfMissing("remote_repository_state", column); err != nil {
			return err
		}
	}
	return nil
}

func (c *ControlDB) addColumnIfMissing(table, columnDecl string) error {
	rows, err := c.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	name := columnDecl
	if index := len(name); index > 0 {
		for i, r := range name {
			if r == ' ' {
				index = i
				break
			}
		}
		name = name[:index]
	}
	for rows.Next() {
		var cid int
		var columnName, typ string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &columnName, &typ, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if columnName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = c.db.Exec("ALTER TABLE " + table + " ADD COLUMN " + columnDecl)
	return err
}

func nowMS() int64 { return time.Now().UnixMilli() }

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func scanNullableString(value any) *string {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		return &v
	case []byte:
		s := string(v)
		return &s
	default:
		s := fmt.Sprint(v)
		return &s
	}
}

func scanNullableInt64(value any) *int64 {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case int64:
		return &v
	case int:
		i := int64(v)
		return &i
	case float64:
		i := int64(v)
		return &i
	case string:
		var parsed int64
		_, _ = fmt.Sscan(v, &parsed)
		return &parsed
	default:
		return nil
	}
}

func (c *ControlDB) UpsertRepositoryState(ctx context.Context, row RepositoryStateRow) error {
	if row.LocalState == "" {
		row.LocalState = LocalStateClean
	}
	row.UpdatedAtMS = nowMS()
	_, err := c.db.ExecContext(ctx, `INSERT INTO remote_repository_state (
	  library_id, committed_generation, committed_manifest_revision, local_base_generation,
	  local_db_digest, local_state, active_operation_id, last_success_at_ms, last_error_code,
	  updated_at_ms, repository_id, writer_id, local_base_sha256
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(library_id) DO UPDATE SET
	  committed_generation=excluded.committed_generation,
	  committed_manifest_revision=excluded.committed_manifest_revision,
	  local_base_generation=excluded.local_base_generation,
	  local_db_digest=excluded.local_db_digest,
	  local_state=excluded.local_state,
	  active_operation_id=excluded.active_operation_id,
	  last_success_at_ms=excluded.last_success_at_ms,
	  last_error_code=excluded.last_error_code,
	  updated_at_ms=excluded.updated_at_ms,
	  repository_id=excluded.repository_id,
	  writer_id=excluded.writer_id,
	  local_base_sha256=excluded.local_base_sha256`,
		row.LibraryID, row.CommittedGeneration, nullableString(row.CommittedManifestRevision), row.LocalBaseGeneration,
		nullableString(row.LocalDBDigest), string(row.LocalState), nullableString(row.ActiveOperationID), nullableInt64(row.LastSuccessAtMS), nullableString(row.LastErrorCode),
		row.UpdatedAtMS, nullableString(row.RepositoryID), nullableString(row.WriterID), nullableString(row.LocalBaseSHA256))
	return err
}

func scanRepositoryState(scanner interface{ Scan(...any) error }) (RepositoryStateRow, error) {
	var row RepositoryStateRow
	var committedRev, digest, active, lastError, repoID, writerID, baseSHA any
	var lastSuccess any
	var localState string
	err := scanner.Scan(&row.LibraryID, &row.CommittedGeneration, &committedRev, &row.LocalBaseGeneration, &digest, &localState, &active, &lastSuccess, &lastError, &row.UpdatedAtMS, &repoID, &writerID, &baseSHA)
	if err != nil {
		return row, err
	}
	row.CommittedManifestRevision = scanNullableString(committedRev)
	row.LocalDBDigest = scanNullableString(digest)
	row.LocalState = LocalState(localState)
	row.ActiveOperationID = scanNullableString(active)
	row.LastSuccessAtMS = scanNullableInt64(lastSuccess)
	row.LastErrorCode = scanNullableString(lastError)
	row.RepositoryID = scanNullableString(repoID)
	row.WriterID = scanNullableString(writerID)
	row.LocalBaseSHA256 = scanNullableString(baseSHA)
	return row, nil
}

const repositoryStateColumns = `library_id, committed_generation, committed_manifest_revision, local_base_generation,
	  local_db_digest, local_state, active_operation_id, last_success_at_ms, last_error_code,
	  updated_at_ms, repository_id, writer_id, local_base_sha256`

func (c *ControlDB) GetRepositoryState(ctx context.Context, libraryID string) (RepositoryStateRow, bool, error) {
	row := c.db.QueryRowContext(ctx, "SELECT "+repositoryStateColumns+" FROM remote_repository_state WHERE library_id=?", libraryID)
	state, err := scanRepositoryState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RepositoryStateRow{}, false, nil
	}
	if err != nil {
		return RepositoryStateRow{}, false, err
	}
	return state, true, nil
}

func (c *ControlDB) CreateOperation(ctx context.Context, row OperationRow) error {
	if row.PayloadJSON == "" {
		row.PayloadJSON = "{}"
	}
	now := nowMS()
	if row.CreatedAtMS == 0 {
		row.CreatedAtMS = now
	}
	row.UpdatedAtMS = now
	_, err := c.db.ExecContext(ctx, `INSERT INTO remote_operations (
	  operation_id, library_id, operation_kind, state, expected_generation, target_generation,
	  source_db_digest, candidate_db_digest, payload_json, attempt_count, next_attempt_at_ms,
	  error_code, error_detail, created_at_ms, updated_at_ms
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.OperationID, row.LibraryID, string(row.Kind), string(row.State), nullableInt64(row.ExpectedGeneration), nullableInt64(row.TargetGeneration),
		nullableString(row.SourceDBDigest), nullableString(row.CandidateDBDigest), row.PayloadJSON, row.AttemptCount, nullableInt64(row.NextAttemptAtMS),
		nullableString(row.ErrorCode), nullableString(row.ErrorDetail), row.CreatedAtMS, row.UpdatedAtMS)
	return err
}

func (c *ControlDB) UpdateOperation(ctx context.Context, row OperationRow) error {
	row.UpdatedAtMS = nowMS()
	result, err := c.db.ExecContext(ctx, `UPDATE remote_operations SET
	  operation_kind=?, state=?, expected_generation=?, target_generation=?, source_db_digest=?,
	  candidate_db_digest=?, payload_json=?, attempt_count=?, next_attempt_at_ms=?, error_code=?,
	  error_detail=?, updated_at_ms=?
	 WHERE operation_id=?`,
		string(row.Kind), string(row.State), nullableInt64(row.ExpectedGeneration), nullableInt64(row.TargetGeneration), nullableString(row.SourceDBDigest),
		nullableString(row.CandidateDBDigest), row.PayloadJSON, row.AttemptCount, nullableInt64(row.NextAttemptAtMS), nullableString(row.ErrorCode),
		nullableString(row.ErrorDetail), row.UpdatedAtMS, row.OperationID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

func scanOperation(scanner interface{ Scan(...any) error }) (OperationRow, error) {
	var row OperationRow
	var expected, target, next any
	var sourceDigest, candidateDigest, errorCode, errorDetail any
	var kind, state string
	err := scanner.Scan(&row.OperationID, &row.LibraryID, &kind, &state, &expected, &target, &sourceDigest, &candidateDigest, &row.PayloadJSON, &row.AttemptCount, &next, &errorCode, &errorDetail, &row.CreatedAtMS, &row.UpdatedAtMS)
	if err != nil {
		return row, err
	}
	row.Kind = model.RemoteOperationKind(kind)
	row.State = model.RemoteOperationState(state)
	row.ExpectedGeneration = scanNullableInt64(expected)
	row.TargetGeneration = scanNullableInt64(target)
	row.SourceDBDigest = scanNullableString(sourceDigest)
	row.CandidateDBDigest = scanNullableString(candidateDigest)
	row.NextAttemptAtMS = scanNullableInt64(next)
	row.ErrorCode = scanNullableString(errorCode)
	row.ErrorDetail = scanNullableString(errorDetail)
	return row, nil
}

const operationColumns = `operation_id, library_id, operation_kind, state, expected_generation, target_generation,
	  source_db_digest, candidate_db_digest, payload_json, attempt_count, next_attempt_at_ms,
	  error_code, error_detail, created_at_ms, updated_at_ms`

func (c *ControlDB) GetOperation(ctx context.Context, operationID string) (OperationRow, bool, error) {
	row := c.db.QueryRowContext(ctx, "SELECT "+operationColumns+" FROM remote_operations WHERE operation_id=?", operationID)
	operation, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationRow{}, false, nil
	}
	if err != nil {
		return OperationRow{}, false, err
	}
	return operation, true, nil
}

func (c *ControlDB) ListOperations(ctx context.Context, libraryID string, limit int) ([]OperationRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := c.db.QueryContext(ctx, "SELECT "+operationColumns+" FROM remote_operations WHERE library_id=? ORDER BY created_at_ms DESC, operation_id DESC LIMIT ?", libraryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OperationRow, 0)
	for rows.Next() {
		operation, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, operation)
	}
	return out, rows.Err()
}

func (c *ControlDB) ListRecoverableOperations(ctx context.Context) ([]OperationRow, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT "+operationColumns+" FROM remote_operations WHERE state NOT IN ('completed','failed','conflicted','cancelled') ORDER BY created_at_ms ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OperationRow, 0)
	for rows.Next() {
		operation, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, operation)
	}
	return out, rows.Err()
}

func (c *ControlDB) UpsertTransferPart(ctx context.Context, row TransferPartRow) error {
	row.UpdatedAtMS = nowMS()
	_, err := c.db.ExecContext(ctx, `INSERT INTO remote_transfer_parts (
	  operation_id, relative_path, direction, expected_size, expected_digest, provider_revision,
	  provider_session_id, transferred_bytes, state, updated_at_ms
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(operation_id, relative_path, direction) DO UPDATE SET
	  expected_size=excluded.expected_size,
	  expected_digest=excluded.expected_digest,
	  provider_revision=excluded.provider_revision,
	  provider_session_id=excluded.provider_session_id,
	  transferred_bytes=excluded.transferred_bytes,
	  state=excluded.state,
	  updated_at_ms=excluded.updated_at_ms`,
		row.OperationID, row.RelativePath, string(row.Direction), nullableInt64(row.ExpectedSize), nullableString(row.ExpectedDigest), nullableString(row.ProviderRevision),
		nullableString(row.ProviderSessionID), row.TransferredBytes, row.State, row.UpdatedAtMS)
	return err
}

func (c *ControlDB) UpsertCacheEntry(ctx context.Context, row CacheEntryRow) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO remote_cache_entries (
	  cache_key, library_id, relative_path, provider_revision, content_digest, expected_size,
	  downloaded_ranges_json, complete, pinned_count, last_access_at_ms, verified_at_ms, data_path
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(cache_key) DO UPDATE SET
	  library_id=excluded.library_id,
	  relative_path=excluded.relative_path,
	  provider_revision=excluded.provider_revision,
	  content_digest=excluded.content_digest,
	  expected_size=excluded.expected_size,
	  downloaded_ranges_json=excluded.downloaded_ranges_json,
	  complete=excluded.complete,
	  pinned_count=excluded.pinned_count,
	  last_access_at_ms=excluded.last_access_at_ms,
	  verified_at_ms=excluded.verified_at_ms,
	  data_path=excluded.data_path`,
		row.CacheKey, row.LibraryID, row.RelativePath, nullableString(row.ProviderRevision), nullableString(row.ContentDigest), row.ExpectedSize,
		row.DownloadedRangesJSON, row.Complete, row.PinnedCount, row.LastAccessAtMS, nullableInt64(row.VerifiedAtMS), row.DataPath)
	return err
}

func scanCacheEntry(scanner interface{ Scan(...any) error }) (CacheEntryRow, error) {
	var row CacheEntryRow
	var revision, digest any
	var verified any
	var complete int
	err := scanner.Scan(&row.CacheKey, &row.LibraryID, &row.RelativePath, &revision, &digest, &row.ExpectedSize, &row.DownloadedRangesJSON, &complete, &row.PinnedCount, &row.LastAccessAtMS, &verified, &row.DataPath)
	if err != nil {
		return row, err
	}
	row.ProviderRevision = scanNullableString(revision)
	row.ContentDigest = scanNullableString(digest)
	row.Complete = complete != 0
	row.VerifiedAtMS = scanNullableInt64(verified)
	return row, nil
}

const cacheColumns = `cache_key, library_id, relative_path, provider_revision, content_digest, expected_size,
	  downloaded_ranges_json, complete, pinned_count, last_access_at_ms, verified_at_ms, data_path`

func (c *ControlDB) GetCacheEntry(ctx context.Context, key string) (CacheEntryRow, bool, error) {
	row := c.db.QueryRowContext(ctx, "SELECT "+cacheColumns+" FROM remote_cache_entries WHERE cache_key=?", key)
	entry, err := scanCacheEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CacheEntryRow{}, false, nil
	}
	if err != nil {
		return CacheEntryRow{}, false, err
	}
	return entry, true, nil
}

func (c *ControlDB) ListCacheEntries(ctx context.Context) ([]CacheEntryRow, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT "+cacheColumns+" FROM remote_cache_entries ORDER BY last_access_at_ms ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CacheEntryRow, 0)
	for rows.Next() {
		entry, err := scanCacheEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (c *ControlDB) DeleteCacheEntry(ctx context.Context, key string) error {
	_, err := c.db.ExecContext(ctx, "DELETE FROM remote_cache_entries WHERE cache_key=?", key)
	return err
}

func (c *ControlDB) AddCachePin(ctx context.Context, libraryID, songID, relativePath string) error {
	result, err := c.db.ExecContext(ctx, `INSERT OR IGNORE INTO remote_cache_pins (library_id, song_id, relative_path, pinned_at_ms) VALUES (?, ?, ?, ?)`, libraryID, songID, relativePath, nowMS())
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil
	}
	_, err = c.db.ExecContext(ctx, `UPDATE remote_cache_entries SET pinned_count=pinned_count+1 WHERE library_id=? AND relative_path=?`, libraryID, relativePath)
	return err
}

func (c *ControlDB) RemoveCachePin(ctx context.Context, libraryID, songID, relativePath string) error {
	result, err := c.db.ExecContext(ctx, `DELETE FROM remote_cache_pins WHERE library_id=? AND song_id=? AND relative_path=?`, libraryID, songID, relativePath)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil
	}
	_, err = c.db.ExecContext(ctx, `UPDATE remote_cache_entries SET pinned_count=MAX(0,pinned_count-1) WHERE library_id=? AND relative_path=?`, libraryID, relativePath)
	return err
}

func (c *ControlDB) CountCachePins(ctx context.Context, libraryID, relativePath string) (int64, error) {
	var count int64
	err := c.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM remote_cache_pins WHERE library_id=? AND relative_path=?`, libraryID, relativePath).Scan(&count)
	return count, err
}

func (c *ControlDB) ListCachePins(ctx context.Context, libraryID string) ([]string, []string, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT song_id, relative_path FROM remote_cache_pins WHERE library_id=? ORDER BY song_id, relative_path`, libraryID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	songs := make([]string, 0)
	paths := make([]string, 0)
	for rows.Next() {
		var song, path string
		if err := rows.Scan(&song, &path); err != nil {
			return nil, nil, err
		}
		songs = append(songs, song)
		paths = append(paths, path)
	}
	return songs, paths, rows.Err()
}

func terminalOperationState(state model.RemoteOperationState) bool {
	switch state {
	case model.RemoteOperationCompleted, model.RemoteOperationFailed, model.RemoteOperationConflicted, model.RemoteOperationCancelled:
		return true
	default:
		return false
	}
}

func operationToModel(row OperationRow) model.RemoteOperation {
	payload, _ := ParseOperationPayload(row.PayloadJSON)
	out := model.RemoteOperation{
		OperationID:        row.OperationID,
		LibraryID:          row.LibraryID,
		Kind:               row.Kind,
		State:              row.State,
		ExpectedGeneration: row.ExpectedGeneration,
		TargetGeneration:   row.TargetGeneration,
		AttemptCount:       row.AttemptCount,
		ErrorCode:          row.ErrorCode,
		ErrorDetail:        row.ErrorDetail,
		CreatedAtMS:        row.CreatedAtMS,
		UpdatedAtMS:        row.UpdatedAtMS,
		Percent:            payload.Percent,
		Detail:             payload.Detail,
	}
	return out
}
