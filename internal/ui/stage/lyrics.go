package stage

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func activeLyricLineIndex(lines []model.LyricLine, positionMS int64) int {
	return sort.Search(len(lines), func(i int) bool { return int64(lines[i].TimeMS) > positionMS }) - 1
}

func wordProgress(word model.LyricWord, positionMS int64) float64 {
	start, end := int64(word.TimeMS), int64(word.EndMS)
	if end <= start {
		return pick(positionMS >= start, float64(1), float64(0))
	}
	return clamp01(float64(positionMS-start) / float64(end-start))
}

func displayWordText(text string) string { return strings.TrimSpace(text) }

func cjkOrKana(text string) bool {
	for _, r := range text {
		if (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3040 && r <= 0x30ff) || (r >= 0xac00 && r <= 0xd7af) {
			return true
		}
	}
	return false
}

func wordTokenGap(current string, next *string) string {
	left, right := displayWordText(current), displayWordText(stringOr(next, ""))
	if left == "" || right == "" || (cjkOrKana(left) && cjkOrKana(right)) {
		return ""
	}
	return " "
}

type lyricLineVisualState int

const (
	lyricLineFuture lyricLineVisualState = iota
	lyricLineActive
	lyricLinePast
)

func lyricStateFor(index, active int) lyricLineVisualState {
	return pick(index == active, lyricLineActive, pick(index < active, lyricLinePast, lyricLineFuture))
}

func lyricStateColorFor(theme uikit.Theme, state lyricLineVisualState, audience bool) style.Color {
	if audience {
		return []style.Color{style.Hex("#3a3a3c"), style.Hex("#ffffff"), style.Hex("#48484a")}[state]
	}
	return []style.Color{theme.LyricsFuture, theme.LyricsActive, theme.LyricsPast}[state]
}

// LyricSingerBadge labels a line owned by a duet singer or group.
func LyricSingerBadge(theme uikit.Theme, agent *model.LyricAgent) ui.Element {
	label, color := "Singer", theme.Text
	if agent != nil {
		if agent.Label != nil && strings.TrimSpace(*agent.Label) != "" {
			label = *agent.Label
		} else {
			switch agent.Slot {
			case model.LyricAgentSinger1:
				label, color = "Singer 1", theme.Accent
			case model.LyricAgentSinger2:
				label, color = "Singer 2", theme.TextDim
			case model.LyricAgentGroup:
				label = "Both"
			}
		}
	}
	badge := ui.Row().Style(style.Width(style.Auto), style.Padding(1, 6), style.Radius(theme.Radius.Pill), style.BorderWidth(1), style.BorderColor(color), style.NoShrink(true))
	badge.Children(func() {
		ui.Text(label).Style(style.FontSize(10.5), style.FontWeight(style.Semibold), style.LineHeight(1), style.TextColor(color))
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
	generated   *appstate.RomanizationResult
	blur        bool
	fontStep    int
	page        int
	followNonce int
	audience    bool
}

func lyricsFontStep(store *appstate.Store) int {
	return max(-2, min(2, int(math.Round(float64(store.LyricsFontSize.Peek()-32)/4))))
}

func snapshotSongID(snapshot model.PlaybackSnapshot) string { return stringOr(snapshot.SongID, "") }

func playbackSongID(store *appstate.Store) string { return snapshotSongID(store.Playback.Peek()) }

func currentLyricsKey(store *appstate.Store) lyricsViewKey {
	doc := store.Lyrics.Get()
	songID := snapshotSongID(store.Playback.Get())
	if songID == "" {
		if song := store.CurrentSong.Get(); song != nil {
			songID = song.Hash
		}
	}
	active, page := -1, 0
	if doc != nil {
		active = activeLyricLineIndex(doc.Lines, int64(store.PlaybackPositionMS.Get())+store.LyricsOffsetMs.Get())
		page = store.PlainTextPage.Get().PageIndex
	}
	return lyricsViewKey{doc: doc, loading: store.LyricsLoading.Get(), songID: songID, active: active, align: store.LyricsAlign.Get(), roman: store.LyricsRomanization.Get(), generated: store.RomanizedLines.Get(), blur: store.LyricsBlur.Get(), fontStep: lyricsFontStep(store), page: page}
}

func lyricsPanelKey(store *appstate.Store, audience bool, followNonce int) lyricsViewKey {
	key := currentLyricsKey(store)
	if audience {
		key.align = config.LyricsAlignmentCenter
	}
	key.followNonce = followNonce
	key.audience = audience
	return key
}

type lyricsFollowState struct {
	enabled *ui.Signal[bool]
	nonce   *ui.Signal[int]
	scroll  *ui.ScrollState
}

// LyricsPanel is the scrolling karaoke lyrics surface.
func LyricsPanel(store *appstate.Store) ui.Element { return lyricsPanel(store, false) }

func lyricsPanel(store *appstate.Store, audience bool) ui.Element {
	theme := themeFor(store)
	follow := lyricsFollowState{enabled: ui.NewSignal(true), nonce: ui.NewSignal(0), scroll: ui.NewScrollState()}
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Position(style.Relative), style.Overflow(style.Clip)).Label(tr(store, "a11y.lyricsPanel")).Group()
	root.Children(func() {
		ui.DynamicOn(func() lyricsViewKey { return lyricsPanelKey(store, audience, follow.nonce.Get()) }, func(key lyricsViewKey) {
			switch {
			case key.songID == "":
				lyricsStatusMessage(theme, tr(store, "lyrics.selectSong"), theme.TextDimmer)
			case key.loading:
				lyricsStatusMessage(theme, tr(store, "lyrics.loadingLyrics"), theme.TextDim)
			case key.doc == nil || len(key.doc.Lines) == 0:
				lyricsEmptyState(store, theme, key.songID)
			default:
				renderLyricsSurface(store, theme, key.doc, key, follow, audience)
			}
		})
	})
	return root
}

func lyricsStatusMessage(theme uikit.Theme, message string, color style.Color) {
	box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center))
	box.Children(func() { ui.Text(message).Style(style.FontSize(14), style.TextColor(color)) })
}

