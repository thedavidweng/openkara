package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

// DurableExecutor owns transitions in the operation journal. Network work is
// deliberately synchronous in the service boundary; durability comes from the
// fact that every step can be reconciled by operation id after a crash.
type DurableExecutor struct {
	Control *ControlDB
	Bus     *events.Bus
}

func NewDurableExecutor(control *ControlDB, bus *events.Bus) *DurableExecutor {
	return &DurableExecutor{Control: control, Bus: bus}
}

func operationErrorFields(err error) (*string, *string) {
	if err == nil {
		return nil, nil
	}
	code := "internal"
	switch {
	case errors.Is(err, ErrConflict):
		code = "remote_conflict"
	case errors.Is(err, ErrRemoteContention):
		code = "remote_contention"
	case errors.Is(err, ErrAuthRequired):
		code = "reauth_required"
	case errors.Is(err, ErrIntegrity):
		code = "remote_integrity_failed"
	case errors.Is(err, ErrNotFound):
		code = "remote_object_not_found"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = "cancelled"
	}
	detail := err.Error()
	return &code, &detail
}

func (e *DurableExecutor) transition(ctx context.Context, operation OperationRow, state model.RemoteOperationState, payload OperationPayload, operationErr error) (OperationRow, error) {
	operation.State = state
	operation.ErrorCode = nil
	operation.ErrorDetail = nil
	if operationErr != nil {
		operation.ErrorCode, operation.ErrorDetail = operationErrorFields(operationErr)
	}
	if encoded, err := payload.JSON(); err == nil {
		operation.PayloadJSON = encoded
	} else {
		return operation, err
	}
	if err := e.Control.UpdateOperation(ctx, operation); err != nil {
		return operation, err
	}
	return operation, nil
}

func (e *DurableExecutor) emitUpload(status model.RemoteSyncStatus) {
	if e.Bus == nil {
		return
	}
	switch status.State {
	case model.UploadRunning:
		events.Publish(e.Bus, events.RemoteUploadProgress, status)
	case model.UploadCompleted:
		events.Publish(e.Bus, events.RemoteUploadComplete, status)
	case model.UploadFailed:
		events.Publish(e.Bus, events.RemoteUploadError, status)
	}
}

func (e *DurableExecutor) emitStatuses(payload OperationPayload, libraryID string, state model.UploadState, percent uint8, detail *string, operationErr error) {
	if e.Bus == nil {
		return
	}
	songIDs := payload.SongIDs
	if len(songIDs) == 0 {
		songIDs = []string{""}
	}
	for _, songID := range songIDs {
		status := model.RemoteSyncStatus{
			SongID:          songID,
			State:           state,
			Percent:         percent,
			RemoteLibraryID: &libraryID,
			Detail:          detail,
			Error:           commandErrorFromErr(operationErr),
		}
		e.emitUpload(status)
	}
}

func (e *DurableExecutor) emitDiagnostics(diagnostics model.RemoteDiagnostics) {
	if e.Bus != nil {
		events.Publish(e.Bus, events.RemoteSyncStatusChanged, diagnostics)
	}
}

func (e *DurableExecutor) emitConflict(conflict model.RemoteConflict) {
	if e.Bus != nil {
		events.Publish(e.Bus, events.RemoteConflict, conflict)
	}
}

type libraryOutboxRow struct {
	OperationID        string
	SongIDs            []string
	WholeRepository    bool
	ExpectedGeneration *int64
	CreatedAtMS        int64
}

