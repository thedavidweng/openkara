package stage

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

const plainLinesPerPage = 8

func effectiveLyricsPosition(snapshot model.PlaybackSnapshot, offsetMS int64) int64 {
	return int64(snapshot.PositionMS) + offsetMS
}

func activeLyricLineIndex(lines []model.LyricLine, positionMS int64) int {
	return sort.Search(len(lines), func(i int) bool { return int64(lines[i].TimeMS) > positionMS }) - 1
}

func wordProgress(word model.LyricWord, positionMS int64) float64 {
	start := int64(word.TimeMS)
	end := int64(word.EndMS)
	if end <= start {
		if positionMS >= start {
			return 1
		}
		return 0
	}
	return math.Max(0, math.Min(1, float64(positionMS-start)/float64(end-start)))
}

func displayWordText(text string) string {
	return strings.TrimSpace(text)
}

func cjkOrKana(text string) bool {
	for _, r := range text {
		if (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3040 && r <= 0x30ff) || (r >= 0xac00 && r <= 0xd7af) {
			return true
		}
	}
	return false
}

func wordTokenGap(current string, next *string) string {
	if next == nil {
		return ""
	}
	left, right := displayWordText(current), displayWordText(*next)
	if left == "" || right == "" {
		return ""
	}
	if cjkOrKana(left) && cjkOrKana(right) {
		return ""
	}
	return " "
}

type lyricLineVisualState int

const (
	lyricLineFuture lyricLineVisualState = iota
	lyricLineActive
	lyricLinePast
	lyricLinePlain
)

func lyricStateFor(index, active int, plain bool) lyricLineVisualState {
	if plain {
		return lyricLinePlain
	}
	if index == active {
		return lyricLineActive
	}
	if index < active {
		return lyricLinePast
	}
	return lyricLineFuture
}

func lyricStateColor(theme uikit.Theme, state lyricLineVisualState) style.Color {
	switch state {
	case lyricLineActive, lyricLinePlain:
		return theme.LyricsActive
	case lyricLinePast:
		return theme.LyricsPast
	default:
		return theme.LyricsFuture
	}
}

// LyricSingerBadge labels a line owned by a duet singer or group.
func LyricSingerBadge(theme uikit.Theme, agent *model.LyricAgent) ui.Element {
	label := "Singer"
	border := theme.TextDimmer
	foreground := theme.Text
	borderStyle := style.Solid
	if agent != nil {
		if agent.Label != nil && strings.TrimSpace(*agent.Label) != "" {
			label = *agent.Label
		} else {
			switch agent.Slot {
			case model.LyricAgentSinger1:
				label = "Singer 1"
				border = theme.Accent
			case model.LyricAgentSinger2:
				label = "Singer 2"
				border = theme.TextDim
				foreground = theme.TextDim
				borderStyle = style.Dashed
			case model.LyricAgentGroup:
				label = "Both"
				border = theme.Text
			}
		}
	}
	badge := ui.Row().Style(
		style.Width(style.Auto), style.Padding(1.625, 6.5), style.Radius(theme.Radius.Pill),
		style.BorderWidth(1), style.BorderColor(border), style.BorderStyle(borderStyle), style.NoShrink(true),
	)
	badge.Children(func() {
		ui.Text(label).Style(style.FontSize(10.5), style.FontWeight(style.Semibold), style.LineHeight(1), style.TextColor(foreground))
	})
	return badge
}

type lyricsViewKey struct {
	doc         *model.LyricsDocument
	loading     bool
	songID      string
	active      int
	align       config.LyricsAlignment
	roman       bool
	blur        bool
	fontStep    int
	page        int
	followNonce int
}

func lyricsFontStep(store *uistate.AppStore) int {
	size := store.LyricsFontSize.Peek()
	step := int(math.Round(float64(size-32) / 4))
	return max(-2, min(2, step))
}

func snapshotSongID(snapshot model.PlaybackSnapshot) string {
	if snapshot.SongID != nil {
		return *snapshot.SongID
	}
	return ""
}

func playbackSongID(store *uistate.AppStore) string {
	return snapshotSongID(store.Playback.Peek())
}

func playbackOrLyricsSongID(store *uistate.AppStore) string {
	if songID := playbackSongID(store); songID != "" {
		return songID
	}
	if doc := store.Lyrics.Peek(); doc != nil {
		return doc.SongID
	}
	return ""
}

