package cache

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/model"
)

type LyricsCacheEntry struct {
	SongHash           string
	LRC                string
	Source             string
	OffsetMS           int64
	FetchedAt          int64
	WordTimedCheckedAt *int64
}

func (d *DB) UpsertLyrics(ctx context.Context, e LyricsCacheEntry) error {
	var checked any
	if e.WordTimedCheckedAt != nil {
		checked = *e.WordTimedCheckedAt
	}
	_, err := d.ExecContext(ctx, `INSERT INTO lyrics (song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at)
	VALUES (?,?,?,?,?,?) ON CONFLICT(song_hash) DO UPDATE SET lrc=excluded.lrc,source=excluded.source,
	offset_ms=excluded.offset_ms,fetched_at=excluded.fetched_at,word_timed_checked_at=excluded.word_timed_checked_at`,
		e.SongHash, e.LRC, e.Source, e.OffsetMS, e.FetchedAt, checked)
	return err
}
func (d *DB) GetLyrics(ctx context.Context, hash string) (*LyricsCacheEntry, error) {
	var e LyricsCacheEntry
	var checked sql.NullInt64
	err := d.QueryRowContext(ctx, `SELECT song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at FROM lyrics WHERE song_hash=?`, hash).Scan(&e.SongHash, &e.LRC, &e.Source, &e.OffsetMS, &e.FetchedAt, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if checked.Valid {
		v := checked.Int64
		e.WordTimedCheckedAt = &v
	}
	return &e, nil
}
func (d *DB) SetLyricsOffset(ctx context.Context, hash string, offset int64) error {
	_, err := d.ExecContext(ctx, `UPDATE lyrics SET offset_ms=? WHERE song_hash=?`, offset, hash)
	return err
}
func (d *DB) DeleteLyrics(ctx context.Context, hash string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM lyrics WHERE song_hash=?`, hash)
	return err
}

type StemCacheEntry struct {
	SongHash     string
	VocalsPath   string
	AccompPath   string
	SeparatedAt  int64
	DrumsPath    *string
	BassPath     *string
	OtherPath    *string
	ModelVariant string
}

func (e StemCacheEntry) HasIndividualStems() bool {
	return e.DrumsPath != nil && e.BassPath != nil && e.OtherPath != nil
}
func (d *DB) UpsertStems(ctx context.Context, e StemCacheEntry) error {
	_, err := d.ExecContext(ctx, `INSERT INTO stems (song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,model_variant)
	VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(song_hash) DO UPDATE SET vocals_path=excluded.vocals_path,accomp_path=excluded.accomp_path,
	separated_at=excluded.separated_at,drums_path=excluded.drums_path,bass_path=excluded.bass_path,other_path=excluded.other_path,model_variant=excluded.model_variant`,
		e.SongHash, e.VocalsPath, e.AccompPath, e.SeparatedAt, ns(e.DrumsPath), ns(e.BassPath), ns(e.OtherPath), e.ModelVariant)
	return err
}
func (d *DB) GetStems(ctx context.Context, hash string) (*StemCacheEntry, error) {
	var e StemCacheEntry
	var dr, ba, ot sql.NullString
	err := d.QueryRowContext(ctx, `SELECT song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,COALESCE(model_variant,'htdemucs') FROM stems WHERE song_hash=?`, hash).Scan(&e.SongHash, &e.VocalsPath, &e.AccompPath, &e.SeparatedAt, &dr, &ba, &ot, &e.ModelVariant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.DrumsPath, e.BassPath, e.OtherPath = ps(dr), ps(ba), ps(ot)
	return &e, nil
}
func (d *DB) RegisterStemCache(ctx context.Context, songHash string, mode model.StemMode, variant string) (StemCacheEntry, error) {
	base := "stems/" + songHash + "/"
	e := StemCacheEntry{SongHash: songHash, VocalsPath: base + "vocals.ogg", SeparatedAt: unixSeconds(), ModelVariant: variant}
	if e.ModelVariant == "" {
		e.ModelVariant = string(model.ModelVariantHtdemucs)
	}
	if mode == model.StemModeFour {
		e.AccompPath = ""
		e.DrumsPath = sp(base + "drums.ogg")
		e.BassPath = sp(base + "bass.ogg")
		e.OtherPath = sp(base + "other.ogg")
	} else {
		e.AccompPath = base + "accompaniment.ogg"
	}
	return e, d.UpsertStems(ctx, e)
}
func sp(s string) *string { return &s }
func (d *DB) DeleteStems(ctx context.Context, hash string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash)
	return err
}

func unixSeconds() int64    { return time.Now().Unix() }
func timeNowStd() time.Time { return time.Now() }

const MinWaveformBuckets = 24
const MaxWaveformBuckets = 1000

func ClampBuckets(n int) int {
	if n < MinWaveformBuckets {
		return MinWaveformBuckets
	}
	if n > MaxWaveformBuckets {
		return MaxWaveformBuckets
	}
	return n
}
func encodePeaks(peaks []float32) []byte {
	b := make([]byte, 4*len(peaks))
	for i, p := range peaks {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(p))
	}
	return b
}
func decodePeaks(blob []byte, buckets int) ([]float32, bool) {
	if len(blob) != buckets*4 {
		return nil, false
	}
	out := make([]float32, buckets)
	for i := range out {
		v := math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 || v > 1 {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}
func (d *DB) GetWaveform(ctx context.Context, hash string, buckets int) ([]float32, error) {
	if buckets < MinWaveformBuckets || buckets > MaxWaveformBuckets {
		return nil, nil
	}
	var blob []byte
	err := d.QueryRowContext(ctx, `SELECT peaks FROM waveforms WHERE song_hash=? AND buckets=?`, hash, buckets).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if peaks, ok := decodePeaks(blob, buckets); ok {
		return peaks, nil
	}
	_, _ = d.ExecContext(ctx, `DELETE FROM waveforms WHERE song_hash=? AND buckets=?`, hash, buckets)
	return nil, nil
}
func (d *DB) SaveWaveform(ctx context.Context, hash string, buckets int, peaks []float32) error {
	if len(peaks) != buckets {
		return errors.New("waveform peak count does not match buckets")
	}
	if _, ok := decodePeaks(encodePeaks(peaks), buckets); !ok {
		return errors.New("waveform peaks must be finite values in [0,1]")
	}
	_, err := d.ExecContext(ctx, `INSERT INTO waveforms(song_hash,buckets,peaks) VALUES(?,?,?) ON CONFLICT(song_hash,buckets) DO UPDATE SET peaks=excluded.peaks`, hash, buckets, encodePeaks(peaks))
	return err
}

func (d *DB) ListPlaylists(ctx context.Context) ([]model.Playlist, error) {
	rows, err := d.QueryContext(ctx, `SELECT p.id,p.name,p.created_at,p.updated_at,COUNT(ps.song_hash) FROM playlists p LEFT JOIN playlist_songs ps ON ps.playlist_id=p.id GROUP BY p.id ORDER BY p.sort_order,p.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Playlist{}
	for rows.Next() {
		var p model.Playlist
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.UpdatedAt, &p.SongCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
func (d *DB) CreatePlaylist(ctx context.Context, name string) (model.Playlist, error) {
	p := model.Playlist{ID: uuid.NewString(), Name: name, CreatedAt: timeNowStd().Unix(), UpdatedAt: timeNowStd().Unix()}
	_, err := d.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at) VALUES(?,?,?,?)`, p.ID, name, p.CreatedAt, p.UpdatedAt)
	return p, err
}
func (d *DB) RenamePlaylist(ctx context.Context, id, name string) error {
	r, err := d.ExecContext(ctx, `UPDATE playlists SET name=?,updated_at=? WHERE id=?`, name, timeNowStd().Unix(), id)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
func (d *DB) DeletePlaylist(ctx context.Context, id string) error {
	r, err := d.ExecContext(ctx, `DELETE FROM playlists WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
func (d *DB) AddSongsToPlaylist(ctx context.Context, id string, hashes []string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var maxSort int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order),-1) FROM playlist_songs WHERE playlist_id=?`, id).Scan(&maxSort); err != nil {
		return err
	}
	ts := timeNowStd().Unix()
	for i, h := range hashes {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES(?,?,?,?)`, id, h, ts, maxSort+1+int64(i)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, ts, id); err != nil {
		return err
	}
	return tx.Commit()
}
func (d *DB) RemoveSongFromPlaylist(ctx context.Context, id, hash string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM playlist_songs WHERE playlist_id=? AND song_hash=?`, id, hash)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, timeNowStd().Unix(), id)
	return err
}
func (d *DB) PlaylistSongs(ctx context.Context, id string) ([]model.PlaylistTrack, error) {
	rows, err := d.QueryContext(ctx, `SELECT song_hash,added_at,sort_order,singer FROM playlist_songs WHERE playlist_id=? ORDER BY sort_order,added_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.PlaylistTrack{}
	for rows.Next() {
		var t model.PlaylistTrack
		var singer sql.NullString
		if err := rows.Scan(&t.SongHash, &t.AddedAt, &t.SortOrder, &singer); err != nil {
			return nil, err
		}
		t.Singer = ps(singer)
		out = append(out, t)
	}
	return out, rows.Err()
}
func (d *DB) SetQueueEntrySinger(ctx context.Context, playlistID, hash string, singer *string) error {
	r, err := d.ExecContext(ctx, `UPDATE playlist_songs SET singer=? WHERE playlist_id=? AND song_hash=?`, ns(singer), playlistID, hash)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *DB) RotationState(ctx context.Context) (model.RotationState, error) {
	state := model.RotationState{SingerNames: []string{}, Mode: model.RotationRoundRobin}
	var js, mode string
	var idx int
	var active bool
	err := d.QueryRowContext(ctx, `SELECT singer_names,current_index,mode,active FROM rotation_state WHERE id=1`).Scan(&js, &idx, &mode, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal([]byte(js), &state.SingerNames); err != nil {
		return state, err
	}
	state.CurrentIndex = idx
	state.Mode = model.RotationMode(mode)
	state.Active = active
	return state, nil
}
func (d *DB) SetRotationState(ctx context.Context, state model.RotationState) error {
	js, err := json.Marshal(state.SingerNames)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `INSERT OR REPLACE INTO rotation_state(id,singer_names,current_index,mode,active) VALUES(1,?,?,?,?)`, string(js), state.CurrentIndex, string(state.Mode), state.Active)
	return err
}
func (d *DB) AdvanceRotation(ctx context.Context) (model.RotationState, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return model.RotationState{}, err
	}
	defer tx.Rollback()
	var js, mode string
	var idx int
	var active bool
	err = tx.QueryRowContext(ctx, `SELECT singer_names,current_index,mode,active FROM rotation_state WHERE id=1`).Scan(&js, &idx, &mode, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return model.RotationState{SingerNames: []string{}, Mode: model.RotationRoundRobin}, nil
	}
	if err != nil {
		return model.RotationState{}, err
	}
	var names []string
	if err := json.Unmarshal([]byte(js), &names); err != nil {
		return model.RotationState{}, err
	}
	next := 0
	if len(names) > 0 {
		next = (idx + 1) % len(names)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rotation_state SET current_index=? WHERE id=1`, next); err != nil {
		return model.RotationState{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.RotationState{}, err
	}
	return model.RotationState{SingerNames: names, CurrentIndex: next, Mode: model.RotationMode(mode), Active: active}, nil
}

type RemotePublishOutboxEntry struct {
	OperationID        string
	SongIDsJSON        string
	WholeRepository    bool
	ExpectedGeneration *int64
	SourceDBDigest     *string
	CreatedAtMS        int64
	ProjectedAtMS      *int64
}

func NewRemotePublishOutboxEntry(songIDs []string, wholeRepository bool) (RemotePublishOutboxEntry, error) {
	encoded, err := json.Marshal(songIDs)
	if err != nil {
		return RemotePublishOutboxEntry{}, err
	}
	return RemotePublishOutboxEntry{OperationID: uuid.NewString(), SongIDsJSON: string(encoded), WholeRepository: wholeRepository, CreatedAtMS: time.Now().UnixMilli()}, nil
}

func (d *DB) RecordRemotePublish(ctx context.Context, songIDs []string, wholeRepository bool) error {
	entry, err := NewRemotePublishOutboxEntry(songIDs, wholeRepository)
	if err != nil {
		return err
	}
	return d.UpsertRemotePublishOutbox(ctx, entry)
}

func (d *DB) UpsertRemotePublishOutbox(ctx context.Context, e RemotePublishOutboxEntry) error {
	var eg, sd, pa any
	if e.ExpectedGeneration != nil {
		eg = *e.ExpectedGeneration
	}
	if e.SourceDBDigest != nil {
		sd = *e.SourceDBDigest
	}
	if e.ProjectedAtMS != nil {
		pa = *e.ProjectedAtMS
	}
	_, err := d.ExecContext(ctx, `INSERT OR REPLACE INTO remote_publish_outbox(operation_id,song_ids_json,whole_repository,expected_generation,source_db_digest,created_at_ms,projected_at_ms) VALUES(?,?,?,?,?,?,?)`, e.OperationID, e.SongIDsJSON, e.WholeRepository, eg, sd, e.CreatedAtMS, pa)
	return err
}
func (d *DB) DeleteRemotePublishOutbox(ctx context.Context, operationID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM remote_publish_outbox WHERE operation_id=?`, operationID)
	return err
}
