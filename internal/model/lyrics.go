package model

type LyricWord struct {
	TimeMS uint64  `json:"time_ms"`
	EndMS  uint64  `json:"end_ms"`
	Text   string  `json:"text"`
	Roman  *string `json:"roman,omitempty"`
}

type LyricAgentSlot string

const (
	LyricAgentSinger1 LyricAgentSlot = "Singer1"
	LyricAgentSinger2 LyricAgentSlot = "Singer2"
	LyricAgentGroup   LyricAgentSlot = "Group"
	LyricAgentOther   LyricAgentSlot = "Other"
)

type LyricAgent struct {
	ID    string         `json:"id"`
	Label *string        `json:"label"`
	Slot  LyricAgentSlot `json:"slot"`
}

type LyricLine struct {
	TimeMS  uint64      `json:"time_ms"`
	Text    string      `json:"text"`
	Words   []LyricWord `json:"words"`
	BgWords []LyricWord `json:"bg_words"`
	Section *string     `json:"section"`
	Roman   *string     `json:"roman"`
	Agent   *LyricAgent `json:"agent,omitempty"`
}

type LyricsSource string

const (
	LyricsSourceLRCLib      LyricsSource = "lrc_lib"
	LyricsSourceLRCAPI      LyricsSource = "lrc_api"
	LyricsSourceLRCAPITTML  LyricsSource = "lrc_api_ttml"
	LyricsSourceAMLL        LyricsSource = "amll"
	LyricsSourceEmbedded    LyricsSource = "embedded"
	LyricsSourceSidecar     LyricsSource = "sidecar"
	LyricsSourceSidecarTTML LyricsSource = "sidecar_ttml"
	LyricsSourceSidecarLYS  LyricsSource = "sidecar_lys"
	LyricsSourceManual      LyricsSource = "manual"
	LyricsSourceManualTTML  LyricsSource = "manual_ttml"
	LyricsSourceManualLYS   LyricsSource = "manual_lys"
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

type LyricsDocument struct {
	SongID   string           `json:"song_id"`
	Lines    []LyricLine      `json:"lines"`
	Source   *LyricsSource    `json:"source"`
	OffsetMS int64            `json:"offset_ms"`
	RawLRC   string           `json:"raw_lrc"`
	Timing   LyricsTimingKind `json:"timing_kind"`
}

type LyricsFetchResult struct {
	Document           LyricsDocument `json:"document"`
	WordTimedCheckedAt *int64         `json:"word_timed_checked_at,omitempty"`
}

type PlainTextPageState struct {
	PageIndex        int   `json:"page_index"`
	PageCount        int   `json:"page_count"`
	PageStartIndices []int `json:"page_start_indices"`
	VisibleLines     []int `json:"visible_lines"`
	ActiveLineIndex  int   `json:"active_line_index"`
}