func currentLyricsKey(store *uistate.AppStore) lyricsViewKey {
	doc := store.Lyrics.Get()
	songID := snapshotSongID(store.Playback.Get())
	if songID == "" {
		if song := store.CurrentSong.Get(); song != nil {
			songID = song.Hash
		}
	}
	active := -1
	page := 0
	if doc != nil {
		active = activeLyricLineIndex(doc.Lines, int64(store.PlaybackPositionMS.Get())+store.LyricsOffsetMs.Get())
		page = store.PlainTextPage.Get().PageIndex
	}
	return lyricsViewKey{
		doc:      doc,
		loading:  store.LyricsLoading.Get(),
		songID:   songID,
		active:   active,
		align:    store.LyricsAlign.Get(),
		roman:    store.LyricsRomanization.Get(),
		blur:     store.LyricsBlur.Get(),
		fontStep: lyricsFontStep(store),
		page:     page,
	}
}

// LyricsPanel is the scrolling karaoke lyrics surface.
type lyricsFollowState struct {
	enabled *ui.Signal[bool]
	nonce   *ui.Signal[int]
	scroll  *ui.ScrollState
}

func newLyricsFollowState() lyricsFollowState {
	return lyricsFollowState{enabled: ui.NewSignal(true), nonce: ui.NewSignal(0), scroll: ui.NewScrollState()}
}

func LyricsPanel(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	follow := newLyricsFollowState()
	root := ui.Box().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Grow(1),
		style.Position(style.Relative), style.Overflow(style.Clip),
	).Label("Lyrics panel").Group()
	root.Children(func() {
		ui.DynamicOn(func() lyricsViewKey { key := currentLyricsKey(store); key.followNonce = follow.nonce.Get(); return key }, func(key lyricsViewKey) {
			if key.songID == "" {
				lyricsStatusMessage(theme, "Select a song to start", theme.TextDimmer)
				return
			}
			if key.loading {
				lyricsStatusMessage(theme, "Loading lyrics...", theme.TextDim)
				return
			}
			doc := store.Lyrics.Peek()
			if doc == nil || len(doc.Lines) == 0 {
				lyricsEmptyState(store, theme, key.songID)
				return
			}
			renderLyricsSurface(store, theme, doc, key, follow)
		})
	})
	return root
}

func lyricsStatusMessage(theme uikit.Theme, message string, color style.Color) {
	box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center))
	box.Children(func() {
		ui.Text(message).Style(style.FontSize(14), style.TextColor(color))
	})
}

func lyricsEmptyState(store *uistate.AppStore, theme uikit.Theme, songID string) {
	box := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center), style.Gap(13))
	box.Children(func() {
		ui.Text("No lyrics available for this track").Style(style.FontSize(14), style.TextColor(theme.TextDimmer))
		if songID != "" && !isYouTubeSongID(songID) {
			button := ui.Button("Add Lyrics").Style(
				style.Padding(6.5, 13), style.Radius(theme.Radius.MD), style.Background(theme.Hover),
				style.FontSize(13), style.TextColor(theme.ControlPrimary),
				style.Hover(style.Background(theme.Active)),
			)
			button.OnClick(func() { openLyricsEditor(store) })
		}
	})
}

func renderLyricsSurface(store *uistate.AppStore, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, follow lyricsFollowState) {
	scroll := ui.ScrollView().TrackScroll(follow.scroll).Style(
		style.Width(style.Fill), style.Grow(1), style.Height(style.Fill),
		style.Padding(32.5, 52, 78, 52),
	)
	scroll.OnScroll(func(ui.ScrollEvent) bool {
		follow.enabled.Set(false)
		return false
	})
	scroll.Children(func() {
		if doc.Timing == model.LyricsTimingPlain {
			renderPlainLyrics(store, theme, doc, key)
			return
		}
		outer := ui.Column().Style(style.Width(style.Fill), style.Align(style.Center))
		outer.Children(func() {
			centered := key.align != config.LyricsAlignmentLeft
			gap := float32(29.25)
			if centered {
				gap = 16
			}
			column := ui.Column().Style(style.Width(style.Fill), style.MaxWidth(728), style.Gap(gap))
			column.Children(func() {
				for i, line := range doc.Lines {
					lyricLineView(store, theme, line, i, key.active, key, follow)
				}
				if !centered {
					ui.Spacer().Style(style.Height(180), style.NoShrink(true))
				}
			})
		})
	})

	LyricsPanelToolbar(store).Style(style.Position(style.Absolute), style.Right(13), style.Top(13), style.ZIndex(10))
	if doc.Timing != model.LyricsTimingPlain {
		followPlayingButton(store, theme, follow).Style(style.Position(style.Absolute), style.Left(13), style.Top(13), style.ZIndex(10))
	}
	lyricsBottomControls(store, theme).Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(16.25), style.ZIndex(10))
}

func steppedFontSize(step int, values [5]float32) float32 {
	return values[max(-2, min(2, step))+2]
}

