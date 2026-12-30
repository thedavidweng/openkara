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
	CoverArtThumb   CoverArtSize = "thumb"
	CoverArtCard    CoverArtSize = "card"
	CoverArtPreview CoverArtSize = "preview"
)

type Song struct {
	Hash            string
	FilePath        *string
	AudioSourceKind AudioSourceKind
	CdgPath         *string
	MediaGContainer *MediaGContainer
	Instrumental    bool
	// Languages are base codes such as "yue" and "en": the user's choice if
	// LanguagesChosen, otherwise what the file, the source and the lyrics say.
	Languages          []string
	LanguagesChosen    bool
	Title              *string
	Artist             *string
	Album              *string
	DurationMS         int64
	HasCoverArt        bool
	ArtworkThumbPath   *string
	ArtworkPreviewPath string
	ImportedAt         int64
	OriginalExt        *string
}

func (s *Song) IsMediaG() bool      { return s.MediaGContainer != nil || s.CdgPath != nil }
func (s *Song) IsMediaGZip() bool   { return s.MediaGContainer != nil && *s.MediaGContainer == MediaGZip }
func (s *Song) IsSeparable() bool   { return !s.IsMediaG() && !s.Instrumental }
func (s *Song) IsRemote() bool      { return s.AudioSourceKind != AudioSourceOriginal }
func (s *Song) IsRemoteStems() bool { return s.AudioSourceKind == AudioSourceStemsRemote }

type RevealTarget struct {
	Available bool
	Path      *string
}

type RevealTargets struct {
	SongFile RevealTarget
	Stems    RevealTarget
}

type ImportCandidateDetails struct {
	Path          string
	Format        string
	BitRateBps    *uint32
	FileSizeBytes uint64
	DurationMS    *int64
}

type SongProperties struct {
	Format        string
	SampleRateHz  *uint32
	Channels      *uint16
	BitRateBps    *uint32
	FileSizeBytes uint64
	DurationMS    int64
	Hash          string
}

type ExpandedImportPaths struct {
	Paths     []string
	SongCount int
}

type ImportSongsOptions struct {
	ExplicitCdgByAudioPath map[string]string
	SkipCdgForAudioPaths   []string
	SuppressUpdateHook     bool
}

type ImportFailure struct {
	Path  string
	Error *CommandError
}

type ImportSongsResult struct {
	Imported []Song
	// ImportedPaths holds the source file of each Imported song.
	ImportedPaths []string `json:"-"`
	Failed        []ImportFailure
}

type DeleteSongsFailure struct {
	SongID string
	Error  *CommandError
}

type DeleteSongsResult struct {
	DeletedSongIDs []string
	Failed         []DeleteSongsFailure
}

type WaveformData struct {
	Peaks   []float32
	Buckets int
}
