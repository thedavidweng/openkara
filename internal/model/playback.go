package model

import "strings"

type PlaybackState string

const (
	PlaybackIdle    PlaybackState = "idle"
	PlaybackLoading PlaybackState = "loading"
	PlaybackPlaying PlaybackState = "playing"
)

type PreviewStemRole string

const (
	PreviewStemRoleAccompaniment PreviewStemRole = "accompaniment"
	PreviewStemRoleLeadVocal     PreviewStemRole = "lead_vocal"
	PreviewStemRoleBackingVocal  PreviewStemRole = "backing_vocal"
)

type PreviewStemChannel struct {
	ID     string
	Role   PreviewStemRole
	Label  *string
	Volume float32
	Muted  bool
}

// IsYouTubeQueueID reports the video-source queue identity reserved by ADR 0036.
func IsYouTubeQueueID(songID string) bool { return strings.HasPrefix(songID, "yt:") }

// VideoMediaState is the transport state read from a video page.
type VideoMediaState struct {
	Ended         bool
	Paused        bool
	CurrentTimeMS uint64
	DurationMS    *uint64
}

type PlaybackSnapshot struct {
	SongID *string
	Title  *string
	Artist *string
	// ArtworkURL and Key describe a streamed song: its cover and the key it
	// was recorded in.
	ArtworkURL          *string
	Key                 *string
	TransportGeneration uint64
	State               PlaybackState
	IsPlaying           bool
	PositionMS          uint64
	DurationMS          *uint64
	BufferedMS          uint64
	Volume              float32
	StemVolumes         StemLevels
	HasStems            bool
	StemMode            *StemMode
	PreviewStems        []PreviewStemChannel
	PitchSemitones      int8
	TempoRate           float32
}

type StemLevels struct {
	Vocals        float32
	Accompaniment float32
	Drums         float32
	Bass          float32
	Other         float32
	Master        float32
}

func DefaultStemLevels() StemLevels {
	return StemLevels{Vocals: 1, Accompaniment: 1, Drums: 1, Bass: 1, Other: 1, Master: 1}
}

type EqBand struct {
	FrequencyHz float32
	GainDB      float32
	Q           float32
}

type EqSettings struct {
	Enabled bool
	Bands   [5]EqBand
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
	Enabled    bool
	DurationMS uint32
}

type PeakLevels struct {
	WriteIndex int
	Peaks      [][2]float32
}

type QueueItem struct {
	ID     string
	SongID string
	Singer *string
	Title  *string
	Artist *string
	Source *string
}

type Singer struct {
	Name string
}

type RotationMode string

const (
	RotationRoundRobin RotationMode = "round_robin"
	RotationSingle     RotationMode = "single"
)

type RotationState struct {
	SingerNames  []string
	CurrentIndex int
	Mode         RotationMode
	Active       bool
}

type CdgFrame struct {
	TransportGeneration uint64
	FrameVersion        uint64
	PacketIndex         uint64
	Width               int
	Height              int
	RGBA                []byte
}

type MonitorInfo struct {
	ID          string
	Label       string
	Index       int
	Width       int
	Height      int
	ScaleFactor float64
	Primary     bool
	Internal    bool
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
	Active              bool
	AudioActive         bool
	RouteName           *string
	Mode                AirPlayAudienceMode
	Phase               AirPlayOutputPhase
	Detail              *string
	DisplayedPositionMS *uint64
	StreamGeneration    uint64
	LatencyMS           *uint64
}

type PlaybackPositionEvent struct {
	MS                  uint64
	TransportGeneration uint64
	Snapshot            PlaybackSnapshot
}

type RemotePlaybackReconnectEvent struct {
	SongID      string
	RequestID   uint64
	Attempt     uint32
	MaxAttempts uint32
	Reason      string
}

type RemotePlaybackResyncEvent struct {
	SongID              string
	RequestedPositionMS uint64
	ActualPositionMS    uint64
}

type RemotePlaybackFailedEvent struct {
	SongID    string
	RequestID uint64
	Reason    string
}

type PlaybackErrorEvent struct {
	SongID string
	Title  string
	Error  *CommandError
}
type TrackTransitionedEvent struct {
	TransitionSerial uint64
	FromSongID       string
	ToSongID         string
	State            PlaybackSnapshot
}