func lyricsEmptyState(store *appstate.Store, theme uikit.Theme, songID string) {
	uikit.Col(13, func() {
		ui.Text(tr(store, "lyrics.noLyrics")).Style(style.FontSize(14), style.TextColor(theme.TextDimmer))
		ui.Show(songID != "" && !isYouTubeSongID(songID), func() {
			uikit.Button(theme, tr(store, "lyrics.addLyrics"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { openLyricsEditor(store) }})
		})
	}).Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center))
}

const lyricsOpticalCenterRatio = float32(0.45)

func lyricFontSizeForStep(step int, audience bool) float32 {
	if audience {
		return []float32{48, 60, 72, 96, 96}[max(-2, min(2, step))+2]
	}
	return 32 + float32(step)*4
}

func centeredLyricsSpacerHeight(viewportHeight float32, fontStep int, audience bool, top bool) float32 {
	ratio := lyricsOpticalCenterRatio
	if !top {
		ratio = 1 - ratio
	}
	halfLine := lyricFontSizeForStep(fontStep, audience) * 1.22 / 2
	return max(0, viewportHeight*ratio-halfLine)
}

func renderLyricsSurface(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, follow lyricsFollowState, audience bool) {
	centered := doc.Timing != model.LyricsTimingPlain && key.align != config.LyricsAlignmentLeft
	padding := style.Padding(28, 40, 72, 40)
	if centered {
		padding = style.Padding(0, 40, 0, 40)
	}
	scroll := ui.ScrollView().TrackScroll(follow.scroll).Style(style.Width(style.Fill), style.Grow(1), style.Height(style.Fill), padding)
	scroll.OnScroll(func(ui.ScrollEvent) bool { follow.enabled.Set(false); return false })
	scroll.Children(func() {
		if doc.Timing == model.LyricsTimingPlain {
			if audience {
				ui.DynamicOn(func() float32 { return scroll.Size().Get().Height }, func(height float32) {
					renderPlainLyrics(store, theme, doc, key, plainAudienceLinesPerPage(height, lyricFontSizeForStep(key.fontStep, true)))
				})
			} else {
				renderPlainLyricsLines(theme, doc, key)
			}
			return
		}
		uikit.Col(pick(centered, float32(16), float32(24)), func() {
			if centered {
				ui.Box().Style(style.Height(func() style.Length {
					return style.Px(centeredLyricsSpacerHeight(scroll.Size().Get().Height, key.fontStep, key.audience, true))
				}), style.NoShrink(true))
			}
			for i, line := range doc.Lines {
				lyricLineView(store, theme, line, i, key.active, key, follow, scroll)
			}
			if centered {
				ui.Box().Style(style.Height(func() style.Length {
					return style.Px(centeredLyricsSpacerHeight(scroll.Size().Get().Height, key.fontStep, key.audience, false))
				}), style.NoShrink(true))
			}
		}).Style(style.Width(style.Fill), style.MaxWidth(760), style.MarginX(style.AutoMargin), style.Align(style.Center))
	})
	if audience && doc.Timing == model.LyricsTimingPlain {
		ui.DynamicOn(func() float32 { return scroll.Size().Get().Height }, func(height float32) {
			renderPlainLyricsPageControls(store, theme, doc, key, plainAudienceLinesPerPage(height, lyricFontSizeForStep(key.fontStep, true)))
		})
	}
	ui.Show(!audience, func() {
		cluster := ui.Row().Style(style.Position(style.Absolute), style.Right(12), style.Top(12), style.ZIndex(10), style.Align(style.Center), style.Gap(2), style.Padding(3), style.Radius(10), style.Background(theme.Surface.Alpha(0.88)), style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.7)), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.GroupFocusWithin(style.Opacity(1))).Label(tr(store, "a11y.lyricsControls"))
		cluster.Children(func() {
			ui.Show(doc.Timing != model.LyricsTimingPlain, func() {
				compactLyricsButton(theme, tr(store, "lyrics.followPlaying"), "⌾", false, func() { follow.enabled.Set(true); follow.nonce.Set(follow.nonce.Peek() + 1) })
			})
			LyricsPanelToolbar(store)
			lyricsBottomControls(store, theme)
		})
	})
}

