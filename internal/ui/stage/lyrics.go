package stage

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strings"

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
	active := -1
	for i, line := range lines {
		if int64(line.TimeMS) <= positionMS {
			active = i
			continue
		}
		break
	}
	return active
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

// LyricSingerBadge labels a line owned by a duet singer or group.
func LyricSingerBadge(theme uikit.Theme, agent *model.LyricAgent) ui.Element {
	label := "Singer"
	variant := uikit.BadgeNeutral
	if agent != nil {
		if agent.Label != nil && strings.TrimSpace(*agent.Label) != "" {
			label = *agent.Label
		} else {
			switch agent.Slot {
			case model.LyricAgentSinger1:
				label = "Singer 1"
				variant = uikit.BadgeAccent
			case model.LyricAgentSinger2:
				label = "Singer 2"
				variant = uikit.BadgeSuccess
			case model.LyricAgentGroup:
				label = "Group"
				variant = uikit.BadgeWarning
			}
		}
	}
	return uikit.Badge(theme, label, variant)
}

type lyricsViewKey struct {
	doc     *model.LyricsDocument
	loading bool
	active  int
	align   config.LyricsAlignment
	roman   bool
	blur    bool
	font    int
	page    int
}

func currentLyricsKey(store *uistate.AppStore) lyricsViewKey {
	doc := store.Lyrics.Get()
	active := -1
	page := 0
	if doc != nil {
		active = activeLyricLineIndex(doc.Lines, effectiveLyricsPosition(store.Playback.Get(), store.LyricsOffsetMs.Get()))
		page = store.PlainTextPage.Get().PageIndex
	}
	return lyricsViewKey{
		doc:     doc,
		loading: store.LyricsLoading.Get(),
		active:  active,
		align:   store.LyricsAlign.Get(),
		roman:   store.LyricsRomanization.Get(),
		blur:    store.LyricsBlur.Get(),
		font:    int(store.LyricsFontSize.Get() * 10),
		page:    page,
	}
}

// LyricsPanel is the scrolling karaoke lyrics surface.
func LyricsPanel(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1)).Label("Lyrics panel")
	root.Children(func() {
		LyricsPanelToolbar(store)
		scroll := ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.Padding(18, 28, 28, 28))
		scroll.Children(func() {
			ui.DynamicOn(func() lyricsViewKey { return currentLyricsKey(store) }, func(key lyricsViewKey) {
				renderLyricsContent(store, theme, key)
			})
		})
	})
	return root
}

func renderLyricsContent(store *uistate.AppStore, theme uikit.Theme, key lyricsViewKey) {
	if key.loading {
		row := ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center), style.Gap(10), style.PaddingTop(80))
		row.Children(func() {
			uikit.Spinner(theme)
			ui.Text("Loading lyrics…").Style(style.FontSize(theme.Type.BodyLarge), style.TextColor(theme.TextMuted))
		})
		return
	}
	doc := store.Lyrics.Peek()
	if doc == nil || len(doc.Lines) == 0 {
		if song := store.CurrentSong.Peek(); song != nil && song.Instrumental {
			uikit.EmptyState(theme, uikit.IconMusic, "Instrumental", "This song is marked as instrumental.")
		} else {
			uikit.EmptyState(theme, uikit.IconLyrics, "No lyrics", "Add lyrics manually or fetch them online.")
		}
		return
	}
	if doc.Timing == model.LyricsTimingPlain {
		renderPlainLyrics(store, theme, doc, key)
		return
	}
	translations := translationLines(doc.RawLRC)
	column := ui.Column().Style(style.Width(style.Fill), style.Gap(keyFontSize(store)*0.7))
	column.Children(func() {
		for i, line := range doc.Lines {
			translation := ""
			if i < len(translations) {
				translation = translations[i]
			}
			lyricLineView(store, theme, line, i, key.active, translation, key)
		}
	})
}

func keyFontSize(store *uistate.AppStore) float32 {
	return store.LyricsFontSize.Peek()
}