func standardLyricsFontSize(step int) float32 {
	return steppedFontSize(step, [5]float32{16.25, 19.5, 24.375, 29.25, 39})
}

func standardRomanFontSize(step int) float32 {
	return steppedFontSize(step, [5]float32{14.625, 16.25, 19.5, 24.375, 29.25})
}

func standardSecondaryFontSize(step int) float32 {
	return steppedFontSize(step, [5]float32{10.5, 11.375, 13, 14.625, 19.5})
}

func centeredLyricsFontSize(step int) float32 {
	return 32 * steppedFontSize(step, [5]float32{0.76, 0.88, 1, 1.14, 1.28})
}

func lyricLineView(store *uistate.AppStore, theme uikit.Theme, line model.LyricLine, index, active int, key lyricsViewKey, follow lyricsFollowState) {
	state := lyricStateFor(index, active, false)
	left := key.align == config.LyricsAlignmentLeft
	fontSize := standardLyricsFontSize(key.fontStep)
	if !left {
		fontSize = centeredLyricsFontSize(key.fontStep)
	}
	distance := 0
	if active >= 0 {
		distance = int(math.Abs(float64(index - active)))
	}
	scale := float32(1)
	blur := float32(0)
	if state != lyricLineActive && active >= 0 {
		if left {
			if distance == 1 {
				scale = 0.98
			} else if distance >= 2 {
				scale = float32(math.Max(0.94, 1-float64(distance)*0.018))
			}
			if key.blur {
				blur = float32(math.Min(5, 1+float64(distance)))
			}
		} else {
			scale = 0.97
			if key.blur {
				blur = float32(math.Min(3.5, 0.8+0.9*float64(distance)))
			}
		}
	}
	originX, originY := float32(0.5), float32(0.5)
	if left {
		originX = 0
	}
	attrs := []style.Attr{
		style.Width(style.Fill), style.Opacity(1), style.Scale(scale), style.Blur(blur), style.Origin(originX, originY),
		style.Cursor(style.CursorPointer),
	}
	if !left {
		attrs = append(attrs,
			style.Align(style.Center), style.Gap(fontSize*0.28), style.Padding(fontSize*0.42, fontSize*0.12),
			style.FontWeight(style.Semibold), style.LineHeight(1.22), style.LetterSpacing(-0.02*fontSize),
		)
	} else {
		attrs = append(attrs, style.Gap(26), style.LetterSpacing(-0.025*fontSize))
	}
	if !left {
		attrs = append(attrs, style.Justify(style.Center))
	}
	row := ui.Row().Style(attrs...)
	if state == lyricLineActive && follow.enabled.Peek() {
		animation := ui.Smooth
		row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &animation})
	}
	row.OnClick(func() { store.Seek(line.TimeMS) })
	row.Children(func() {
		if left {
			leftColumn := ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4.875), style.Align(style.Start))
			leftColumn.Children(func() {
				if line.Agent != nil {
					LyricSingerBadge(theme, line.Agent)
				}
				lyricMainText(store, theme, line, state, key, fontSize, style.Start)
				lyricBackgroundWords(theme, line, state, key, fontSize, false)
			})
			if key.roman && line.Roman != nil && strings.TrimSpace(*line.Roman) != "" {
				roman := ui.Column().Style(style.Width(234), style.MinWidth(182), style.NoShrink(true))
				roman.Children(func() {
					ui.Text(*line.Roman).Style(
						style.FontSize(standardRomanFontSize(key.fontStep)), style.FontWeight(style.Medium),
						style.TextColor(lyricStateColor(theme, state)), style.LetterSpacing(-0.025*standardRomanFontSize(key.fontStep)),
					)
				})
			}
			return
		}

		content := ui.Column().Style(style.Align(style.Center), style.Gap(3.25))
		content.Children(func() {
			if line.Agent != nil {
				LyricSingerBadge(theme, line.Agent)
			}
			lyricMainText(store, theme, line, state, key, fontSize, style.Center)
			if key.roman && line.Roman != nil && strings.TrimSpace(*line.Roman) != "" {
				opacity := float32(0.3)
				if state == lyricLineActive {
					opacity = 0.5
				}
				ui.Text(*line.Roman).Style(
					style.FontSize(float32(math.Max(10, float64(fontSize*0.5)))), style.LineHeight(1.5),
					style.FontWeight(style.Medium), style.TextAlign(style.Center),
					style.TextColor(theme.LyricsActive.Alpha(opacity)), style.LetterSpacing(0.02*fontSize),
				)
			}
			lyricBackgroundWords(theme, line, state, key, fontSize, true)
		})
	})
}