func standardLyricsFontSize(step int) float32 { return 24 + float32(step)*4 }

func visibleRomanizedText(originalText string, romanizedText *string) *string {
	if romanizedText == nil {
		return nil
	}
	normalize := func(text string) string { return strings.ToLower(strings.Join(strings.Fields(text), " ")) }
	if normalize(originalText) == normalize(*romanizedText) || normalize(*romanizedText) == "" {
		return nil
	}
	return romanizedText
}

// effectiveRoman mirrors main's lyric-row precedence: the line's own
// romanization wins, then the generated overlay for the same index.
func effectiveRoman(line model.LyricLine, index int, key lyricsViewKey) *string {
	romanized := line.Roman
	if (romanized == nil || strings.TrimSpace(*romanized) == "") && key.generated != nil && index < len(key.generated.Lines) && key.generated.Lines[index] != "" {
		romanized = &key.generated.Lines[index]
	}
	return visibleRomanizedText(line.Text, romanized)
}

func lyricLineView(store *appstate.Store, theme uikit.Theme, line model.LyricLine, index, active int, key lyricsViewKey, follow lyricsFollowState, viewport ui.Element) {
	state := lyricStateFor(index, active)
	left := key.align == config.LyricsAlignmentLeft
	fontSize := pick(left, standardLyricsFontSize(key.fontStep), lyricFontSizeForStep(key.fontStep, key.audience))
	align := pick(left, style.Start, style.Center)
	blurring := key.blur && state != lyricLineActive && active >= 0
	blur := pick(blurring, float32(min(4, 1+int(math.Abs(float64(index-active))))), float32(0))
	lineView := uikit.Col(4, func() {
		ui.Show(line.Agent != nil, func() { LyricSingerBadge(theme, line.Agent) })
		lyricMainText(store, theme, line, state, key, fontSize, align, key.audience)
		roman := effectiveRoman(line, index, key)
		var wordRomans []*string
		if key.roman && roman != nil && len(line.Words) > 0 && align == style.Center {
			wordRomans = lyricengine.ResolveWordRomans(line.Words, *roman)
		}
		ui.Show(key.roman && roman != nil, func() {
			romanSize := pick(key.audience, fontSize*0.55, 19+float32(key.fontStep)*3)
			if wordRomans != nil {
				lyricWordRomanRow(store, theme, line, state, key, fontSize, romanSize, align, wordRomans, *roman)
			} else {
				ui.Text(*roman).Style(style.Width(style.Fill), style.TextAlign(align), style.FontSize(romanSize), style.FontWeight(style.Medium), style.TextColor(lyricStateColorFor(theme, state, key.audience).Alpha(0.65)))
			}
		})
		lyricBackgroundWords(theme, line, state, key, fontSize, align == style.Center, key.audience)
	}).Style(style.Width(style.Fill), style.MinWidth(0), style.Align(align), style.Blur(blur), style.Cursor(style.CursorPointer))
	if state == lyricLineActive && follow.enabled.Peek() {
		ui.Watch(func() [2]float32 { return [2]float32{viewport.Size().Get().Height, follow.scroll.MaxY()} }, func(size, _ [2]float32) {
			if size[0] <= 0 {
				return
			}
			lineBox, viewportBox := lineView.Bounds(), viewport.Bounds()
			if lineBox.H <= 0 || viewportBox.H <= 0 {
				return
			}
			delta := lineBox.Y + lineBox.H/2 - (viewportBox.Y + viewportBox.H*lyricsOpticalCenterRatio)
			if math.Abs(float64(delta)) > 0.5 {
				follow.scroll.ScrollTo(0, follow.scroll.Y()+delta, ui.Smooth)
			}
		})
	}
	lineView.OnClick(func() { seekTo(store, line.TimeMS) })
}

