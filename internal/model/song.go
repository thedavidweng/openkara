package model

type AudioSourceKind string

const (
	AudioSourceOriginal       AudioSourceKind = "original"
	AudioSourceOriginalRemote AudioSourceKind = "original_remote"
	AudioSourceStemsRemote    AudioSourceKind = "stems_remote"
)

type MediaGContainer string

const (
	MediaGPaired MediaGContainer = "paired"
	MediaGZip    MediaGContainer = "zip"
)

type CoverArtSize string

const (
	CoverArtThumb    CoverArtSize = "thumb"
	CoverArtPreview  CoverArtSize = "preview"
	CoverArtOriginal CoverArtSize = "original"
)

type Song struct {
	Hash               string           `json:"hash"`
	FilePath           *string          `json:"file_path"`
	AudioSourceKind    AudioSourceKind  `json:"audio_source_kind"`
	CdgPath            *string          `json:"cdg_path"`
	MediaGContainer    *MediaGContainer `json:"media_g_container"`
	Instrumental       bool             `json:"instrumental"`
	Language           *string          `json:"language"`
	Title              *string          `json:"title"`
	Artist             *string          `json:"artist"`
	Album              *string          `json:"album"`
	DurationMS         int64            `json:"duration_ms"`
	CoverArt           []byte           `json:"cover_art"`
	HasCoverArt        bool             `json:"has_cover_art"`
	ArtworkThumbPath   *string          `json:"artwork_thumb_path"`
	ArtworkPreviewPath string           `json:"artwork_preview_path,omitempty"`
	ImportedAt         int64            `json:"imported_at"`
	OriginalExt        *string          `json:"original_ext"`
}

func (s *Song) IsMediaG() bool      { return s.MediaGContainer != nil || s.CdgPath != nil }
func (s *Song) IsMediaGZip() bool   { return s.MediaGContainer != nil && *s.MediaGContainer == MediaGZip }
func (s *Song) IsSeparable() bool   { return !s.IsMediaG() && !s.Instrumental }
func (s *Song) IsRemote() bool      { return s.AudioSourceKind != AudioSourceOriginal }
func (s *Song) IsRemoteStems() bool { return s.AudioSourceKind == AudioSourceStemsRemote }

type SongProperties struct {
	Format        string  `json:"format"`
	SampleRateHz  *uint32 `json:"sample_rate_hz"`
	Channels      *uint16 `json:"channels"`
	BitRateBps    *uint32 `json:"bit_rate_bps"`
	FileSizeBytes uint64  `json:"file_size_bytes"`
	DurationMS    int64   `json:"duration_ms"`
	Hash          string  `json:"hash"`
}

type ImportCandidateDetails struct {
	Path          string  `json:"path"`
	Format        string  `json:"format"`
	BitRateBps    *uint32 `json:"bit_rate_bps"`
	FileSizeBytes uint64  `json:"file_size_bytes"`
	DurationMS    *int64  `json:"duration_ms"`
}

type ExpandedImportPaths struct {
	Paths     []string `json:"paths"`
	SongCount int      `json:"song_count"`
}

type ImportSongsOptions struct {
	ExplicitCdgByAudioPath map[string]string `json:"explicit_cdg_by_audio_path"`
	SkipCdgForAudioPaths   []string          `json:"skip_cdg_for_audio_paths,omitempty"`
}

type ImportFailure struct {
	Path  string        `json:"path"`
	Error *CommandError `json:"error"`
}

type ImportSongsResult struct {
	Imported []Song          `json:"imported"`
	Failed   []ImportFailure `json:"failed"`
}

type DeleteSongsFailure struct {
	SongID string        `json:"song_id"`
	Error  *CommandError `json:"error"`
}

type DeleteSongsResult struct {
	DeletedSongIDs []string             `json:"deleted_song_ids"`
	Failed         []DeleteSongsFailure `json:"failed"`
}

type WaveformData struct {
	Peaks   []float32 `json:"peaks"`
	Buckets int       `json:"buckets"`
}
