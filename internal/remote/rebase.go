package remote

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

var machineLocalOrDerivedTables = map[string]bool{
	"remote_publish_outbox": true,
	"songs_fts":             true,
	"waveforms":             true,
}

type sqliteRow struct {
	Values  []any
	Encoded string
}

type sqliteTableData struct {
	Name    string
	SQL     string
	Columns []string
	Rows    []sqliteRow
}

type sqliteSnapshot struct {
	Tables map[string]sqliteTableData
	// SongGroups maps song id -> table -> row fingerprints.
	SongGroups map[string]map[string][]string
	// SharedRows contains every non-song user-data table. SharedTables
	// includes those tables even when currently empty.
	SharedRows   map[string][]string
	SharedTables []string
}

func encodeSQLiteValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "n;"
	case int64:
		return "i:" + strconv.FormatInt(v, 16) + ";"
	case int:
		return "i:" + strconv.FormatInt(int64(v), 16) + ";"
	case float64:
		return "f:" + strconv.FormatUint(math.Float64bits(v), 16) + ";"
	case bool:
		if v {
			return "b:1;"
		}
		return "b:0;"
	case string:
		return "s:" + strconv.Itoa(len(v)) + ":" + v + ";"
	case []byte:
		return "x:" + strconv.Itoa(len(v)) + ":" + hex.EncodeToString(v) + ";"
	case time.Time:
		return "t:" + strconv.FormatInt(v.UnixNano(), 16) + ";"
	default:
		return fmt.Sprintf("?:%T:%v;", value, value)
	}
}

func encodeSQLiteRow(values []any) string {
	var out strings.Builder
	for _, value := range values {
		out.WriteString(encodeSQLiteValue(value))
	}
	return out.String()
}

func sqliteTextValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case nil:
		return ""
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func schemaObjects(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT type, name, sql FROM sqlite_master WHERE type IN ('table','index','trigger','view') AND name NOT LIKE 'sqlite_%' AND sql IS NOT NULL ORDER BY type, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var typ, name, text string
		if err := rows.Scan(&typ, &name, &text); err != nil {
			return nil, err
		}
		out[typ+"/"+name] = text
	}
	return out, rows.Err()
}