func lyricMainText(store *uistate.AppStore, theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize float32, align style.Alignment) {
	weight := style.Medium
	if len(line.Words) == 0 {
		weight = style.Semibold
	}
	if len(line.Words) > 0 {
		if state == lyricLineActive {
			spans := ui.Spans(karaokeWordSpans(theme.LyricsActive.Alpha(0), line.Words, fontSize)).Style(style.Width(style.Fill), style.TextAlign(align), style.FontSize(fontSize), style.FontWeight(weight))
			spans.DrawOver(func(p *ui.Painter, r ui.Rect) {
				position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
				paintKaraokeWordSweep(p, r, theme, line.Words, position, fontSize, align)
			})
			ui.Effect(func() {
				store.PlaybackPositionMS.Get()
				store.LyricsOffsetMs.Get()
				spans.Repaint()
			})
		} else {
			ui.Spans(karaokeWordSpans(lyricStateColor(theme, state), line.Words, fontSize)).Style(style.Width(style.Fill), style.TextAlign(align), style.FontSize(fontSize), style.FontWeight(weight))
		}
		return
	}
	if strings.TrimSpace(line.Text) != "" {
		ui.Text(line.Text).Style(
			style.Width(style.Fill), style.TextAlign(align), style.FontSize(fontSize), style.FontWeight(weight),
			style.TextColor(lyricStateColor(theme, state)),
		)
	}
}

func lyricBackgroundWords(theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize float32, centered bool) {
	if state != lyricLineActive || len(line.BgWords) == 0 {
		return
	}
	parts := make([]string, 0, len(line.BgWords))
	for _, word := range line.BgWords {
		if text := displayWordText(word.Text); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return
	}
	size := standardSecondaryFontSize(key.fontStep)
	color := theme.TextDim
	if centered {
		size = float32(math.Max(10, float64(fontSize*0.7)))
		color = theme.LyricsActive.Alpha(0.4)
	}
	align := style.Start
	if centered {
		align = style.Center
	}
	ui.Text(strings.Join(parts, " ")).Style(
		style.Width(style.Fill), style.TextAlign(align), style.FontSize(size), style.FontWeight(style.Medium), style.TextColor(color),
	)
}

func karaokeWordSpans(color style.Color, words []model.LyricWord, fontSize float32) []ui.Span {
	spans := make([]ui.Span, 0, len(words))
	for i, word := range words {
		text := displayWordText(word.Text)
		if text == "" {
			continue
		}
		if i+1 < len(words) {
			next := words[i+1].Text
			text += wordTokenGap(word.Text, &next)
		}
		spans = append(spans, ui.Span{Text: text, Style: style.Of(style.TextColor(color), style.FontSize(fontSize), style.FontWeight(style.Medium))})
	}
	return spans
}

type karaokeWordRange struct {
	start, end int
	word       model.LyricWord
}

type karaokeWordGeometry struct {
	start, end float32
	ok         bool
}

func karaokeWordsDisplayText(words []model.LyricWord) string {
	var out strings.Builder
	for i, word := range words {
		text := displayWordText(word.Text)
		if text == "" {
			continue
		}
		out.WriteString(text)
		if i+1 < len(words) {
			next := words[i+1].Text
			out.WriteString(wordTokenGap(word.Text, &next))
		}
	}
	return out.String()
}

func karaokeWordRuneRanges(words []model.LyricWord) []karaokeWordRange {
	ranges := make([]karaokeWordRange, 0, len(words))
	at := 0
	for i, word := range words {
		text := displayWordText(word.Text)
		if text == "" {
			continue
		}
		start := at
		at += utf8.RuneCountInString(text)
		ranges = append(ranges, karaokeWordRange{start: start, end: at, word: word})
		if i+1 < len(words) {
			next := words[i+1].Text
			at += utf8.RuneCountInString(wordTokenGap(word.Text, &next))
		}
	}
	return ranges
}

func karaokeWordRangeAt(ranges []karaokeWordRange, runeIndex int) int {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].end > runeIndex })
	if i < len(ranges) && runeIndex >= ranges[i].start {
		return i
	}
	return -1
}

func karaokeSweepAlpha(x, start, width, fade, progress float32) float32 {
	if progress <= 0 {
		return 0.4
	}
	if progress >= 1 {
		return 1
	}
	if width <= 0 || fade <= 0 {
		return 0.4 + 0.6*progress
	}
	boundary := start - fade + progress*(width+fade)
	if x <= boundary {
		return 1
	}
	if x >= boundary+fade {
		return 0.4
	}
	return 1 - 0.6*(x-boundary)/fade
}

