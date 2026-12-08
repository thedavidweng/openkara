package model

type PlaybackState string

const (
	PlaybackIdle      PlaybackState = "idle"
	PlaybackLoading   PlaybackState = "loading"
	PlaybackPlaying   PlaybackState = "playing"
	PlaybackBuffering PlaybackState = "buffering"
)

type PreviewStemRole string

const (
	PreviewStemAccompaniment PreviewStemRole = "accompaniment"
	PreviewStemLeadVocal     PreviewStemRole = "lead_vocal"
	PreviewStemBackingVocal  PreviewStemRole = "backing_vocal"
)

type PreviewStemChannel struct {
	ID     string          `json:"id"`
	Role   PreviewStemRole `json:"role"`
	Label  *string         `json:"label"`
	Volume float32         `json:"volume"`
	Muted  bool            `json:"muted"`
}

type PlaybackSnapshot struct {
	SongID              *string              `json:"song_id"`
	TransportGeneration uint64               `json:"transport_generation"`
	State               PlaybackState        `json:"state"`
	IsPlaying           bool                 `json:"is_playing"`
	PositionMS          uint64               `json:"position_ms"`
	DurationMS          *uint64              `json:"duration_ms"`
	BufferedMS          uint64               `json:"buffered_ms"`
	Volume              float32              `json:"volume"`
	StemVolumes         StemLevels           `json:"stem_volumes"`
	HasStems            bool                 `json:"has_stems"`
	StemMode            *StemMode            `json:"stem_mode"`
	PreviewStems        []PreviewStemChannel `json:"preview_stems"`
	PitchSemitones      int8                 `json:"pitch_semitones"`
	TempoRate           float32              `json:"tempo_rate"`
}

type StemLevels struct {
	Vocals        float32 `json:"vocals"`
	Accompaniment float32 `json:"accompaniment"`
	Drums         float32 `json:"drums"`
	Bass          float32 `json:"bass"`
	Other         float32 `json:"other"`
	Master        float32 `json:"master"`
}

func DefaultStemLevels() StemLevels {
	return StemLevels{Vocals: 1, Accompaniment: 1, Drums: 1, Bass: 1, Other: 1, Master: 1}
}

type EqBand struct {
	FrequencyHz float32 `json:"frequency_hz"`
	GainDB      float32 `json:"gain_db"`
	Q           float32 `json:"q"`
}

type EqSettings struct {
	Enabled bool      `json:"enabled"`
	Bands   [5]EqBand `json:"bands"`
}

func DefaultEqSettings() EqSettings {
	frequencies := [5]float32{60, 230, 910, 3600, 14000}
	var settings EqSettings
	for i, frequency := range frequencies {
		settings.Bands[i] = EqBand{FrequencyHz: frequency, Q: 0.707}
	}
	return settings
}

type CrossfadeSettings struct {
	Enabled    bool   `json:"enabled"`
	DurationMS uint32 `json:"duration_ms"`
}

type PeakLevels struct {
	WriteIndex int          `json:"writeIndex"`
	Peaks      [][2]float32 `json:"peaks"`
}

type QueueItem struct {
	ID     string  `json:"id"`
	SongID string  `json:"song_id"`
	Singer *string `json:"singer"`
	Title  *string `json:"title,omitempty"`
	Artist *string `json:"artist,omitempty"`
	Source *string `json:"source,omitempty"`
}

type Singer struct {
	Name string `json:"name"`
}

type RotationMode string

const (
	RotationRoundRobin RotationMode = "round_robin"
	RotationSingle     RotationMode = "single"
)

type RotationState struct {
	SingerNames  []string     `json:"singer_names"`
	CurrentIndex int          `json:"current_index"`
	Mode         RotationMode `json:"mode"`
	Active       bool         `json:"active"`
}

type CdgAvailability string

const (
	CdgNone    CdgAvailability = "none"
	CdgLoading CdgAvailability = "loading"
	CdgReady   CdgAvailability = "ready"
	CdgError   CdgAvailability = "error"
)

type CdgErrorCode string

const (
	CdgErrorMissing    CdgErrorCode = "missing"
	CdgErrorEmpty      CdgErrorCode = "empty"
	CdgErrorInvalid    CdgErrorCode = "invalid"
	CdgErrorReadFailed CdgErrorCode = "read_failed"
	CdgErrorZipFailed  CdgErrorCode = "zip_failed"
)

type CdgStatus struct {
	Availability        CdgAvailability `json:"availability"`
	SongID              *string         `json:"songId"`
	TransportGeneration *uint64         `json:"transportGeneration"`
	PacketCount         *int            `json:"packetCount"`
	ErrorCode           *CdgErrorCode   `json:"errorCode"`
}

type CdgFrame struct {
	TransportGeneration uint64 `json:"transport_generation"`
	FrameVersion        uint64 `json:"frame_version"`
	PacketIndex         uint64 `json:"packet_index"`
	Width               int    `json:"width"`
	Height              int    `json:"height"`
	RGBA                []byte `json:"rgba,omitempty"`
}