func lyricLineView(store *uistate.AppStore, theme uikit.Theme, line model.LyricLine, index, active int, translation string, key lyricsViewKey) {
	state := lyricStateFor(index, active, false)
	fontSize := keyFontSize(store)
	left := key.align == config.LyricsAlignmentLeft
	align := style.Center
	textAlign := style.Center
	if left {
		align = style.Start
		textAlign = style.Start
	}
	opacity := float32(1)
	blur := float32(0)
	if state != lyricLineActive {
		opacity = 0.62
		if key.blur {
			opacity = 0.38
			blur = 1.6
		}
	}
	row := ui.Column().Style(
		style.Width(style.Fill), style.Align(align), style.Gap(4), style.Padding(5, 8),
		style.Opacity(opacity), style.Blur(blur), style.Radius(theme.Radius.MD),
	)
	if state == lyricLineActive {
		animation := ui.Smooth
		row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &animation})
	}
	row.OnClick(func() { store.Seek(line.TimeMS) })
	row.Children(func() {
		if line.Agent != nil {
			LyricSingerBadge(theme, line.Agent)
		}
		if len(line.Words) > 0 {
			if state == lyricLineActive {
				ui.Spans(func() []ui.Span {
					position := effectiveLyricsPosition(store.Playback.Get(), store.LyricsOffsetMs.Get())
					return karaokeWordSpans(theme, line.Words, position, fontSize, true)
				}).Style(style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(fontSize), style.FontWeight(style.Semibold))
			} else {
				ui.Spans(karaokeWordSpansStatic(theme, line.Words, state, fontSize)).Style(style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(fontSize), style.FontWeight(style.Semibold))
			}
		} else if strings.TrimSpace(line.Text) != "" {
			color := theme.Karaoke.Upcoming
			if state == lyricLineActive {
				color = theme.Karaoke.Active
			} else if state == lyricLinePast {
				color = theme.Karaoke.Swept.Alpha(0.74)
			}
			ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(fontSize), style.FontWeight(style.Semibold), style.TextColor(color))
		}
		if len(line.BgWords) > 0 {
			bgSize := fontSize * 0.58
			if state == lyricLineActive {
				ui.Spans(func() []ui.Span {
					position := effectiveLyricsPosition(store.Playback.Get(), store.LyricsOffsetMs.Get())
					return karaokeWordSpans(theme, line.BgWords, position, bgSize, false)
				}).Style(style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(bgSize))
			} else {
				ui.Spans(karaokeWordSpansStatic(theme, line.BgWords, state, bgSize)).Style(style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(bgSize))
			}
		}
		if key.roman && line.Roman != nil && strings.TrimSpace(*line.Roman) != "" {
			ui.Text(*line.Roman).Style(
				style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(fontSize*0.52),
				style.FontWeight(style.Medium), style.TextColor(theme.TextMuted),
			)
		}
		if translation != "" {
			ui.Text(translation).Style(
				style.Width(style.Fill), style.TextAlign(textAlign), style.FontSize(fontSize*0.54),
				style.TextColor(theme.Info), style.Italic(true),
			)
		}
	})
}

func karaokeWordSpans(theme uikit.Theme, words []model.LyricWord, positionMS int64, fontSize float32, main bool) []ui.Span {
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
		progress := wordProgress(word, positionMS)
		color := mixColor(theme.Karaoke.Upcoming, theme.Karaoke.Swept, progress)
		if progress > 0 && progress < 1 {
			color = mixColor(color, theme.Karaoke.Active, 0.25)
		}
		if !main {
			color = color.Alpha(0.78)
		}
		spans = append(spans, ui.Span{Text: text, Style: style.Of(style.TextColor(color), style.FontSize(fontSize), style.FontWeight(style.Semibold))})
	}
	return spans
}

func karaokeWordSpansStatic(theme uikit.Theme, words []model.LyricWord, state lyricLineVisualState, fontSize float32) []ui.Span {
	spans := make([]ui.Span, 0, len(words))
	color := theme.Karaoke.Upcoming
	if state == lyricLinePast {
		color = theme.Karaoke.Swept.Alpha(0.72)
	}
	for i, word := range words {
		text := displayWordText(word.Text)
		if text == "" {
			continue
		}
		if i+1 < len(words) {
			next := words[i+1].Text
			text += wordTokenGap(word.Text, &next)
		}
		spans = append(spans, ui.Span{Text: text, Style: style.Of(style.TextColor(color), style.FontSize(fontSize), style.FontWeight(style.Semibold))})
	}
	return spans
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
		active = activeLyricLineIndex(doc.Lines, effectiveLyricsPosition(store.Playback.Peek(), store.LyricsOffsetMs.Peek()))
	}
	store.PlainTextPage.Set(model.PlainTextPageState{PageIndex: page, PageCount: pages, PageStartIndices: starts, VisibleLines: visible, ActiveLineIndex: active})
}

func renderPlainLyrics(store *uistate.AppStore, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	page := min(max(key.page, 0), plainPageCount(len(doc.Lines))-1)
	indices := plainVisibleIndices(len(doc.Lines), page)
	fontSize := keyFontSize(store) * 0.72
	column := ui.Column().Style(style.Width(style.Fill), style.Gap(14))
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

// translationLines extracts x-translation spans from TTML in document order.
// LyricsDocument intentionally stores canonical text only; this keeps the UI
// dual-language capable without changing the shared model.
func translationLines(raw string) []string {
	if !strings.Contains(raw, "x-translation") {
		return nil
	}
	decoder := xml.NewDecoder(strings.NewReader(raw))
	var out []string
	var current strings.Builder
	inP, inTranslation, hasMainText := false, false, false
	flush := func() {
		if !hasMainText {
			current.Reset()
			return
		}
		out = append(out, strings.TrimSpace(current.String()))
		current.Reset()
	}
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil
		}
		switch node := tok.(type) {
		case xml.StartElement:
			switch node.Name.Local {
			case "p":
				inP = true
				hasMainText = false
				current.Reset()
			case "span":
				for _, attr := range node.Attr {
					if attr.Name.Local == "role" && attr.Value == "x-translation" {
						inTranslation = true
					}
				}
			}
		case xml.CharData:
			if !inP {
				continue
			}
			text := string(node)
			if inTranslation {
				current.WriteString(text)
			} else if strings.TrimSpace(text) != "" {
				hasMainText = true
			}
		case xml.EndElement:
			switch node.Name.Local {
			case "p":
				flush()
				inP = false
				inTranslation = false
			case "span":
				inTranslation = false
			}
		}
	}
	return out
}

