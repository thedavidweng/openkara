package model

type LyricWord struct {
	TimeMS uint64
	EndMS  uint64
	Text   string
	Roman  *string
	// JoinsNext means the next token is a further syllable of the same word.
	JoinsNext bool
}

type LyricAgentSlot string

const (
	LyricAgentSinger1 LyricAgentSlot = "Singer1"
	LyricAgentSinger2 LyricAgentSlot = "Singer2"
	LyricAgentGroup   LyricAgentSlot = "Group"
	LyricAgentOther   LyricAgentSlot = "Other"
)

type LyricAgent struct {
	ID    string
	Label *string
	Slot  LyricAgentSlot
}

type LyricLine struct {
	TimeMS uint64
	// EndMS is when the line has been sung, or 0 when the source does not say.
	EndMS   uint64
	Text    string
	Words   []LyricWord
	BgWords []LyricWord
	Section *string
	Roman   *string
	Agent   *LyricAgent
}

type LyricsSource string

const (
	LyricsSourceLRCLib      LyricsSource = "lrc_lib"
	LyricsSourceLRCAPI      LyricsSource = "lrc_api"
	LyricsSourceLRCAPITTML  LyricsSource = "lrc_api_ttml"
	LyricsSourceAMLL        LyricsSource = "amll"
	LyricsSourceMusixmatch  LyricsSource = "musixmatch"
	LyricsSourceEmbedded    LyricsSource = "embedded"
	LyricsSourceSidecar     LyricsSource = "sidecar"
	LyricsSourceSidecarTTML LyricsSource = "sidecar_ttml"
	LyricsSourceSidecarLYS  LyricsSource = "sidecar_lys"
	LyricsSourceManual      LyricsSource = "manual"
	// LyricsSourceAligned is line-timed lyrics whose words were timed on this
	// computer.
	LyricsSourceAligned    LyricsSource = "aligned"
	LyricsSourceManualTTML LyricsSource = "manual_ttml"
	LyricsSourceManualLYS  LyricsSource = "manual_lys"
)

func StreamingLyricsSource(sourceID string) LyricsSource {
	return LyricsSource("streaming:" + sourceID)
}

type LyricsTimingKind string

const (
	LyricsTimingWord  LyricsTimingKind = "word"
	LyricsTimingLine  LyricsTimingKind = "line"
	LyricsTimingPlain LyricsTimingKind = "plain"
)

// Level orders timing kinds from plain text up to word timing.
func (k LyricsTimingKind) Level() int {
	switch k {
	case LyricsTimingWord:
		return 2
	case LyricsTimingLine:
		return 1
	}
	return 0
}

// LyricsOption is one source's lyrics for a song.
type LyricsOption struct {
	Source  LyricsSource
	Timing  LyricsTimingKind
	Current bool
}

type LyricsOptions struct {
	Options []LyricsOption
	// Automatic is false when the current lyrics are the user's own choice.
	Automatic bool
	// Failed lists the online sources that a refresh could not reach.
	Failed []string
}

type LyricsDocument struct {
	SongID   string
	Lines    []LyricLine
	Source   *LyricsSource
	OffsetMS int64
	RawLRC   string
	Timing   LyricsTimingKind
}

type LyricsFetchResult struct {
	Document           LyricsDocument
	WordTimedCheckedAt *int64
}

type LyricsMatch struct {
	SongID     string
	LRCPath    string
	SongTitle  *string
	SongArtist *string
}

type ImportLyricsResult struct {
	Matched   []LyricsMatch
	Unmatched []string
}

type PlainTextPageState struct {
	PageIndex        int
	PageCount        int
	PageStartIndices []int
	VisibleLines     []int
	ActiveLineIndex  int
}