func loadUserTables(db *sql.DB) (map[string]sqliteTableData, error) {
	rows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type tableDef struct{ name, sql string }
	defs := make([]tableDef, 0)
	for rows.Next() {
		var def tableDef
		if err := rows.Scan(&def.name, &def.sql); err != nil {
			rows.Close()
			return nil, err
		}
		defs = append(defs, def)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := make(map[string]sqliteTableData, len(defs))
	for _, def := range defs {
		columns, err := sqliteColumns(db, def.name)
		if err != nil {
			return nil, err
		}
		quotedColumns := make([]string, len(columns))
		for i, column := range columns {
			quotedColumns[i] = sqliteIdentifier(column)
		}
		query := "SELECT " + strings.Join(quotedColumns, ",") + " FROM " + sqliteIdentifier(def.name)
		dataRows, err := db.Query(query)
		if err != nil {
			return nil, err
		}
		table := sqliteTableData{Name: def.name, SQL: def.sql, Columns: columns}
		for dataRows.Next() {
			values := make([]any, len(columns))
			dest := make([]any, len(columns))
			for i := range values {
				dest[i] = &values[i]
			}
			if err := dataRows.Scan(dest...); err != nil {
				dataRows.Close()
				return nil, err
			}
			copied := make([]any, len(values))
			for i, value := range values {
				if bytesValue, ok := value.([]byte); ok {
					copied[i] = append([]byte(nil), bytesValue...)
				} else {
					copied[i] = value
				}
			}
			table.Rows = append(table.Rows, sqliteRow{Values: copied, Encoded: encodeSQLiteRow(copied)})
		}
		if err := dataRows.Err(); err != nil {
			dataRows.Close()
			return nil, err
		}
		dataRows.Close()
		sort.Slice(table.Rows, func(i, j int) bool { return table.Rows[i].Encoded < table.Rows[j].Encoded })
		out[def.name] = table
	}
	return out, nil
}

func analyzeSQLiteSnapshot(path string) (sqliteSnapshot, error) {
	db, err := openSQLite(path)
	if err != nil {
		return sqliteSnapshot{}, err
	}
	defer db.Close()
	tables, err := loadUserTables(db)
	if err != nil {
		return sqliteSnapshot{}, err
	}
	snapshot := sqliteSnapshot{
		Tables:     tables,
		SongGroups: make(map[string]map[string][]string),
		SharedRows: make(map[string][]string),
	}
	addSongRow := func(songID, table, encoded string) {
		if songID == "" {
			return
		}
		if snapshot.SongGroups[songID] == nil {
			snapshot.SongGroups[songID] = make(map[string][]string)
		}
		snapshot.SongGroups[songID][table] = append(snapshot.SongGroups[songID][table], encoded)
	}
	for name, table := range tables {
		if machineLocalOrDerivedTables[name] {
			continue
		}
		if name == "songs" {
			hashIndex := -1
			for i, column := range table.Columns {
				if column == "hash" {
					hashIndex = i
					break
				}
			}
			if hashIndex < 0 {
				return sqliteSnapshot{}, fmt.Errorf("%w: songs table has no hash column", ErrIntegrity)
			}
			for _, row := range table.Rows {
				addSongRow(sqliteTextValue(row.Values[hashIndex]), name, row.Encoded)
			}
			continue
		}
		songIndex := -1
		for i, column := range table.Columns {
			if column == "song_hash" {
				songIndex = i
				break
			}
		}
		if songIndex >= 0 {
			for _, row := range table.Rows {
				addSongRow(sqliteTextValue(row.Values[songIndex]), name, row.Encoded)
			}
			continue
		}
		snapshot.SharedTables = append(snapshot.SharedTables, name)
		for _, row := range table.Rows {
			snapshot.SharedRows[name] = append(snapshot.SharedRows[name], row.Encoded)
		}
	}
	sort.Strings(snapshot.SharedTables)
	for _, byTable := range snapshot.SongGroups {
		for _, rows := range byTable {
			sort.Strings(rows)
		}
	}
	for _, rows := range snapshot.SharedRows {
		sort.Strings(rows)
	}
	return snapshot, nil
}

func fingerprintRows(rows []string) string {
	return strings.Join(rows, "\x1e")
}

func songGroupFingerprint(snapshot sqliteSnapshot, songID string) string {
	byTable := snapshot.SongGroups[songID]
	tables := make([]string, 0, len(byTable))
	for table := range byTable {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	var out strings.Builder
	for _, table := range tables {
		out.WriteString(table)
		out.WriteByte('\x1f')
		out.WriteString(fingerprintRows(byTable[table]))
		out.WriteByte('\x1e')
	}
	return out.String()
}

func sharedFingerprint(snapshot sqliteSnapshot) string {
	tables := append([]string(nil), snapshot.SharedTables...)
	sort.Strings(tables)
	var out strings.Builder
	for _, table := range tables {
		out.WriteString(table)
		out.WriteByte('\x1f')
		out.WriteString(fingerprintRows(snapshot.SharedRows[table]))
		out.WriteByte('\x1e')
	}
	return out.String()
}

func tableSchemasCompatible(base, remote, local sqliteSnapshot) error {
	names := make(map[string]bool)
	for name := range base.Tables {
		names[name] = true
	}
	for name := range remote.Tables {
		names[name] = true
	}
	for name := range local.Tables {
		names[name] = true
	}
	for name := range names {
		b, bok := base.Tables[name]
		r, rok := remote.Tables[name]
		l, lok := local.Tables[name]
		if !bok || !rok || !lok {
			return fmt.Errorf("%w: table %q is not present in base, remote and local snapshots", ErrUnmergeable, name)
		}
		if b.SQL != r.SQL || b.SQL != l.SQL || !equalStrings(b.Columns, r.Columns) || !equalStrings(b.Columns, l.Columns) {
			return fmt.Errorf("%w: table %q schema differs across snapshots", ErrUnmergeable, name)
		}
	}
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func nonTableObjectsCompatible(remotePath, localPath string) error {
	remoteDB, err := openSQLite(remotePath)
	if err != nil {
		return err
	}
	defer remoteDB.Close()
	localDB, err := openSQLite(localPath)
	if err != nil {
		return err
	}
	defer localDB.Close()
	remoteObjects, err := schemaObjects(remoteDB)
	if err != nil {
		return err
	}
	localObjects, err := schemaObjects(localDB)
	if err != nil {
		return err
	}
	for key, remoteSQL := range remoteObjects {
		if strings.HasPrefix(key, "table/") {
			continue
		}
		if localObjects[key] != remoteSQL {
			return fmt.Errorf("%w: sqlite object %s differs between remote and local", ErrUnmergeable, key)
		}
	}
	for key := range localObjects {
		if strings.HasPrefix(key, "table/") {
			continue
		}
		if _, ok := remoteObjects[key]; !ok {
			return fmt.Errorf("%w: sqlite object %s differs between remote and local", ErrUnmergeable, key)
		}
	}
	return nil
}

func songIDsUnion(snapshots ...sqliteSnapshot) []string {
	set := make(map[string]bool)
	for _, snapshot := range snapshots {
		for songID := range snapshot.SongGroups {
			set[songID] = true
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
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
	for _, id := range approval.SongIDs {
		if id == songID {
			return true
		}
	}
	return false
}

func insertRows(tx *sql.Tx, table sqliteTableData, rows []sqliteRow) error {
	if len(rows) == 0 {
		return nil
	}
	columns := make([]string, len(table.Columns))
	placeholders := make([]string, len(table.Columns))
	for i, column := range table.Columns {
		columns[i] = sqliteIdentifier(column)
		placeholders[i] = "?"
	}
	statement := "INSERT INTO " + sqliteIdentifier(table.Name) + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	prepared, err := tx.Prepare(statement)
	if err != nil {
		return err
	}
	defer prepared.Close()
	for _, row := range rows {
		if _, err := prepared.Exec(row.Values...); err != nil {
			return err
		}
	}
	return nil
}

func rowsForSong(table sqliteTableData, keyColumn, songID string) []sqliteRow {
	index := -1
	for i, column := range table.Columns {
		if column == keyColumn {
			index = i
			break
		}
	}
	if index < 0 {
		return nil
	}
	out := make([]sqliteRow, 0)
	for _, row := range table.Rows {
		if sqliteTextValue(row.Values[index]) == songID {
			out = append(out, row)
		}
	}
	return out
}

func dependentSongTables(snapshot sqliteSnapshot) []string {
	out := make([]string, 0)
	for name, table := range snapshot.Tables {
		if name == "songs" || machineLocalOrDerivedTables[name] {
			continue
		}
		for _, column := range table.Columns {
			if column == "song_hash" {
				out = append(out, name)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

func applyLocalSongGroup(tx *sql.Tx, local sqliteSnapshot, songID string) error {
	tables := dependentSongTables(local)
	for _, tableName := range tables {
		if _, err := tx.Exec("DELETE FROM "+sqliteIdentifier(tableName)+" WHERE song_hash=?", songID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM songs WHERE hash=?", songID); err != nil {
		return err
	}
	if songsTable, ok := local.Tables["songs"]; ok {
		if err := insertRows(tx, songsTable, rowsForSong(songsTable, "hash", songID)); err != nil {
			return err
		}
	}
	for _, tableName := range tables {
		table := local.Tables[tableName]
		if err := insertRows(tx, table, rowsForSong(table, "song_hash", songID)); err != nil {
			return err
		}
	}
	return nil
}

func applyLocalSharedRows(tx *sql.Tx, local sqliteSnapshot) error {
	tables := append([]string(nil), local.SharedTables...)
	sort.Strings(tables)
	for _, tableName := range tables {
		if _, err := tx.Exec("DELETE FROM " + sqliteIdentifier(tableName)); err != nil {
			return err
		}
	}
	for _, tableName := range tables {
		if err := insertRows(tx, local.Tables[tableName], local.Tables[tableName].Rows); err != nil {
			return err
		}
	}
	return nil
}

func describeConflictSongs(songIDs []string, databasePaths []string) []ConflictingSong {
	out := make([]ConflictingSong, 0, len(songIDs))
	seen := make(map[string]bool)
	for _, songID := range songIDs {
		if seen[songID] {
			continue
		}
		seen[songID] = true
		song := ConflictingSong{SongID: songID}
		for _, databasePath := range databasePaths {
			db, err := openSQLite(databasePath)
			if err != nil {
				continue
			}
			row := db.QueryRow("SELECT title, artist FROM songs WHERE hash=?", songID)
			var title, artist any
			if err := row.Scan(&title, &artist); err == nil {
				song.Title = scanNullableString(title)
				song.Artist = scanNullableString(artist)
				_ = db.Close()
				break
			}
			_ = db.Close()
		}
		out = append(out, song)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SongID < out[j].SongID })
	return out
}

// MergeOntoRemote applies local row groups that the remote left unchanged to
// a copy of the remote snapshot. It returns the conflicting songs when both
// sides changed the same group. Comparison is logical row content, never DB
// bytes or row order.
func MergeOntoRemote(basePath, remotePath, localPath, outputPath string, approval *ApprovedConflict) (*PrePublishConflict, error) {
	base, err := analyzeSQLiteSnapshot(basePath)
	if err != nil {
		return nil, err
	}
	remote, err := analyzeSQLiteSnapshot(remotePath)
	if err != nil {
		return nil, err
	}
	local, err := analyzeSQLiteSnapshot(localPath)
	if err != nil {
		return nil, err
	}
	if err := tableSchemasCompatible(base, remote, local); err != nil {
		return nil, err
	}
	if err := nonTableObjectsCompatible(remotePath, localPath); err != nil {
		return nil, err
	}
	conflictIDs := make([]string, 0)
	applySongs := make([]string, 0)
	for _, songID := range songIDsUnion(base, remote, local) {
		baseFP := songGroupFingerprint(base, songID)
		remoteFP := songGroupFingerprint(remote, songID)
		localFP := songGroupFingerprint(local, songID)
		localChanged := localFP != baseFP
		remoteChanged := remoteFP != baseFP
		switch {
		case localChanged && remoteChanged:
			if approvalCoversSong(approval, songID) {
				applySongs = append(applySongs, songID)
			} else {
				conflictIDs = append(conflictIDs, songID)
			}
		case localChanged:
			applySongs = append(applySongs, songID)
		}
	}
	sharedLocalChanged := sharedFingerprint(local) != sharedFingerprint(base)
	sharedRemoteChanged := sharedFingerprint(remote) != sharedFingerprint(base)
	sharedConflict := sharedLocalChanged && sharedRemoteChanged && (approval == nil || !approval.WholeRepository)
	if len(conflictIDs) != 0 || sharedConflict {
		conflict := &PrePublishConflict{
			Songs:           describeConflictSongs(conflictIDs, []string{localPath, remotePath, basePath}),
			WholeRepository: sharedConflict,
		}
		return conflict, nil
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
		if err := applyLocalSongGroup(tx, local, songID); err != nil {
			return nil, err
		}
	}
	if sharedLocalChanged || (approval != nil && approval.WholeRepository && sharedRemoteChanged) {
		if err := applyLocalSharedRows(tx, local); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return nil, nil
}

func downloadObjectAtomic(ctx context.Context, provider StorageProvider, remotePath, destination string, expectedSize uint64, expectedSHA256 string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.part.%d.%d", destination, os.Getpid(), time.Now().UnixNano())
	_ = os.Remove(tmp)
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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
	if expectedSize == 0 {
		data, meta, err := provider.Get(ctx, remotePath)
		if err != nil {
			return err
		}
		if _, err := file.Write(data); err != nil {
			return err
		}
		expectedSize = meta.Size
	} else {
		for offset := uint64(0); offset < expectedSize; {
			length := uint64(SnapshotDownloadChunk)
			if expectedSize-offset < length {
				length = expectedSize - offset
			}
			chunk, _, err := provider.GetRange(ctx, remotePath, offset, length)
			if err != nil {
				return err
			}
			if uint64(len(chunk)) != length {
				return fmt.Errorf("%w: short remote chunk for %s", ErrIntegrity, remotePath)
			}
			if _, err := file.Write(chunk); err != nil {
				return err
			}
			offset += length
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	digest, size, err := sha256File(tmp)
	if err != nil {
		return err
	}
	if size != expectedSize || (expectedSHA256 != "" && digest != expectedSHA256) {
		return fmt.Errorf("%w: downloaded database digest/size mismatch", ErrIntegrity)
	}
	if err := verifySQLiteDatabase(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, destination); err != nil {
		return err
	}
	ok = true
	if dir, err := os.Open(filepath.Dir(destination)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func fetchRemoteSnapshot(ctx context.Context, provider StorageProvider, workingRoot, operationID string, manifest remoteManifestAlias) (string, error) {
	destination := filepath.Join(workingRoot, ".openkara", "rebase", fmt.Sprintf("%s.remote.%d.sqlite", operationID, manifest.Generation))
	if err := downloadObjectAtomic(ctx, provider, manifest.DatabasePath, destination, manifest.DatabaseSizeBytes, manifest.DatabaseSHA256); err != nil {
		return "", err
	}
	return destination, nil
}

type remoteManifestAlias = model.RemoteManifest

func rebaseCandidate(ctx context.Context, provider StorageProvider, workingRoot string, request PublishRequest, remoteManifest model.RemoteManifest, local publishCandidate) (publishCandidate, *PrePublishConflict, error) {
	policy := request.ConflictPolicy.forGeneration(remoteManifest.Generation)
	unmergeable := func(remotePath string) (publishCandidate, *PrePublishConflict, error) {
		if policy != nil && policy.WholeRepository {
			return local, nil, nil
		}
		songIDs := append([]string(nil), request.Changes.SongIDs...)
		if len(songIDs) == 0 {
			songIDs = nil
		}
		sources := []string{local.Path}
		if remotePath != "" {
			sources = append(sources, remotePath)
		}
		return publishCandidate{}, &PrePublishConflict{
			RemoteGeneration: remoteManifest.Generation,
			Songs:            describeConflictSongs(songIDs, sources),
			WholeRepository:  true,
		}, nil
	}
	basePath, verified, err := verifiedBaseSnapshot(workingRoot, request.ExpectedGeneration, request.ExpectedBaseSHA256)
	if err != nil {
		return publishCandidate{}, nil, err
	}
	if !verified {
		return unmergeable("")
	}
	remotePath, err := fetchRemoteSnapshot(ctx, provider, workingRoot, request.OperationID, remoteManifestAlias{
		Generation:        remoteManifest.Generation,
		DatabasePath:      remoteManifest.DatabasePath,
		DatabaseSizeBytes: remoteManifest.DatabaseSizeBytes,
		DatabaseSHA256:    remoteManifest.DatabaseSHA256,
	})
	if err != nil {
		return publishCandidate{}, nil, err
	}
	mergedPath := filepath.Join(workingRoot, ".openkara", "rebase", request.OperationID+".merged.sqlite")
	var mergeApproval *ApprovedConflict
	if policy != nil {
		mergeApproval = &ApprovedConflict{RemoteGeneration: policy.RemoteGeneration, SongIDs: append([]string(nil), policy.SongIDs...), WholeRepository: policy.WholeRepository}
	}
	conflict, err := MergeOntoRemote(basePath, remotePath, local.Path, mergedPath, mergeApproval)
	if err != nil {
		if errorsIsUnmergeable(err) {
			return unmergeable(remotePath)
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

func errorsIsUnmergeable(err error) bool {
	return errors.Is(err, ErrUnmergeable)
}

// carryOutboxRows copies machine-local outbox rows into a replacement working
// database. User data never travels in the reverse direction.
func carryOutboxRows(replacement, workingDatabase string) error {
	source, err := openSQLite(workingDatabase)
	if err != nil {
		return err
	}
	defer source.Close()
	exists, err := sqliteTableExists(source, "remote_publish_outbox")
	if err != nil || !exists {
		return err
	}
	target, err := openSQLite(replacement)
	if err != nil {
		return err
	}
	defer target.Close()
	exists, err = sqliteTableExists(target, "remote_publish_outbox")
	if err != nil || !exists {
		return err
	}
	rows, err := source.Query(`SELECT operation_id, song_ids_json, whole_repository, expected_generation, source_db_digest, created_at_ms, projected_at_ms FROM remote_publish_outbox`)
	if err != nil {
		// Older databases can have a narrower outbox table; in that case there
		// is no portable row shape this function can safely preserve.
		if strings.Contains(err.Error(), "no such column") {
			return nil
		}
		return err
	}
	defer rows.Close()
	tx, err := target.Begin()
	if err != nil {
		return err
	}
	insert, err := tx.Prepare(`INSERT OR REPLACE INTO remote_publish_outbox (operation_id, song_ids_json, whole_repository, expected_generation, source_db_digest, created_at_ms, projected_at_ms) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		if strings.Contains(err.Error(), "no such column") {
			return nil
		}
		return err
	}
	defer insert.Close()
	for rows.Next() {
		values := make([]any, 7)
		dest := make([]any, 7)
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := insert.Exec(values...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := rows.Err(); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func installDatabaseSnapshot(snapshot, destination string, preserveOutbox bool) error {
	var outboxBackup string
	if preserveOutbox {
		if _, err := os.Stat(destination); err == nil {
			outboxBackup = snapshot + ".outbox-source.tmp"
			_ = os.Remove(outboxBackup)
			if err := copyFileAtomic(destination, outboxBackup); err != nil {
				return err
			}
			defer os.Remove(outboxBackup)
		}
	}
	if err := copyFileAtomic(snapshot, destination); err != nil {
		return err
	}
	if preserveOutbox && outboxBackup != "" {
		return carryOutboxRows(destination, outboxBackup)
	}
	return nil
}

func portablePath(root, path string) string {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relative)
}