func lyricWordBaseColor(theme uikit.Theme, state lyricLineVisualState, audience bool) style.Color {
	color := lyricStateColorFor(theme, state, audience)
	if state == lyricLineActive && !audience {
		return color.Alpha(0)
	}
	return color
}

func lyricMainText(store *appstate.Store, theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize float32, align style.Alignment, audience bool) {
	weight := pick(len(line.Words) == 0, style.Semibold, style.Medium)
	if len(line.Words) > 0 {
		color := lyricWordBaseColor(theme, state, audience)
		spans := ui.Spans([]ui.Span{{Text: karaokeWordsDisplayText(line.Words), Style: style.Of(style.TextColor(color), style.FontSize(fontSize), style.FontWeight(style.Medium))}}).Style(style.Width(style.Fill), style.TextAlign(align), style.FontSize(fontSize), style.FontWeight(weight))
		if state == lyricLineActive && !audience {
			spans.DrawOver(func(p *ui.Painter, r ui.Rect) {
				position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
				paintKaraokeWordSweep(p, r, theme, line.Words, position, fontSize, align)
			})
			ui.Effect(func() { store.PlaybackPositionMS.Get(); store.LyricsOffsetMs.Get(); spans.Repaint() })
		}
		return
	}
	if strings.TrimSpace(line.Text) != "" {
		ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(align), style.FontSize(fontSize), style.FontWeight(weight), style.TextColor(lyricStateColorFor(theme, state, audience)))
	}
}

// lyricWordRomanRow renders each word's romanization centered beneath the
// word, the way main stacks them in centered lyrics. The sweep geometry of the
// word row above supplies the x centers: both rows fill the same column, so
// their widths match. shortcut: when the word row wraps to multiple visual
// lines the romans fall back to a single centered line, matching the left
// aligned layout; upgrade if word-timed lines ever wrap in practice.
func lyricWordRomanRow(store *appstate.Store, theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize, romanSize float32, align style.Alignment, wordRomans []*string, lineRoman string) {
	row := ui.Box().Style(style.Width(style.Fill), style.Height(romanSize*1.3))
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		paintWordRomans(p, r, store, theme, line, state, key, fontSize, romanSize, align, wordRomans, lineRoman)
	})
	if state == lyricLineActive && !key.audience {
		ui.Effect(func() { store.PlaybackPositionMS.Get(); store.LyricsOffsetMs.Get(); row.Repaint() })
	}
}

func romanBaseAlpha(state lyricLineVisualState) float32 {
	return pick(state == lyricLineActive, float32(0.5), float32(0.3))
}

func paintCenteredRomanLine(p *ui.Painter, r ui.Rect, text string, romanSize float32, color style.Color) {
	shaped := p.ShapeText(text, style.Of(style.FontSize(romanSize), style.FontWeight(style.Medium)), r.W)
	if shaped == nil || len(shaped.Lines) == 0 {
		return
	}
	p.Text(shaped, r.X+(r.W-shaped.Lines[0].Width)/2, r.Y, color)
}

