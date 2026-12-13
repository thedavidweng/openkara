package cache

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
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

func upsertLyricsSQLRows(count int) string {
	values := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?),", count), ",")
	return `INSERT INTO lyrics (song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) VALUES ` + values + ` ON CONFLICT(song_hash) DO UPDATE SET lrc=excluded.lrc,source=excluded.source,offset_ms=excluded.offset_ms,fetched_at=excluded.fetched_at,word_timed_checked_at=excluded.word_timed_checked_at`
}

var upsertLyricsSQL = upsertLyricsSQLRows(1)

func lyricsCheckedAt(e LyricsCacheEntry) any {
	if e.WordTimedCheckedAt != nil {
		return *e.WordTimedCheckedAt
	}
	return nil
}

func (d *DB) UpsertLyrics(ctx context.Context, e LyricsCacheEntry) error {
	_, err := d.ExecContext(ctx, upsertLyricsSQL, e.SongHash, e.LRC, e.Source, e.OffsetMS, e.FetchedAt, lyricsCheckedAt(e))
	return err
}

func (d *DB) BatchUpsertLyrics(ctx context.Context, entries []LyricsCacheEntry) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	last := make(map[string]int, len(entries))
	for i, e := range entries {
		last[e.SongHash] = i
	}
	unique := make([]LyricsCacheEntry, 0, len(entries))
	for i, e := range entries {
		if last[e.SongHash] == i {
			unique = append(unique, e)
		}
	}
	const chunkSize = 100
	for start := 0; start < len(unique); start += chunkSize {
		chunk := unique[start:min(start+chunkSize, len(unique))]
		args := make([]any, 0, len(chunk)*6)
		for _, e := range chunk {
			args = append(args, e.SongHash, e.LRC, e.Source, e.OffsetMS, e.FetchedAt, lyricsCheckedAt(e))
		}
		if _, err := tx.ExecContext(ctx, upsertLyricsSQLRows(len(chunk)), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (d *DB) GetLyrics(ctx context.Context, hash string) (*LyricsCacheEntry, error) {
	var e LyricsCacheEntry
	err := d.QueryRowContext(ctx, `SELECT song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at FROM lyrics WHERE song_hash=?`, hash).Scan(&e.SongHash, &e.LRC, &e.Source, &e.OffsetMS, &e.FetchedAt, &e.WordTimedCheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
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

func (d *DB) UpsertStems(ctx context.Context, e StemCacheEntry) error {
	_, err := d.ExecContext(ctx, `INSERT INTO stems (song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,model_variant) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(song_hash) DO UPDATE SET vocals_path=excluded.vocals_path,accomp_path=excluded.accomp_path,separated_at=excluded.separated_at,drums_path=excluded.drums_path,bass_path=excluded.bass_path,other_path=excluded.other_path,model_variant=excluded.model_variant`,
		e.SongHash, e.VocalsPath, e.AccompPath, e.SeparatedAt, e.DrumsPath, e.BassPath, e.OtherPath, e.ModelVariant)
	return err
}
func (d *DB) GetStems(ctx context.Context, hash string) (*StemCacheEntry, error) {
	var e StemCacheEntry
	err := d.QueryRowContext(ctx, `SELECT song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,COALESCE(model_variant,'htdemucs') FROM stems WHERE song_hash=?`, hash).Scan(&e.SongHash, &e.VocalsPath, &e.AccompPath, &e.SeparatedAt, &e.DrumsPath, &e.BassPath, &e.OtherPath, &e.ModelVariant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}
func (d *DB) ListStems(ctx context.Context) ([]StemCacheEntry, error) {
	rows, err := d.QueryContext(ctx, `SELECT song_hash,vocals_path,accomp_path,separated_at,drums_path,bass_path,other_path,COALESCE(model_variant,'htdemucs') FROM stems`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StemCacheEntry{}
	for rows.Next() {
		var e StemCacheEntry
		if err := rows.Scan(&e.SongHash, &e.VocalsPath, &e.AccompPath, &e.SeparatedAt, &e.DrumsPath, &e.BassPath, &e.OtherPath, &e.ModelVariant); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func (d *DB) DeleteStems(ctx context.Context, hash string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM stems WHERE song_hash=?`, hash)
	return err
}

const MinWaveformBuckets = 24
const MaxWaveformBuckets = 1000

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
func validatePeaks(peaks []float32) bool {
	for _, v := range peaks {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 || v > 1 {
			return false
		}
	}
	return true
}

func (d *DB) SaveWaveform(ctx context.Context, hash string, buckets int, peaks []float32) error {
	if len(peaks) != buckets {
		return errors.New("waveform peak count does not match buckets")
	}
	if !validatePeaks(peaks) {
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
	p := model.Playlist{ID: uuid.NewString(), Name: name, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
	_, err := d.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at) VALUES(?,?,?,?)`, p.ID, name, p.CreatedAt, p.UpdatedAt)
	return p, err
}
func requireAffected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *DB) RenamePlaylist(ctx context.Context, id, name string) error {
	return requireAffected(d.ExecContext(ctx, `UPDATE playlists SET name=?, updated_at=? WHERE id=?`, name, time.Now().Unix(), id))
}
func (d *DB) DeletePlaylist(ctx context.Context, id string) error {
	return requireAffected(d.ExecContext(ctx, `DELETE FROM playlists WHERE id=?`, id))
}

func (d *DB) AddSongsToPlaylist(ctx context.Context, id string, hashes []string) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		var maxSort int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order),-1) FROM playlist_songs WHERE playlist_id=?`, id).Scan(&maxSort); err != nil {
			return err
		}
		ts := time.Now().Unix()
		for i, h := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES(?,?,?,?)`, id, h, ts, maxSort+1+int64(i)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, ts, id)
		return err
	})
}
func (d *DB) RemoveSongsFromPlaylist(ctx context.Context, id string, hashes []string) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_songs WHERE playlist_id=? AND song_hash=?`, id, hash); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, time.Now().Unix(), id)
		return err
	})
}
func (d *DB) RemoveSongFromPlaylist(ctx context.Context, id, hash string) error {
	return d.RemoveSongsFromPlaylist(ctx, id, []string{hash})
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
		if err := rows.Scan(&t.SongHash, &t.AddedAt, &t.SortOrder, &t.Singer); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (d *DB) SetPlaylistSongSinger(ctx context.Context, playlistID, hash string, singer *string) error {
	return requireAffected(d.ExecContext(ctx, `UPDATE playlist_songs SET singer=? WHERE playlist_id=? AND song_hash=?`, singer, playlistID, hash))
}
func (d *DB) SetQueueEntrySinger(ctx context.Context, hash string, singer *string) error {
	return requireAffected(d.ExecContext(ctx, `UPDATE playlist_songs SET singer=? WHERE song_hash=?`, singer, hash))
}

func (d *DB) RotationState(ctx context.Context) (model.RotationState, error) {
	state := model.RotationState{SingerNames: []string{}, Mode: model.RotationRoundRobin}
	var js string
	err := d.QueryRowContext(ctx, `SELECT singer_names,current_index,mode,active FROM rotation_state WHERE id=1`).Scan(&js, &state.CurrentIndex, &state.Mode, &state.Active)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal([]byte(js), &state.SingerNames); err != nil {
		return state, err
	}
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
	state := model.RotationState{SingerNames: []string{}, Mode: model.RotationRoundRobin}
	err := d.WithTx(ctx, func(tx *sql.Tx) error {
		var js string
		err := tx.QueryRowContext(ctx, `SELECT singer_names,current_index,mode,active FROM rotation_state WHERE id=1`).Scan(&js, &state.CurrentIndex, &state.Mode, &state.Active)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(js), &state.SingerNames); err != nil {
			return err
		}
		if len(state.SingerNames) > 0 {
			state.CurrentIndex = (state.CurrentIndex + 1) % len(state.SingerNames)
		} else {
			state.CurrentIndex = 0
		}
		_, err = tx.ExecContext(ctx, `UPDATE rotation_state SET current_index=? WHERE id=1`, state.CurrentIndex)
		return err
	})
	return state, err
}
func (d *DB) SetMutationHook(hook func()) { d.mutationHook = hook }
func (d *DB) notifyMutation() {
	if d.mutationHook != nil {
		d.mutationHook()
	}
}

func (d *DB) RecordMutation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.notifyMutation()
	return nil
}