func karaokeTextAttrs(fontSize float32, align style.Alignment) style.Attr {
	letterSpacing := -0.025 * fontSize
	if align == style.Center {
		letterSpacing = -0.02 * fontSize
		return style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LetterSpacing(letterSpacing), style.LineHeight(1.22))
	}
	return style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LetterSpacing(letterSpacing))
}

type karaokeSweepKey struct {
	words     *model.LyricWord
	wordCount int
	widthBits uint32
	fontBits  uint32
	align     style.Alignment
}

type karaokeSweepGlyph struct {
	cluster int
	center  float32
}

type karaokeSweepPaint func(*ui.Painter, float32, float32, style.Color, func(int) (style.Color, bool))

type karaokeSweepEntry struct {
	paint      karaokeSweepPaint
	text       string
	ranges     []karaokeWordRange
	geometry   []karaokeWordGeometry
	glyphs     []karaokeSweepGlyph
	runeToWord []int16
	runeCount  int
}

var karaokeSweepCache = struct {
	sync.Mutex
	items map[karaokeSweepKey]*karaokeSweepEntry
	order []karaokeSweepKey
}{items: make(map[karaokeSweepKey]*karaokeSweepEntry)}

var karaokeAlphaPool = sync.Pool{New: func() any { return make([]float32, 0, 256) }}

func karaokeWordsMatchText(text string, words []model.LyricWord) bool {
	at := 0
	match := func(part string) bool {
		if len(text)-at < len(part) || text[at:at+len(part)] != part {
			return false
		}
		at += len(part)
		return true
	}
	for i, word := range words {
		part := displayWordText(word.Text)
		if part == "" {
			continue
		}
		if !match(part) {
			return false
		}
		if i+1 < len(words) {
			next := words[i+1].Text
			if !match(wordTokenGap(word.Text, &next)) {
				return false
			}
		}
	}
	return at == len(text)
}

func sameKaraokeWordShape(entry *karaokeSweepEntry, words []model.LyricWord) bool {
	at := 0
	for _, word := range words {
		if displayWordText(word.Text) == "" {
			continue
		}
		if at >= len(entry.ranges) {
			return false
		}
		r := entry.ranges[at]
		if r.word.TimeMS != word.TimeMS || r.word.EndMS != word.EndMS || r.end-r.start != utf8.RuneCountInString(displayWordText(word.Text)) {
			return false
		}
		at++
	}
	return at == len(entry.ranges)
}

func buildKaraokeSweepEntry(p *ui.Painter, width float32, words []model.LyricWord, text string, fontSize float32, align style.Alignment) *karaokeSweepEntry {
	shaped := *p.ShapeText(text, karaokeTextAttrs(fontSize, align), width)
	if len(shaped.Lines) == 0 {
		return nil
	}
	shaped.Lines = append(shaped.Lines[:0:0], shaped.Lines...)
	for i := range shaped.Lines {
		line := &shaped.Lines[i]
		line.Glyphs = append(line.Glyphs[:0:0], line.Glyphs...)
		if align == style.Center {
			dx := (width-line.Width)/2 - line.X
			if dx != 0 {
				line.X += dx
				for j := range line.Glyphs {
					line.Glyphs[j].X += dx
				}
			}
		}
	}

	ranges := karaokeWordRuneRanges(words)
	geometry := make([]karaokeWordGeometry, len(ranges))
	maxCluster := -1
	for _, line := range shaped.Lines {
		for _, glyph := range line.Glyphs {
			if glyph.Cluster > maxCluster {
				maxCluster = glyph.Cluster
			}
			wordIndex := karaokeWordRangeAt(ranges, glyph.Cluster)
			if wordIndex < 0 {
				continue
			}
			g := &geometry[wordIndex]
			x0, x1 := glyph.X, glyph.X+glyph.Advance
			if !g.ok {
				g.start, g.end, g.ok = x0, x1, true
				continue
			}
			g.start = min(g.start, x0)
			g.end = max(g.end, x1)
		}
	}
	runeCount := maxCluster + 1
	runeToWord := make([]int16, runeCount)
	for i := range runeToWord {
		runeToWord[i] = -1
	}
	glyphs := make([]karaokeSweepGlyph, 0)
	for _, line := range shaped.Lines {
		for _, glyph := range line.Glyphs {
			wordIndex := karaokeWordRangeAt(ranges, glyph.Cluster)
			if wordIndex >= 0 && wordIndex <= math.MaxInt16 && glyph.Cluster >= 0 {
				runeToWord[glyph.Cluster] = int16(wordIndex)
				glyphs = append(glyphs, karaokeSweepGlyph{cluster: glyph.Cluster, center: glyph.X + glyph.Advance/2})
			}
		}
	}
	entry := &karaokeSweepEntry{text: text, ranges: ranges, geometry: geometry, glyphs: glyphs, runeToWord: runeToWord, runeCount: runeCount}
	entry.paint = func(p *ui.Painter, x, y float32, base style.Color, colorAt func(int) (style.Color, bool)) {
		p.TextColored(&shaped, x, y, base, colorAt)
	}
	return entry
}