func paintWordRomans(p *ui.Painter, r ui.Rect, store *appstate.Store, theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize, romanSize float32, align style.Alignment, wordRomans []*string, lineRoman string) {
	color := lyricStateColorFor(theme, state, key.audience)
	entry := cachedKaraokeSweepEntry(p, r.W, line.Words, fontSize, align)
	if entry == nil || entry.lineCount != 1 {
		paintCenteredRomanLine(p, r, lineRoman, romanSize, color.Alpha(0.65))
		return
	}
	active := state == lyricLineActive && !key.audience
	position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
	fade := romanSize * 1.22 * 0.5
	for rangeIndex, wordRange := range entry.ranges {
		wordIndex := wordRange.wordIndex
		if wordIndex >= len(wordRomans) || wordRomans[wordIndex] == nil || *wordRomans[wordIndex] == "" {
			continue
		}
		geometry := entry.geometry[rangeIndex]
		if !geometry.ok {
			continue
		}
		text := *wordRomans[wordIndex]
		shaped := p.ShapeText(text, style.Of(style.FontSize(romanSize), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*romanSize)), r.W)
		if shaped == nil || len(shaped.Lines) == 0 {
			continue
		}
		width := shaped.Lines[0].Width
		center := (geometry.start + geometry.end) / 2
		x := max(0, min(center-width/2, r.W-width))
		base := color.Alpha(romanBaseAlpha(state))
		if !active {
			p.Text(shaped, r.X+x, r.Y, base)
			continue
		}
		progress := float32(wordProgress(wordRange.word, position))
		p.TextColored(shaped, r.X+x, r.Y, color.Alpha(romanBaseAlpha(state)*0.8), func(runeIndex int) (style.Color, bool) {
			gx := x
			for _, glyph := range shaped.Lines[0].Glyphs {
				if glyph.Cluster == runeIndex {
					gx = x + glyph.X + glyph.Advance/2
					break
				}
			}
			alpha := karaokeSweepAlpha(gx, x, width, fade, progress)
			return color.Alpha(alpha * romanBaseAlpha(state)), true
		})
	}
}

func lyricBackgroundWords(theme uikit.Theme, line model.LyricLine, state lyricLineVisualState, key lyricsViewKey, fontSize float32, centered bool, audience bool) {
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
	ui.Text(strings.Join(parts, " ")).Style(
		style.Width(style.Fill), style.TextAlign(pick(centered, style.Center, style.Start)), style.FontSize(pick(centered, max(10, fontSize*0.7), 13+float32(key.fontStep)*2)),
		style.FontWeight(style.Medium), style.TextColor(pick(centered, lyricStateColorFor(theme, lyricLineActive, audience).Alpha(0.4), theme.TextDim)),
	)
}

type karaokeWordRange struct {
	start, end int
	word       model.LyricWord
	wordIndex  int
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
		ranges = append(ranges, karaokeWordRange{start: start, end: at, word: word, wordIndex: i})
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
	centered := align == style.Center
	return style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LetterSpacing(float32(pick(centered, -0.02, -0.025))*fontSize), style.When(centered, style.LineHeight(1.22)))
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
	word    int16
}

type karaokeSweepPaint func(*ui.Painter, float32, float32, style.Color, func(int) (style.Color, bool))