func readLibraryOutbox(databasePath string) ([]libraryOutboxRow, error) {
	db, err := openSQLite(databasePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	exists, err := sqliteTableExists(db, "remote_publish_outbox")
	if err != nil || !exists {
		return nil, err
	}
	columns, err := sqliteColumns(db, "remote_publish_outbox")
	if err != nil {
		return nil, err
	}
	required := map[string]bool{"operation_id": true, "song_ids_json": true, "created_at_ms": true}
	for column := range required {
		found := false
		for _, actual := range columns {
			if actual == column {
				found = true
				break
			}
		}
		if !found {
			return nil, nil
		}
	}
	hasWhole := false
	hasExpected := false
	for _, column := range columns {
		if column == "whole_repository" {
			hasWhole = true
		}
		if column == "expected_generation" {
			hasExpected = true
		}
	}
	wholeExpr := "0"
	if hasWhole {
		wholeExpr = "whole_repository"
	}
	expectedExpr := "NULL"
	if hasExpected {
		expectedExpr = "expected_generation"
	}
	rows, err := db.Query("SELECT operation_id, song_ids_json, " + wholeExpr + ", " + expectedExpr + ", created_at_ms FROM remote_publish_outbox ORDER BY created_at_ms, operation_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]libraryOutboxRow, 0)
	for rows.Next() {
		var row libraryOutboxRow
		var songJSON string
		var whole int
		var expected any
		if err := rows.Scan(&row.OperationID, &songJSON, &whole, &expected, &row.CreatedAtMS); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(songJSON), &row.SongIDs)
		row.WholeRepository = whole != 0
		row.ExpectedGeneration = scanNullableInt64(expected)
		out = append(out, row)
	}
	return out, rows.Err()
}

func clearLibraryOutboxRows(databasePath string, operationIDs []string) error {
	if len(operationIDs) == 0 {
		return nil
	}
	db, err := openSQLite(databasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	exists, err := sqliteTableExists(db, "remote_publish_outbox")
	if err != nil || !exists {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	statement, err := tx.Prepare("DELETE FROM remote_publish_outbox WHERE operation_id=?")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, operationID := range operationIDs {
		if _, err := statement.Exec(operationID); err != nil {
			_ = statement.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = statement.Close()
	return tx.Commit()
}

func mergeOutboxChanges(rows []libraryOutboxRow) (ChangeSet, []string) {
	unique := make(map[string]bool)
	whole := len(rows) == 0
	operationIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		operationIDs = append(operationIDs, row.OperationID)
		if row.WholeRepository {
			whole = true
		}
		for _, songID := range row.SongIDs {
			unique[songID] = true
		}
	}
	songIDs := make([]string, 0, len(unique))
	for songID := range unique {
		songIDs = append(songIDs, songID)
	}
	return ChangeSet{SongIDs: sortedStrings(songIDs), WholeRepository: whole}, operationIDs
}

func sortedStrings(input []string) []string {
	out := append([]string(nil), input...)
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

type PullResult struct {
	Changed          bool
	Manifest         *model.RemoteManifest
	ManifestRevision *string
	DatabaseSHA256   string
	Generation       int64
}

// PullRemoteSnapshot atomically downloads and installs the manifest-selected
// database. The manifest is the only commit point; a legacy root database is
// accepted only when no manifest exists.
func PullRemoteSnapshot(ctx context.Context, provider StorageProvider, workingRoot, workingDatabase string) (PullResult, error) {
	probe, err := readManifest(ctx, provider)
	if err != nil {
		return PullResult{}, err
	}
	tempDir := filepath.Join(workingRoot, ".openkara", "pull")
	operationID, err := randomToken(8)
	if err != nil {
		return PullResult{}, err
	}
	destination := filepath.Join(tempDir, operationID+".sqlite")
	var result PullResult
	if probe.Manifest == nil {
		data, meta, err := provider.Get(ctx, legacyDatabasePath)
		if errors.Is(err, ErrNotFound) {
			return PullResult{Changed: false}, nil
		}
		if err != nil {
			return PullResult{}, err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return PullResult{}, err
		}
		tmp := destination + ".part"
		if err := writeFileAtomic(tmp, data, 0o600); err != nil {
			return PullResult{}, err
		}
		digest, size, err := sha256File(tmp)
		if err != nil {
			return PullResult{}, err
		}
		if size != meta.Size {
			return PullResult{}, fmt.Errorf("%w: legacy database size mismatch", ErrIntegrity)
		}
		if err := verifySQLiteDatabase(tmp); err != nil {
			return PullResult{}, err
		}
		if err := os.Rename(tmp, destination); err != nil {
			return PullResult{}, err
		}
		result.DatabaseSHA256 = digest
		revision := meta.Revision
		result.ManifestRevision = &revision
	} else {
		manifest := *probe.Manifest
		if err := downloadObjectAtomic(ctx, provider, manifest.DatabasePath, destination, manifest.DatabaseSizeBytes, manifest.DatabaseSHA256); err != nil {
			return PullResult{}, err
		}
		result.Manifest = &manifest
		result.ManifestRevision = probe.Revision
		result.DatabaseSHA256 = manifest.DatabaseSHA256
		result.Generation = manifest.Generation
	}
	defer os.Remove(destination)
	if err := installDatabaseSnapshot(destination, workingDatabase, true); err != nil {
		return PullResult{}, err
	}
	if _, err := retainBaseSnapshot(workingRoot, result.Generation, destination); err != nil {
		return PullResult{}, err
	}
	result.Changed = true
	return result, nil
}

func repositoryIDForNewLibrary() (string, error) {
	token, err := randomToken(16)
	if err != nil {
		return "", err
	}
	return "repo-" + strings.ToLower(token), nil
}

func writerIDForInstallation(control *ControlDB, ctx context.Context, libraryID string) (string, error) {
	state, exists, err := control.GetRepositoryState(ctx, libraryID)
	if err != nil {
		return "", err
	}
	if exists && state.WriterID != nil && *state.WriterID != "" {
		return *state.WriterID, nil
	}
	token, err := randomToken(16)
	if err != nil {
		return "", err
	}
	return "writer-" + strings.ToLower(token), nil
}

func databaseDigest(path string) (string, error) {
	digest, _, err := sha256File(path)
	return digest, err
}

var _ = sql.ErrNoRows
var _ = time.Now