func cachedKaraokeSweepEntry(p *ui.Painter, width float32, words []model.LyricWord, fontSize float32, align style.Alignment) *karaokeSweepEntry {
	if len(words) == 0 {
		return nil
	}
	key := karaokeSweepKey{words: &words[0], wordCount: len(words), widthBits: math.Float32bits(width), fontBits: math.Float32bits(fontSize), align: align}
	valid := func(entry *karaokeSweepEntry) bool {
		return entry != nil && sameKaraokeWordShape(entry, words) && karaokeWordsMatchText(entry.text, words)
	}
	karaokeSweepCache.Lock()
	if entry := karaokeSweepCache.items[key]; valid(entry) {
		karaokeSweepCache.Unlock()
		return entry
	}
	karaokeSweepCache.Unlock()

	text := karaokeWordsDisplayText(words)
	entry := buildKaraokeSweepEntry(p, width, words, text, fontSize, align)
	if entry == nil {
		return nil
	}
	karaokeSweepCache.Lock()
	if existing := karaokeSweepCache.items[key]; valid(existing) {
		karaokeSweepCache.Unlock()
		return existing
	}
	if karaokeSweepCache.items[key] == nil {
		karaokeSweepCache.order = append(karaokeSweepCache.order, key)
	}
	karaokeSweepCache.items[key] = entry
	for len(karaokeSweepCache.order) > 64 {
		oldest := karaokeSweepCache.order[0]
		copy(karaokeSweepCache.order, karaokeSweepCache.order[1:])
		karaokeSweepCache.order = karaokeSweepCache.order[:len(karaokeSweepCache.order)-1]
		delete(karaokeSweepCache.items, oldest)
	}
	karaokeSweepCache.Unlock()
	return entry
}

func paintKaraokeWordSweep(p *ui.Painter, r ui.Rect, theme uikit.Theme, words []model.LyricWord, positionMS int64, fontSize float32, align style.Alignment) {
	if len(words) == 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	entry := cachedKaraokeSweepEntry(p, r.W, words, fontSize, align)
	if entry == nil || entry.runeCount == 0 {
		return
	}

	alphas := karaokeAlphaPool.Get().([]float32)
	if cap(alphas) < entry.runeCount {
		alphas = make([]float32, entry.runeCount)
	} else {
		alphas = alphas[:entry.runeCount]
	}
	defer karaokeAlphaPool.Put(alphas[:0])
	for i := range alphas {
		alphas[i] = 0.4
	}

	fade := fontSize * 1.22 * 0.5
	for _, glyph := range entry.glyphs {
		if glyph.cluster < 0 || glyph.cluster >= len(entry.runeToWord) || entry.runeToWord[glyph.cluster] < 0 {
			continue
		}
		wordIndex := int(entry.runeToWord[glyph.cluster])
		word := entry.ranges[wordIndex].word
		progress := float32(wordProgress(word, positionMS))
		alpha := 0.4 + 0.6*progress
		if g := entry.geometry[wordIndex]; g.ok {
			alpha = karaokeSweepAlpha(glyph.center, g.start, g.end-g.start, fade, progress)
		}
		alphas[glyph.cluster] = alpha
	}
	base := theme.LyricsActive
	entry.paint(p, r.X, r.Y, base.Alpha(0.4), func(runeIndex int) (style.Color, bool) {
		if runeIndex >= 0 && runeIndex < len(alphas) {
			return base.Alpha(alphas[runeIndex]), true
		}
		return base.Alpha(0.4), true
	})
}

func plainPageCount(lineCount int) int {
	if lineCount == 0 {
		return 1
	}
	return (lineCount + plainLinesPerPage - 1) / plainLinesPerPage
}

func plainVisibleIndices(lineCount, page int) []int {
	pages := plainPageCount(lineCount)
	page = max(0, min(page, pages-1))
	start := page * plainLinesPerPage
	end := min(lineCount, start+plainLinesPerPage)
	indices := make([]int, 0, end-start)
	for i := start; i < end; i++ {
		indices = append(indices, i)
	}
	return indices
}