type karaokeSweepEntry struct {
	paint     karaokeSweepPaint
	text      string
	ranges    []karaokeWordRange
	geometry  []karaokeWordGeometry
	glyphs    []karaokeSweepGlyph
	runeCount int
	lineCount int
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
	glyphs := make([]karaokeSweepGlyph, 0)
	maxCluster := -1
	for _, line := range shaped.Lines {
		for _, glyph := range line.Glyphs {
			maxCluster = max(maxCluster, glyph.Cluster)
			wordIndex := karaokeWordRangeAt(ranges, glyph.Cluster)
			if wordIndex < 0 || wordIndex > math.MaxInt16 || glyph.Cluster < 0 {
				continue
			}
			x0, x1 := glyph.X, glyph.X+glyph.Advance
			g := &geometry[wordIndex]
			if !g.ok {
				g.start, g.end, g.ok = x0, x1, true
			} else {
				g.start, g.end = min(g.start, x0), max(g.end, x1)
			}
			glyphs = append(glyphs, karaokeSweepGlyph{cluster: glyph.Cluster, center: glyph.X + glyph.Advance/2, word: int16(wordIndex)})
		}
	}
	runeCount := maxCluster + 1
	entry := &karaokeSweepEntry{text: text, ranges: ranges, geometry: geometry, glyphs: glyphs, runeCount: runeCount, lineCount: len(shaped.Lines)}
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
		delete(karaokeSweepCache.items, karaokeSweepCache.order[0])
		karaokeSweepCache.order = slices.Delete(karaokeSweepCache.order, 0, 1)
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
		wordIndex := int(glyph.word)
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

func plainPageCount(lineCount, linesPerPage int) int {
	if lineCount == 0 {
		return 1
	}
	linesPerPage = max(1, linesPerPage)
	return (lineCount + linesPerPage - 1) / linesPerPage
}

func plainVisibleIndices(lineCount, page, linesPerPage int) []int {
	pages := plainPageCount(lineCount, linesPerPage)
	page = max(0, min(page, pages-1))
	linesPerPage = max(1, linesPerPage)
	start, end := page*linesPerPage, min(lineCount, (page+1)*linesPerPage)
	indices := make([]int, 0, end-start)
	for i := start; i < end; i++ {
		indices = append(indices, i)
	}
	return indices
}

func plainAudienceLinesPerPage(viewportHeight, fontSize float32) int {
	// shortcut: line height is estimated without wrapping; upgrade when MyGo exposes text measurement.
	available := max(float32(1), viewportHeight-112)
	lineHeight := max(float32(1), fontSize*1.08)
	if available <= lineHeight {
		return 1
	}
	return max(1, int((available+40)/(lineHeight+40)))
}

func setPlainTextPage(store *appstate.Store, doc *model.LyricsDocument, page, linesPerPage int) {
	lineCount := 0
	if doc != nil {
		lineCount = len(doc.Lines)
	}
	pages := plainPageCount(lineCount, linesPerPage)
	store.PlainTextPage.Set(model.PlainTextPageState{PageIndex: max(0, min(page, pages-1)), PageCount: pages})
}

func renderPlainLyricsLines(theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	fontSize := standardLyricsFontSize(key.fontStep) * 0.72
	uikit.Col(14, func() {
		for _, line := range doc.Lines {
			ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(theme.Text))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyrics(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, linesPerPage int) {
	page := min(max(key.page, 0), plainPageCount(len(doc.Lines), linesPerPage)-1)
	fontSize := lyricFontSizeForStep(key.fontStep, true)
	uikit.Col(40, func() {
		for _, index := range plainVisibleIndices(len(doc.Lines), page, linesPerPage) {
			line := doc.Lines[index]
			ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff")))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyricsPageControls(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, linesPerPage int) {
	page := min(max(key.page, 0), plainPageCount(len(doc.Lines), linesPerPage)-1)
	pages := plainPageCount(len(doc.Lines), linesPerPage)
	overlay := ui.Box().Style(style.Position(style.Absolute), style.Right(16), style.Top(0), style.Width(48), style.Height(style.Fill), style.Justify(style.Center), style.ZIndex(10))
	overlay.Children(func() {
		uikit.Col(12, func() {
			uikit.Button(theme, "⌃", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page <= 0, AriaLabel: tr(store, "lyrics.previousPage"), Tooltip: tr(store, "lyrics.previousPage"), OnClick: func() { setPlainTextPage(store, doc, page-1, linesPerPage) }})
			uikit.Button(theme, "⌄", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page >= pages-1, AriaLabel: tr(store, "lyrics.nextPage"), Tooltip: tr(store, "lyrics.nextPage"), OnClick: func() { setPlainTextPage(store, doc, page+1, linesPerPage) }})
		})
	})
}

func compactLyricsButton(theme uikit.Theme, label, text string, active bool, onClick func()) ui.Element {
	return uikit.Button(theme, text, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: label, Tooltip: label, OnClick: onClick}).Selected(active).Style(style.MinWidth(28), style.Width(28), style.Height(28), style.Padding(0), style.Radius(7))
}

// LyricsPanelToolbar exposes the floating lyrics presentation controls.
func LyricsPanelToolbar(store *appstate.Store) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Gap(2)).Label(tr(store, "a11y.lyricsControls"))
	row.Children(func() {
		compactLyricsButton(theme, tr(store, "lyrics.romanizeTooltip"), "Aa", store.LyricsRomanization.Peek(), store.ToggleLyricsRomanization)
		compactLyricsButton(theme, tr(store, "lyrics.editTooltip"), "✎", false, func() { openLyricsEditor(store) })
		compactLyricsButton(theme, tr(store, "lyrics.switchToCentered"), "≡", store.LyricsAlign.Peek() == config.LyricsAlignmentLeft, store.ToggleLyricsAlignment)
	})
	return row
}

func openLyricsEditor(store *appstate.Store) {
	songID, text := playbackSongID(store), ""
	if doc := store.Lyrics.Peek(); doc != nil {
		text = doc.RawLRC
		if songID == "" {
			songID = doc.SongID
		}
	}
	if songID != "" {
		lyricsEditDialog.Set(&lyricsEditRequest{songID: songID, text: text})
	}
}

func lyricsPillButton(theme uikit.Theme, label string, aria string, onClick func()) ui.Element {
	return uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: aria, Tooltip: aria, OnClick: onClick}).Style(style.MinWidth(26), style.Width(26), style.Height(26), style.Padding(0), style.Radius(7))
}

