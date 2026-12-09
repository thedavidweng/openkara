package airplay

import "github.com/thedavidweng/openkara/internal/model"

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
	Mode             model.AirPlayAudienceMode `json:"mode"`
	SongID           *string                   `json:"songId"`
	Lines            []model.LyricLine         `json:"lines"`
	OffsetMS         int64                     `json:"offsetMs"`
	IsLoading        bool                      `json:"isLoading"`
	LyricsFontStep   int8                      `json:"lyricsFontStep"`
	Messages         AirPlayAudienceMessages   `json:"messages"`
	Viewport         AirPlayViewport           `json:"viewport"`
	PresentationSpec AudiencePresentationSpec  `json:"presentationSpec"`
}