func setPlainTextPage(store *uistate.AppStore, doc *model.LyricsDocument, page int) {
	lineCount := 0
	if doc != nil {
		lineCount = len(doc.Lines)
	}
	pages := plainPageCount(lineCount)
	page = max(0, min(page, pages-1))
	visible := plainVisibleIndices(lineCount, page)
	starts := make([]int, pages)
	for i := range starts {
		starts[i] = i * plainLinesPerPage
	}
	active := -1
	if doc != nil {
		active = activeLyricLineIndex(doc.Lines, int64(store.PlaybackPositionMS.Peek())+store.LyricsOffsetMs.Peek())
	}
	store.PlainTextPage.Set(model.PlainTextPageState{PageIndex: page, PageCount: pages, PageStartIndices: starts, VisibleLines: visible, ActiveLineIndex: active})
}

func renderPlainLyrics(store *uistate.AppStore, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	page := min(max(key.page, 0), plainPageCount(len(doc.Lines))-1)
	indices := plainVisibleIndices(len(doc.Lines), page)
	fontSize := standardLyricsFontSize(key.fontStep) * 0.72
	column := ui.Column().Style(style.Width(style.Fill), style.Gap(14), style.Align(style.Center))
	column.Children(func() {
		for _, index := range indices {
			line := doc.Lines[index]
			color := theme.TextMuted
			if index == key.active {
				color = theme.Text
			}
			ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(color))
		}
		ui.Spacer().Style(style.Height(8))
		pager := ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center), style.Gap(12))
		pager.Children(func() {
			uikit.Button(theme, "Prev page", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page <= 0, OnClick: func() {
				setPlainTextPage(store, doc, page-1)
			}})
			ui.Textf("Page %d / %d", page+1, plainPageCount(len(doc.Lines))).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextMuted))
			uikit.Button(theme, "Next page", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page >= plainPageCount(len(doc.Lines))-1, OnClick: func() {
				setPlainTextPage(store, doc, page+1)
			}})
		})
	})
}

func lyricsUtilityPinned(store *uistate.AppStore) bool {
	return store.LyricsOffsetMs.Get() != 0 || lyricsFontStep(store) != 0
}

func contextualRevealStyle(store *uistate.AppStore) style.Attr {
	return style.Of(
		style.Opacity(func() float32 {
			if lyricsUtilityPinned(store) {
				return 1
			}
			return 0
		}),
		style.GroupHover(style.Opacity(1)),
		style.GroupFocusWithin(style.Opacity(1)),
	)
}

func circularLyricsButton(theme uikit.Theme, label string, icon *ui.SVG, active bool, onClick func()) ui.Element {
	fg := theme.TextDim
	bg := theme.Sidebar
	border := theme.BorderLight
	if active {
		fg = theme.ControlPrimary
		border = theme.Accent.Mix(theme.BorderLight, 0.6)
		bg = theme.Accent.Mix(theme.Sidebar, 0.82)
	}
	button := ui.Button("").Label(label).Tooltip(label).Style(
		style.Width(32), style.MinWidth(32), style.Height(32), style.MinHeight(32), style.Padding(0),
		style.Justify(style.Center), style.Align(style.Center), style.Radius(theme.Radius.Circle),
		style.BorderWidth(1), style.BorderColor(border), style.Background(bg), style.TextColor(fg),
		style.Hover(
			style.BorderColor(theme.Accent.Mix(theme.BorderLight, 0.72)), style.Background(theme.Hover), style.TextColor(theme.ControlPrimary),
		),
	)
	button.OnClick(onClick)
	button.Children(func() {
		uikit.SvgIcon(icon, 14).Style(style.TextColor(fg))
	})
	return button
}

// LyricsPanelToolbar exposes the floating lyrics presentation controls.
func LyricsPanelToolbar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Gap(6.5), contextualRevealStyle(store)).Label("Lyrics controls")
	row.Children(func() {
		circularLyricsButton(theme, "Toggle romanization", lucideLanguages, store.LyricsRomanization.Peek(), func() {
			next := !store.LyricsRomanization.Peek()
			store.LyricsRomanization.Set(next)
			saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
		})
		circularLyricsButton(theme, "Edit lyrics", lucideSVG(`<path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/>`), false, func() {
			openLyricsEditor(store)
		})
		circularLyricsButton(theme, "Toggle lyrics alignment", lucideAlignLeft, store.LyricsAlign.Peek() == config.LyricsAlignmentLeft, func() {
			next := config.LyricsAlignmentCenter
			if store.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
				next = config.LyricsAlignmentLeft
			}
			store.LyricsAlign.Set(next)
			saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
		})
	})
	return row
}

func openLyricsEditor(store *uistate.AppStore) {
	songID := playbackSongID(store)
	text := ""
	if doc := store.Lyrics.Peek(); doc != nil {
		text = doc.RawLRC
		if songID == "" {
			songID = doc.SongID
		}
	}
	if songID != "" {
		store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogLyricsEdit, LyricsEdit: &uistate.LyricsEditDialog{SongID: songID, Text: text}})
	}
}