type MonitorInfo struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Index       int     `json:"index"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	ScaleFactor float64 `json:"scale_factor"`
	Primary     bool    `json:"primary"`
	Internal    bool    `json:"internal"`
}

type AirPlayAudienceMode string

const (
	AirPlayAudienceIdle   AirPlayAudienceMode = "idle"
	AirPlayAudienceLyrics AirPlayAudienceMode = "lyrics"
	AirPlayAudienceCDG    AirPlayAudienceMode = "cdg"
)

type AirPlayOutputPhase string

const (
	AirPlayPhaseIdle          AirPlayOutputPhase = "idle"
	AirPlayPhaseRouteSelected AirPlayOutputPhase = "route_selected"
	AirPlayPhaseBuffering     AirPlayOutputPhase = "buffering"
	AirPlayPhasePlaying       AirPlayOutputPhase = "playing"
	AirPlayPhaseFailed        AirPlayOutputPhase = "failed"
)

type AirPlayState struct {
	Active              bool                `json:"active"`
	AudioActive         bool                `json:"audioActive"`
	RouteName           *string             `json:"routeName"`
	Mode                AirPlayAudienceMode `json:"mode"`
	Phase               AirPlayOutputPhase  `json:"phase"`
	Detail              *string             `json:"detail"`
	DisplayedPositionMS *uint64             `json:"displayedPositionMs"`
	StreamGeneration    uint64              `json:"streamGeneration"`
	LatencyMS           *uint64             `json:"latencyMs"`
}

type AirPlayColor struct {
	Red   float64 `json:"red"`
	Green float64 `json:"green"`
	Blue  float64 `json:"blue"`
	Alpha float64 `json:"alpha"`
}

type AirPlayViewport struct {
	WidthPX       uint32 `json:"widthPx"`
	HeightPX      uint32 `json:"heightPx"`
	BottomInsetPX uint32 `json:"bottomInsetPx"`
}

type AudiencePresentationSpec struct {
	ContentWidthRatio   float64      `json:"contentWidthRatio"`
	ContentMaxWidthPX   uint32       `json:"contentMaxWidthPx"`
	HorizontalPaddingPX uint32       `json:"horizontalPaddingPx"`
	VerticalPaddingPX   uint32       `json:"verticalPaddingPx"`
	LineGapPX           uint32       `json:"lineGapPx"`
	FontSizePX          uint32       `json:"fontSizePx"`
	LineHeightMultiple  float64      `json:"lineHeightMultiple"`
	ActiveScale         float64      `json:"activeScale"`
	StatusFontSizePX    uint32       `json:"statusFontSizePx"`
	ActiveGlowBlurPX    uint32       `json:"activeGlowBlurPx"`
	ActiveTextColor     AirPlayColor `json:"activeTextColor"`
	PastTextColor       AirPlayColor `json:"pastTextColor"`
	FutureTextColor     AirPlayColor `json:"futureTextColor"`
	PlainTextColor      AirPlayColor `json:"plainTextColor"`
	StatusTextColor     AirPlayColor `json:"statusTextColor"`
	ActiveGlowColor     AirPlayColor `json:"activeGlowColor"`
}

type AirPlayAudienceMessages struct {
	SelectSong    string `json:"selectSong"`
	LoadingLyrics string `json:"loadingLyrics"`
	NoLyrics      string `json:"noLyrics"`
	AddLyrics     string `json:"addLyrics"`
}

type AudienceState struct {
	Mode             AirPlayAudienceMode      `json:"mode"`
	SongID           *string                  `json:"songId"`
	Lines            []LyricLine              `json:"lines"`
	OffsetMS         int64                    `json:"offsetMs"`
	IsLoading        bool                     `json:"isLoading"`
	LyricsFontStep   int8                     `json:"lyricsFontStep"`
	Messages         AirPlayAudienceMessages  `json:"messages"`
	Viewport         AirPlayViewport          `json:"viewport"`
	PresentationSpec AudiencePresentationSpec `json:"presentationSpec"`
}

type PlaybackPositionEvent struct {
	MS                  uint64           `json:"ms"`
	TransportGeneration uint64           `json:"transport_generation"`
	Snapshot            PlaybackSnapshot `json:"snapshot"`
}

type PlaybackEndedEvent struct {
	SongID string `json:"song_id"`
}
type PlaybackErrorEvent struct {
	SongID string        `json:"song_id"`
	Error  *CommandError `json:"error"`
}
type TrackTransitionedEvent struct {
	TransitionSerial uint64           `json:"transition_serial"`
	FromSongID       string           `json:"from_song_id"`
	ToSongID         string           `json:"to_song_id"`
	State            PlaybackSnapshot `json:"state"`
}
type RemotePlaybackReconnectEvent struct {
	SongID      string `json:"song_id"`
	RequestID   uint64 `json:"request_id"`
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"max_attempts"`
	Reason      string `json:"reason"`
}
type RemotePlaybackResyncEvent struct {
	SongID              string `json:"song_id"`
	RequestedPositionMS uint64 `json:"requested_position_ms"`
	ActualPositionMS    uint64 `json:"actual_position_ms"`
}
type RemotePlaybackFailedEvent struct {
	SongID    string `json:"song_id"`
	RequestID uint64 `json:"request_id"`
	Reason    string `json:"reason"`
}