// LyricsPanelToolbar exposes the stage's lyrics presentation and timing controls.
func LyricsPanelToolbar(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	bar := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Padding(8, 10), style.Background(theme.Glass), style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border), style.NoShrink(true))
	bar.Children(func() {
		uikit.Button(theme, func() string {
			if store.LyricsAlign.Get() == config.LyricsAlignmentLeft {
				return "Align: left"
			}
			return "Align: center"
		}, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			next := config.LyricsAlignmentCenter
			if store.LyricsAlign.Peek() == config.LyricsAlignmentCenter {
				next = config.LyricsAlignmentLeft
			}
			store.LyricsAlign.Set(next)
			saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsAlignment = &next })
		}})
		uikit.Button(theme, "A−", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Decrease lyrics font size", OnClick: func() { adjustLyricsFont(store, -4) }})
		uikit.Button(theme, "A+", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Increase lyrics font size", OnClick: func() { adjustLyricsFont(store, 4) }})
		uikit.Button(theme, "Reset font", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { setLyricsFontSize(store, 32) }})
		uikit.Button(theme, "−50ms", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Lyrics earlier by 50 milliseconds", OnClick: func() { adjustLyricsOffset(store, -50) }})
		uikit.Button(theme, func() string { return fmt.Sprintf("%+dms", store.LyricsOffsetMs.Get()) }, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: "Current lyrics timing offset"})
		uikit.Button(theme, "+50ms", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, AriaLabel: "Lyrics later by 50 milliseconds", OnClick: func() { adjustLyricsOffset(store, 50) }})
		uikit.Button(theme, "Reset timing", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() { setLyricsOffset(store, 0) }})
		ui.Spacer()
		uikit.Button(theme, func() string {
			if store.LyricsRomanization.Get() {
				return "Romanization on"
			}
			return "Romanization off"
		}, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			next := !store.LyricsRomanization.Peek()
			store.LyricsRomanization.Set(next)
			saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsRomanizationEnabled = &next })
		}})
		uikit.Button(theme, func() string {
			if store.LyricsBlur.Get() {
				return "Focus active"
			}
			return "Dim inactive"
		}, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, Tooltip: "Toggle dimmed inactive lyric lines", OnClick: func() {
			next := !store.LyricsBlur.Peek()
			store.LyricsBlur.Set(next)
			saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsBlurInactive = &next })
		}})
		uikit.Button(theme, "Edit lyrics", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconEdit, OnClick: func() {
			songID := ""
			if id := store.Playback.Peek().SongID; id != nil {
				songID = *id
			}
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
		}})
		uikit.Button(theme, "Refetch", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Icon: uikit.IconRefresh, OnClick: func() { refetchLyrics(store) }})
	})
	return bar
}

func adjustLyricsFont(store *uistate.AppStore, delta float32) {
	setLyricsFontSize(store, store.LyricsFontSize.Peek()+delta)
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
	songID := ""
	if id := store.Playback.Peek().SongID; id != nil {
		songID = *id
	}
	if songID == "" {
		if doc := store.Lyrics.Peek(); doc != nil {
			songID = doc.SongID
		}
	}
	if songID == "" || store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Save lyrics timing", func(ctx context.Context) error {
		return store.Services.Lyrics.SetOffset(ctx, songID, offset)
	})
}

type lyricsFetchOutcome struct {
	document *model.LyricsDocument
	err      error
}

func refetchLyrics(store *uistate.AppStore) {
	if store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	songID := ""
	if id := store.Playback.Peek().SongID; id != nil {
		songID = *id
	}
	if songID == "" {
		if doc := store.Lyrics.Peek(); doc != nil {
			songID = doc.SongID
		}
	}
	if songID == "" {
		return
	}
	store.LyricsLoading.Set(true)
	store.RunValue("Fetch online lyrics", func(ctx context.Context) (any, error) {
		result, err := store.Services.Lyrics.FetchOnline(ctx, songID)
		if err != nil {
			return lyricsFetchOutcome{err: err}, nil
		}
		doc := result.Document
		return lyricsFetchOutcome{document: &doc}, nil
	}, func(value any) {
		outcome := value.(lyricsFetchOutcome)
		store.LyricsLoading.Set(false)
		if outcome.err != nil {
			store.ReportError("Fetch online lyrics", outcome.err)
			return
		}
		store.Lyrics.Set(outcome.document)
		if outcome.document != nil {
			store.LyricsOffsetMs.Set(outcome.document.OffsetMS)
		}
	})
}