func followPlayingButton(store *uistate.AppStore, theme uikit.Theme, follow lyricsFollowState) ui.Element {
	button := circularLyricsButton(theme, "Follow playing line", lucideLocateFixed, false, func() {
		follow.enabled.Set(true)
		follow.nonce.Set(follow.nonce.Peek() + 1)
	})
	return button.Style(contextualRevealStyle(store))
}

func lyricsPillButton(theme uikit.Theme, label string, aria string, onClick func()) ui.Element {
	button := ui.Button(label).Label(aria).Style(
		style.Padding(3.25, 8.125), style.Radius(theme.Radius.Pill), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.Background(style.Transparent), style.FontSize(11), style.FontWeight(style.Medium), style.TextColor(theme.TextDim),
		style.Hover(style.Background(theme.Hover.Alpha(0.72)), style.TextColor(theme.Text), style.BorderColor(theme.Accent.Mix(theme.BorderLight, 0.72))),
	)
	button.OnClick(onClick)
	return button
}

func lyricsControlPill(theme uikit.Theme) ui.Element {
	return ui.Row().Style(
		style.Align(style.Center), style.Gap(6.5), style.Padding(6.5, 8.125), style.Radius(theme.Radius.Pill),
		style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Background(theme.Sidebar),
		style.FontSize(11), style.TextColor(theme.TextDim), style.NoShrink(true),
	)
}

func lyricsBottomControls(store *uistate.AppStore, theme uikit.Theme) ui.Element {
	outer := ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), contextualRevealStyle(store)).Label("Lyrics timing and size controls")
	outer.Children(func() {
		row := ui.Row().Style(style.Align(style.Center), style.Gap(9.75))
		row.Children(func() {
			offset := lyricsControlPill(theme)
			offset.Children(func() {
				lyricsPillButton(theme, "-0.5s", "Lyrics earlier by 0.5 seconds", func() { adjustLyricsOffset(store, -500) })
				ui.Text(func() string {
					value := float64(store.LyricsOffsetMs.Get()) / 1000
					return fmt.Sprintf("%+.1fs", value)
				}).Style(style.MinWidth(61.75), style.TextAlign(style.Center), style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(func() style.Color {
					if store.LyricsOffsetMs.Get() == 0 {
						return theme.TextDim
					}
					return theme.ControlPrimary
				}))
				lyricsPillButton(theme, "+0.5s", "Lyrics later by 0.5 seconds", func() { adjustLyricsOffset(store, 500) })
				lyricsPillButton(theme, "Reset", "Reset lyrics timing", func() { setLyricsOffset(store, 0) })
			})

			font := lyricsControlPill(theme)
			font.Children(func() {
				lyricsPillButton(theme, "A-", "Decrease lyrics font size", func() { adjustLyricsFontStep(store, -1) })
				ui.Text(func() string {
					return [5]string{"XS", "S", "M", "L", "XL"}[lyricsFontStep(store)+2]
				}).Style(style.MinWidth(42.25), style.TextAlign(style.Center), style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(func() style.Color {
					if lyricsFontStep(store) == 0 {
						return theme.TextDim
					}
					return theme.ControlPrimary
				}))
				lyricsPillButton(theme, "A+", "Increase lyrics font size", func() { adjustLyricsFontStep(store, 1) })
				lyricsPillButton(theme, "Reset", "Reset lyrics font size", func() { setLyricsFontStep(store, 0) })
			})
		})
	})
	return outer
}

func adjustLyricsFontStep(store *uistate.AppStore, delta int) {
	setLyricsFontStep(store, lyricsFontStep(store)+delta)
}

func setLyricsFontStep(store *uistate.AppStore, step int) {
	step = max(-2, min(2, step))
	setLyricsFontSize(store, float32(32+4*step))
}

func setLyricsFontSize(store *uistate.AppStore, size float32) {
	size = float32(math.Max(24, math.Min(40, float64(size))))
	size = float32(math.Round(float64(size)/4) * 4)
	store.LyricsFontSize.Set(size)
	step := int8((size - 32) / 4)
	saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsFontStep = &step })
}

func adjustLyricsOffset(store *uistate.AppStore, delta int64) {
	setLyricsOffset(store, store.LyricsOffsetMs.Peek()+delta)
}

func setLyricsOffset(store *uistate.AppStore, offset int64) {
	store.LyricsOffsetMs.Set(offset)
	songID := playbackOrLyricsSongID(store)
	if songID == "" || store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Save lyrics timing", func(ctx context.Context) error {
		return store.Services.Lyrics.SetOffset(ctx, songID, offset)
	})
}