func lyricsBottomControls(store *appstate.Store, theme uikit.Theme) ui.Element {
	outer := ui.Row().Style(style.Align(style.Center), style.Gap(1)).Label(tr(store, "a11y.lyricsTimingSize"))
	outer.Children(func() {
		lyricsPillButton(theme, "−", tr(store, "lyrics.offsetDecrease"), func() { adjustLyricsOffset(store, -500) })
		ui.Text(func() string { return fmt.Sprintf("%+.1fs", float64(store.LyricsOffsetMs.Get())/1000) }).Style(style.MinWidth(40), style.TextAlign(style.Center), style.FontSize(12), style.TextColor(func() style.Color { return pick(store.LyricsOffsetMs.Get() == 0, theme.TextDim, theme.ControlPrimary) }))
		lyricsPillButton(theme, "+", tr(store, "lyrics.offsetIncrease"), func() { adjustLyricsOffset(store, 500) })
		lyricsPillButton(theme, "↺", tr(store, "lyrics.offsetReset"), func() { setLyricsOffset(store, 0) })
		lyricsPillButton(theme, "A-", tr(store, "lyrics.fontSizeDecrease"), func() { adjustLyricsFontStep(store, -1) })
		ui.Text(func() string { return [5]string{"XS", "S", "M", "L", "XL"}[lyricsFontStep(store)+2] }).Style(style.MinWidth(32), style.TextAlign(style.Center), style.FontSize(12), style.TextColor(func() style.Color { return pick(lyricsFontStep(store) == 0, theme.TextDim, theme.ControlPrimary) }))
		lyricsPillButton(theme, "A+", tr(store, "lyrics.fontSizeIncrease"), func() { adjustLyricsFontStep(store, 1) })
		lyricsPillButton(theme, "↺", tr(store, "lyrics.fontSizeReset"), func() { setLyricsFontStep(store, 0) })
	})
	return outer
}

func adjustLyricsFontStep(store *appstate.Store, delta int) {
	setLyricsFontStep(store, lyricsFontStep(store)+delta)
}

func setLyricsFontStep(store *appstate.Store, step int) {
	setLyricsFontSize(store, float32(32+4*max(-2, min(2, step))))
}

func setLyricsFontSize(store *appstate.Store, size float32) {
	size = float32(math.Round(math.Max(24, math.Min(40, float64(size)))/4) * 4)
	store.LyricsFontSize.Set(size)
	step := int8((size - 32) / 4)
	saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsFontStep = &step })
}

func adjustLyricsOffset(store *appstate.Store, delta int64) {
	setLyricsOffset(store, store.LyricsOffsetMs.Peek()+delta)
}

func setLyricsOffset(store *appstate.Store, offset int64) {
	store.LyricsOffsetMs.Set(offset)
	songID := playbackSongID(store)
	if songID == "" {
		if doc := store.Lyrics.Peek(); doc != nil {
			songID = doc.SongID
		}
	}
	if songID == "" || store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Save lyrics timing", func(ctx context.Context) error { return store.Services.Lyrics.SetOffset(ctx, songID, offset) })
}
