package stage

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func wordProgress(word model.LyricWord, positionMS int64) float64 {
	start, end := int64(word.TimeMS), int64(word.EndMS)
	if end <= start {
		return pick(positionMS >= start, float64(1), float64(0))
	}
	return clamp01(float64(positionMS-start) / float64(end-start))
}

func displayWordText(text string) string { return strings.TrimSpace(text) }

type lyricLineVisualState int

const (
	lyricLineFuture lyricLineVisualState = iota
	lyricLineActive
	lyricLinePast
)

// audienceTheme colours the audience window, which is dark in every theme.
var audienceTheme = uikit.DarkTheme()

func lyricStateColorFor(theme uikit.Theme, state lyricLineVisualState, audience bool) style.Color {
	if audience {
		return []style.Color{style.Hex("#7c7c80"), style.Hex("#ffffff"), style.Hex("#6e6e73")}[state]
	}
	return []style.Color{theme.LyricsFuture, theme.LyricsActive, theme.LyricsPast}[state]
}

// lyricVoice is how a line shows who sings it. Only a duet tells its two
// singers apart: by color, and by side when the lyrics are left-aligned.
type lyricVoice struct {
	color    style.Color
	trailing bool
}

func lyricVoiceOf(theme uikit.Theme, agent *model.LyricAgent, duet, audience bool) lyricVoice {
	if !duet || agent == nil {
		return lyricVoice{}
	}
	if audience {
		theme = audienceTheme
	}
	switch agent.Slot {
	case model.LyricAgentSinger1:
		return lyricVoice{color: theme.LyricsSinger1}
	case model.LyricAgentSinger2:
		return lyricVoice{color: theme.LyricsSinger2, trailing: true}
	}
	return lyricVoice{}
}

func (v lyricVoice) stateColor(theme uikit.Theme, state lyricLineVisualState, audience bool) style.Color {
	if !v.color.IsSet() {
		return lyricStateColorFor(theme, state, audience)
	}
	return v.color.Alpha([]float32{0.75, 1, 0.7}[state])
}

func (v lyricVoice) textAlign(alignment config.LyricsAlignment, audience bool) style.Alignment {
	align := lyricTextAlign(alignment, audience)
	return pick(v.trailing && align == style.Start, style.End, align)
}

// LyricSingerBadge names who sings from this line on.
func LyricSingerBadge(store *appstate.Store, agent *model.LyricAgent, color style.Color) ui.Element {
	key := "lyrics.singer"
	switch agent.Slot {
	case model.LyricAgentSinger1:
		key = "lyrics.singer1"
	case model.LyricAgentSinger2:
		key = "lyrics.singer2"
	case model.LyricAgentGroup:
		key = "lyrics.both"
	}
	label := tr(store, key)
	if agent.Label != nil && strings.TrimSpace(*agent.Label) != "" {
		label = *agent.Label
	}
	badge := ui.Row().Style(style.Width(style.Auto), style.Padding(1, 6), style.Radius(themeFor(store).Radius.Pill), style.BorderWidth(1), style.BorderColor(color), style.NoShrink(true))
	badge.Children(func() {
		ui.Text(label).Style(style.FontSize(10.5), style.FontWeight(style.Semibold), style.LineHeight(1), style.TextColor(color))
	})
	return badge
}

type lyricsViewKey struct {
	doc       *model.LyricsDocument
	loading   bool
	songID    string
	roman     bool
	generated *appstate.RomanizationResult
	blur      bool
	fontStep  int
	page      int
	style     config.LyricsStyle
	audience  bool
}

func lyricsFontStep(store *appstate.Store) int {
	return max(-2, min(2, int(math.Round(float64(store.LyricsFontSize.Peek()-32)/4))))
}

func snapshotSongID(snapshot model.PlaybackSnapshot) string { return stringOr(snapshot.SongID, "") }

func playbackSongID(store *appstate.Store) string { return snapshotSongID(store.Playback.Peek()) }

func displayedLyricsSongID(store *appstate.Store) string {
	songID := snapshotSongID(store.Playback.Get())
	if songID == "" {
		if song := store.CurrentSong.Get(); song != nil {
			songID = song.Hash
		}
	}
	return songID
}

func currentLyricsKey(store *appstate.Store) lyricsViewKey {
	doc := store.Lyrics.Get()
	songID := displayedLyricsSongID(store)
	page := 0
	if doc != nil && doc.Timing == model.LyricsTimingPlain {
		page = store.PlainTextPage.Get().PageIndex
	}
	_ = store.LyricsFontSize.Get()
	return lyricsViewKey{doc: doc, loading: store.LyricsLoading.Get(), songID: songID, roman: store.LyricsRomanization.Get(), generated: store.RomanizedLines.Get(), blur: store.LyricsBlur.Get(), fontStep: lyricsFontStep(store), page: page}
}

func lyricsPanelKey(store *appstate.Store, audience bool) lyricsViewKey {
	key := currentLyricsKey(store)
	key.audience, key.style = audience, store.DisplayedLyricsStyle(audience)
	return key
}

// lyricsSceneKey is what the lyrics panel shows, apart from where in it
// playback is: a change of it fades the panel over.
type lyricsSceneKey struct {
	songID string
	doc    *model.LyricsDocument
	phase  int
	style  config.LyricsStyle
}

func lyricsSceneOf(key lyricsViewKey) lyricsSceneKey {
	scene := lyricsSceneKey{songID: key.songID}
	switch {
	case key.songID == "":
	case key.loading:
		scene.phase = lyricsSceneLoading
	case key.doc == nil || len(key.doc.Lines) == 0:
		scene.phase = lyricsSceneEmpty
	default:
		scene.phase, scene.doc, scene.style = lyricsSceneLines, key.doc, key.style
	}
	return scene
}

// lyricsSceneFade lets the old lyrics go before the new ones come: two
// songs' lines crossfading in the same place read as a smudge.
var lyricsSceneFade = &ui.Transition{Animation: ui.Animation{Duration: 280 * time.Millisecond, Ease: ui.EaseOut}, ExitDuration: 140 * time.Millisecond, ExitEase: ui.EaseIn, AfterExits: true}

// lyricsLoadingFade holds the loading message back, so lyrics that load
// at once go straight from the last scene to the lines.
var lyricsLoadingFade = &ui.Transition{Animation: ui.Animation{Duration: 280 * time.Millisecond, Ease: ui.EaseOut, Delay: 600 * time.Millisecond}, ExitDuration: 140 * time.Millisecond, ExitEase: ui.EaseIn, ExitDelay: -1, AfterExits: true}

const (
	lyricsSceneNoSong = iota
	lyricsSceneLoading
	lyricsSceneEmpty
	lyricsSceneLines
)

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
	ui.Watch(func() string { return displayedLyricsSongID(store) }, func(songID, previous string) {
		if previous != "" && songID != previous {
			follow.enabled.Set(true)
			follow.nonce.Set(follow.nonce.Peek() + 1)
			follow.scroll.ScrollTo(0, 0)
		}
	})
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Position(style.Relative), style.Overflow(style.Clip)).Label(tr(store, "a11y.lyricsPanel")).Group()
	root.Children(func() {
		// The outer key changes with the song and what the panel shows of it,
		// and fades one into the next; the inner one rebuilds only on structural changes.
		ui.DynamicOn(func() lyricsSceneKey { return lyricsSceneOf(lyricsPanelKey(store, audience)) }, func(scene lyricsSceneKey) {
			fade := pick(scene.phase == lyricsSceneLoading, lyricsLoadingFade, lyricsSceneFade)
			fillViewport(ui.Box()).Style(ui.Animate(fade), style.Enter(style.Opacity(0), style.Y(8)), style.Exit(style.Opacity(0))).Children(func() {
				ui.DynamicOn(func() lyricsViewKey { return lyricsPanelKey(store, audience) }, func(key lyricsViewKey) {
					switch {
					case key.songID == "":
						lyricsStatusMessage(theme, tr(store, "lyrics.selectSong"), theme.TextDimmer)
					case key.loading:
						lyricsStatusMessage(theme, tr(store, "lyrics.loadingLyrics"), theme.TextDim)
					case key.doc == nil || len(key.doc.Lines) == 0:
						lyricsEmptyState(store, theme, key.songID)
					default:
						renderLyricsSurface(store, theme, root, key.doc, key, follow, audience)
					}
				})
			})
		})
		if !audience {
			lyricsToolbar(store, theme, follow, root)
		}
	})
	return root
}

func lyricsStatusMessage(theme uikit.Theme, message string, color style.Color) {
	box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center))
	box.Children(func() { ui.Text(message).Role(ui.RoleStatus).Style(style.FontSize(14), style.TextColor(color)) })
}

func lyricsEmptyState(store *appstate.Store, theme uikit.Theme, songID string) {
	uikit.Col(13, func() {
		ui.Text(tr(store, "lyrics.noLyrics")).Role(ui.RoleStatus).Style(style.FontSize(14), style.TextColor(theme.TextDimmer))
		ui.Show(songID != "" && !isYouTubeSongID(songID), func() {
			uikit.Button(theme, tr(store, "lyrics.addLyrics"), uikit.ButtonOptions{Variant: uikit.ButtonSecondary, OnClick: func() { openLyricsEditor(store) }})
		})
	}).Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Justify(style.Center), style.Align(style.Center))
}

const lyricsOpticalCenterRatio = float32(0.45)

// Timed lyric lines share one box in both alignments, as v0.23.1's focus
// stage did: text at a 1.22 line height inside 0.42em of padding above and
// below, 16 px between boxes. A blank line keeps only its padding.
const (
	lyricLineHeight     = float32(1.22)
	lyricLinePaddingEm  = float32(0.42)
	lyricLineGap        = float32(16)
	lyricAlignGlideTime = 250 * time.Millisecond
)

var (
	lyricAlignGlide = &ui.Transition{Animation: ui.Animation{Duration: lyricAlignGlideTime, Ease: ui.EaseInOut}, Position: true}
	lyricScaleGlide = &ui.Transition{Animation: ui.Animation{Duration: lyricAlignGlideTime, Ease: ui.EaseInOut}, Pose: true}
)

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
	halfLine := lyricFontSizeForStep(fontStep, audience) * (lyricLineHeight + 2*lyricLinePaddingEm) / 2
	return max(0, viewportHeight*ratio-halfLine)
}

// lyricTextAlign is where timed lines sit sideways; only it changes with the
// alignment, so switching never moves a line up or down.
func lyricTextAlign(alignment config.LyricsAlignment, audience bool) style.Alignment {
	return pick(!audience && alignment == config.LyricsAlignmentLeft, style.Start, style.Center)
}

type lyricsFollowKey struct {
	marker int
	below  float32
	nonce  int
	width  float32
	height float32
	maxY   float32
}

func renderLyricsSurface(store *appstate.Store, theme uikit.Theme, stage ui.Element, doc *model.LyricsDocument, key lyricsViewKey, follow lyricsFollowState, audience bool) {
	timed := doc.Timing != model.LyricsTimingPlain
	padding := style.Padding(28, 40, 72, 40)
	if timed {
		padding = style.Padding(0, 40, 0, 40)
	}
	var surface *lyricsSurface
	if timed {
		timeline := newLyricTimeline(doc.Lines)
		at := ui.NewMemo(func() int64 {
			return timeline.changeAt(int64(store.PlaybackPositionMS.Get()) + store.LyricsOffsetMs.Get())
		})
		surface = &lyricsSurface{
			store: store, theme: theme, key: key, stage: stage, timeline: timeline, at: at,
			focus: ui.NewMemo(func() int { return timeline.focusAt(at.Get()) }),
			rows:  make([]ui.Element, len(timeline.rows)), markers: make([]ui.Element, len(timeline.rows)),
			follow: follow,
		}
		surface.entry = ui.NewMemo(func() int { return timeline.lyricAt(doc.Lines, surface.focus.Get()) })
		switch key.style {
		case config.LyricsStyleKaraoke:
			surface.karaokeStage(doc.Lines)
			return
		case config.LyricsStyleLine:
			surface.lineByLineStage(doc.Lines)
			return
		case config.LyricsStyleVideo:
			surface.videoStage(doc.Lines)
			return
		}
	}
	scroll := ui.ScrollView().TrackScroll(follow.scroll).Style(style.Width(style.Fill), style.Grow(1), style.Height(style.Fill), padding)
	paused := false
	scroll.OnScroll(func(ui.ScrollEvent) bool { paused = false; follow.enabled.Set(false); return false })
	scroll.Children(func() {
		if !timed {
			if audience {
				ui.DynamicOn(func() [2]float32 { s := scroll.Size().Get(); return [2]float32{s.Width, s.Height} }, func(size [2]float32) {
					renderPlainLyrics(store, theme, doc, key, plainAudiencePageStarts(doc, key, size[0], size[1], lyricFontSizeForStep(key.fontStep, true)))
				})
			} else {
				renderPlainLyricsLines(theme, doc, key)
			}
			return
		}
		// The spacers follow the stage, which outlives this rebuilt scroll
		// view, so the content height is right from the first layout.
		spacer := func(top bool) {
			ui.Box().Style(style.Height(func() style.Length {
				return style.Px(centeredLyricsSpacerHeight(stage.Size().Get().Height, key.fontStep, key.audience, top))
			}), style.NoShrink(true))
		}
		uikit.Col(lyricLineGap, func() {
			spacer(true)
			turns := singerTurns(doc.Lines)
			duet := slices.Contains(turns, true)
			for i, row := range surface.timeline.rows {
				if row.line < 0 {
					surface.breakView(i)
				} else {
					surface.lineView(i, doc.Lines[row.line], turns[row.line], duet)
				}
			}
			spacer(false)
		}).Role(ui.RoleGroup).Label(tr(store, "phone.lyrics")).Orientation(ui.Vertical).FocusGroup(ui.Vertical).Style(style.Width(style.Fill), style.MaxWidth(760), style.MarginX(style.AutoMargin))
	})
	if timed {
		// Following playback would scroll the line the keyboard is on away.
		ui.Watch(func() bool { return slices.ContainsFunc(surface.rows, ui.Element.FocusVisible) }, func(on, _ bool) {
			if on {
				paused = follow.enabled.Peek()
				follow.enabled.Set(false)
			} else if paused {
				follow.enabled.Set(true)
				follow.nonce.Update(func(n int) int { return n + 1 })
			}
		})
		// The heights of the content and the marker settle a frame after the stage resizes.
		ui.Watch(func() lyricsFollowKey {
			s := stage.Size().Get()
			marker, below := -1, float32(0)
			if focus := surface.focus.Get(); focus >= 0 {
				marker = surface.timeline.rows[focus].first
				below = surface.markers[marker].Size().Get().Height
			}
			return lyricsFollowKey{
				marker: marker,
				below:  below,
				nonce:  follow.nonce.Get(),
				width:  s.Width,
				height: s.Height,
				maxY:   follow.scroll.MaxY(),
			}
		}, func(cur, _ lyricsFollowKey) {
			if follow.enabled.Peek() && cur.marker >= 0 {
				surface.markers[cur.marker].ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &ui.Smooth})
			}
		})
	}
	if audience && !timed {
		ui.DynamicOn(func() [2]float32 { s := scroll.Size().Get(); return [2]float32{s.Width, s.Height} }, func(size [2]float32) {
			renderPlainLyricsPageControls(store, theme, doc, key, plainAudiencePageStarts(doc, key, size[0], size[1], lyricFontSizeForStep(key.fontStep, true)))
		})
	}
}

func standardLyricsFontSize(step int) float32 { return 24 + float32(step)*4 }

// effectiveRoman mirrors main's lyric-row precedence: the line's own
// romanization wins, then the generated overlay for the same index.
func effectiveRoman(line model.LyricLine, index int, key lyricsViewKey) *string {
	if romanized := lyricengine.VisibleRomanization(line.Text, line.Roman); romanized != nil {
		return romanized
	}
	if key.generated != nil && index < len(key.generated.Lines) && key.generated.Lines[index] != "" {
		return lyricengine.VisibleRomanization(line.Text, &key.generated.Lines[index])
	}
	return nil
}

// lyricSidewaysStyle lets a part of a line glide between the alignments:
// it is as wide as its text, and the line places it start, centre or end.
func lyricSidewaysStyle(store *appstate.Store, voice lyricVoice, audience bool) style.Attr {
	return style.Of(style.MaxWidth(style.Fill), style.Dynamic(func() style.Attr {
		return style.TextAlign(voice.textAlign(store.LyricsAlign.Get(), audience))
	}), ui.Animate(lyricAlignGlide))
}

// lyricsSurface is the timed lyrics of one song: its rows and what of them
// playback is at.
type lyricsSurface struct {
	store    *appstate.Store
	theme    uikit.Theme
	key      lyricsViewKey
	stage    ui.Element
	timeline lyricTimeline
	at       *ui.Memo[int64]
	focus    *ui.Memo[int]
	entry    *ui.Memo[int] // The line Tab moves to: the one sung, not the song's first.
	// Revealing the marker of the first row of those sung together, centred,
	// puts the middle of them all at the optical centre.
	rows, markers []ui.Element
	follow        lyricsFollowState
}

func (s *lyricsSurface) positionMS() int64 {
	return int64(s.store.PlaybackPositionMS.Get()) + s.store.LyricsOffsetMs.Get()
}

func (s *lyricsSurface) stateOf(index int) *ui.Memo[lyricLineVisualState] {
	return ui.NewMemo(func() lyricLineVisualState { return s.timeline.stateAt(index, s.focus.Get(), s.at.Get()) })
}

// row lays out one row and marks where it scrolls to.
func (s *lyricsSurface) row(index int, voice lyricVoice, state *ui.Memo[lyricLineVisualState], children func()) ui.Element {
	blurAttr := style.Blur(float32(0))
	if s.key.blur {
		blur := ui.NewMemo(func() float32 {
			focus := s.focus.Get()
			if focus < 0 || state.Get() == lyricLineActive {
				return 0
			}
			row, sung := s.timeline.rows[index], s.timeline.rows[focus]
			return float32(min(4, 1+max(sung.first-row.last, row.first-sung.last, 0)))
		})
		blurAttr = style.Blur(blur)
	}
	s.rows[index] = uikit.Col(4, func() {
		children()
		s.markers[index] = ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Width(0), style.Bottom(func() style.Length {
			below := (1 - 2*lyricsOpticalCenterRatio) * s.stage.Size().Get().Height
			for i := index + 1; i <= s.timeline.rows[index].last; i++ {
				below += lyricLineGap + s.rows[i].Size().Get().Height
			}
			return style.Offset(-below)
		}))
	}).Style(
		style.Width(style.Fill), style.MinWidth(0), style.Position(style.Relative), style.PaddingY(lyricLinePaddingEm*lyricFontSizeForStep(s.key.fontStep, s.key.audience)),
		style.Dynamic(func() style.Attr {
			align := voice.textAlign(s.store.LyricsAlign.Get(), s.key.audience)
			return style.Of(style.Align(align), style.Scale(pick(align == style.Center && state.Get() != lyricLineActive, float32(0.97), 1)))
		}),
		ui.Animate(lyricScaleGlide), blurAttr,
	)
	return s.rows[index]
}

// breakView is a stretch without singing: a bar that fills until the next line.
func (s *lyricsSurface) breakView(index int) {
	row, state := s.timeline.rows[index], s.stateOf(index)
	s.row(index, lyricVoice{}, state, func() {
		s.breakBar(lyricFontSizeForStep(s.key.fontStep, s.key.audience), func() bool { return state.Get() == lyricLineActive }, row.start, row.end)
	})
}

// breakBar fills from start to end while it is active.
func (s *lyricsSurface) breakBar(fontSize float32, active func() bool, start, end int64) {
	progress := func() float64 {
		return clamp01(float64(s.positionMS()-start) / float64(end-start))
	}
	bar := ui.Box().Style(style.Width(fontSize*6), style.MaxWidth(style.Fill), style.Height(fontSize*0.16)).Label(tr(s.store, "lyrics.instrumentalBreak")).Role(ui.RoleProgress).Range(0, 100, func() float64 {
		return math.Floor(progress() * 100)
	})
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		color := lyricStateColorFor(s.theme, lyricLineActive, s.key.audience)
		p.Fill(r, color.Alpha(pick(active(), float32(0.25), 0.12)), r.H/2)
		if active() {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: max(r.H, r.W*float32(progress())), H: r.H}, color, r.H/2)
		}
	})
	ui.Effect(func() {
		if active() {
			s.positionMS()
		}
		bar.Repaint()
	})
}

func (s *lyricsSurface) lineView(index int, line model.LyricLine, turn, duet bool) {
	store, theme, key := s.store, s.theme, s.key
	fontSize := lyricFontSizeForStep(key.fontStep, key.audience)
	voice := lyricVoiceOf(theme, line.Agent, duet, key.audience)
	state := s.stateOf(index)
	// A line sung only by the backing vocals has them as its text too.
	if len(line.Words) == 0 && sameLyricText(karaokeWordsDisplayText(line.BgWords), line.Text) {
		line.Words, line.BgWords = line.BgWords, nil
	}
	roman := effectiveRoman(line, s.timeline.rows[index].line, key)
	var wordRomans []*string
	if key.roman && len(line.Words) > 0 {
		// Word pronunciation supplied by the source shows even when the
		// line's own romanization is hidden as a duplicate.
		lineRoman := ""
		if roman != nil {
			lineRoman = *roman
		}
		wordRomans = lyricengine.ResolveWordRomans(line.Words, lineRoman)
	}
	romanSize := pick(key.audience, fontSize*0.55, 19+float32(key.fontStep)*3)
	el := s.row(index, voice, state, func() {
		ui.Show(turn, func() {
			LyricSingerBadge(store, line.Agent, voice.stateColor(theme, lyricLineActive, key.audience)).Style(ui.Animate(lyricAlignGlide))
		})
		if wordRomans != nil {
			lyricWordRomanColumns(store, theme, line, voice, state, key, fontSize, romanSize, wordRomans)
		} else {
			lyricMainText(store, theme, line, voice, state, key, fontSize)
			ui.Show(key.roman && roman != nil, func() {
				ui.Text(*roman).Style(lyricSidewaysStyle(store, voice, key.audience), style.FontSize(romanSize), style.FontWeight(style.Medium), style.TextColor(func() style.Color {
					return voice.stateColor(theme, state.Get(), key.audience)
				}))
			})
		}
		lyricBackgroundWords(store, theme, line, voice, state, key, fontSize)
	}).Style(style.Cursor(style.CursorPointer), style.Radius(8)).OnClick(func() { seekTo(store, uint64(max(0, int64(line.TimeMS)-store.LyricsOffsetMs.Peek()))) })
	if strings.TrimSpace(line.Text) == "" {
		return
	}
	el.Role(ui.RoleButton).Label(line.Text).FocusRingOffset(4)
	if roman != nil && key.roman {
		el.Description(*roman)
	}
	ui.Effect(func() { el.TabStop(s.entry.Get() == index) })
	ui.Effect(func() { el.Current(pick(state.Get() == lyricLineActive, ui.CurrentItem, ui.CurrentNone)) })
}

func sameLyricText(a, b string) bool {
	return a != "" && strings.Join(strings.Fields(a), "") == strings.Join(strings.Fields(b), "")
}

func lyricWordBaseColor(theme uikit.Theme, voice lyricVoice, state lyricLineVisualState, audience bool) style.Color {
	color := voice.stateColor(theme, state, audience)
	if state == lyricLineActive {
		return color.Alpha(0)
	}
	return color
}

func lyricMainText(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state *ui.Memo[lyricLineVisualState], key lyricsViewKey, fontSize float32) {
	if len(line.Words) > 0 {
		karaokeText(store, theme, line.Words, voice, state, key.audience, fontSize, 1)
		return
	}
	if strings.TrimSpace(line.Text) != "" {
		ui.Text(line.Text).Style(lyricSidewaysStyle(store, voice, key.audience), karaokeTextAttrs(fontSize), style.FontWeight(style.Semibold), style.TextColor(func() style.Color {
			return voice.stateColor(theme, state.Get(), key.audience)
		}))
	}
}

// karaokeText is timed words that light up as they are sung while their line is active.
func karaokeText(store *appstate.Store, theme uikit.Theme, words []model.LyricWord, voice lyricVoice, state *ui.Memo[lyricLineVisualState], audience bool, fontSize, opacity float32) {
	spans := ui.Spans([]ui.Span{{Text: karaokeWordsDisplayText(words), Style: karaokeTextAttrs(fontSize)}}).Style(
		lyricSidewaysStyle(store, voice, audience),
		karaokeTextAttrs(fontSize),
		style.TextColor(func() style.Color {
			return lyricWordBaseColor(theme, voice, state.Get(), audience).Alpha(opacity)
		}),
	)
	ui.Watch(func() bool { return state.Get() == lyricLineActive }, func(active, _ bool) {
		if !active {
			spans.DrawOver(nil)
			return
		}
		spans.DrawOver(func(p *ui.Painter, r ui.Rect) {
			position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
			color := voice.stateColor(theme, lyricLineActive, audience).Alpha(opacity)
			paintKaraokeWordSweep(p, r, color, words, position, fontSize, voice.textAlign(store.LyricsAlign.Peek(), audience))
		})
		ui.Effect(func() { store.PlaybackPositionMS.Get(); store.LyricsOffsetMs.Get(); spans.Repaint() })
	})
}

type lyricWordRomanColumnElements struct {
	column, glyph, roman ui.Element
	wordSlice            []model.LyricWord
	romanText            string
	hasRoman             bool
}

func centeredRomanTextAttrs(romanSize float32) style.Attr {
	return style.Of(style.FontSize(romanSize), style.FontWeight(style.Medium), style.LetterSpacing(0.025*romanSize), style.LineHeight(1.1), style.NoWrap(true))
}

// lyricWordRomanColumn is one inline word column: glyph above its roman,
// with the column as wide as either, as main's inline-flex word stacks.
func lyricWordRomanColumn(theme uikit.Theme, voice lyricVoice, wordSlice []model.LyricWord, roman *string, state func() lyricLineVisualState, key lyricsViewKey, fontSize, romanSize float32) lyricWordRomanColumnElements {
	out := lyricWordRomanColumnElements{wordSlice: wordSlice}
	word := wordSlice[0]
	roman = lyricengine.VisibleRomanization(word.Text, roman)
	out.column = ui.Column().Style(style.Align(style.Center)).Children(func() {
		out.glyph = ui.Text(displayWordText(word.Text)).Style(karaokeTextAttrs(fontSize), style.TextColor(func() style.Color {
			return lyricWordBaseColor(theme, voice, state(), key.audience)
		}))
		if roman == nil {
			return
		}
		out.roman = ui.Text(*roman).Style(centeredRomanTextAttrs(romanSize), style.TextColor(func() style.Color {
			s := state()
			color := voice.stateColor(theme, s, key.audience)
			if s == lyricLineActive {
				return color.Alpha(0)
			}
			return color
		}))
		out.romanText = *roman
		out.hasRoman = true
	})
	return out
}

// romanColumnsTextAttrs styles the text that holds the columns. Pango adds the
// letter spacing of that text after each column too, and a negative one makes
// the columns overlap. The words in the columns have their own.
func romanColumnsTextAttrs(fontSize float32) style.Attr {
	return style.Of(karaokeTextAttrs(fontSize), style.LetterSpacing(0))
}

func lyricWordRomanColumns(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state *ui.Memo[lyricLineVisualState], key lyricsViewKey, fontSize, romanSize float32, wordRomans []*string) {
	views := make([]lyricWordRomanColumnElements, 0, len(line.Words))
	repaint := make([]ui.Element, 0, len(line.Words)*2)
	ui.RichText(func() {
		for i, word := range line.Words {
			var roman *string
			if i < len(wordRomans) {
				roman = wordRomans[i]
			}
			view := lyricWordRomanColumn(theme, voice, line.Words[i:i+1], roman, state.Get, key, fontSize, romanSize)
			views = append(views, view)
			repaint = append(repaint, view.glyph)
			if view.hasRoman {
				repaint = append(repaint, view.roman)
			}
			if i+1 < len(line.Words) {
				if gap := lyricengine.WordTokenGap(word, line.Words[i+1]); gap != "" {
					ui.Text(gap)
				}
			}
		}
	}).Style(lyricSidewaysStyle(store, voice, key.audience), romanColumnsTextAttrs(fontSize))
	ui.Watch(func() bool { return state.Get() == lyricLineActive }, func(active, _ bool) {
		if !active {
			for _, view := range views {
				view.glyph.DrawOver(nil)
				if view.hasRoman {
					view.roman.DrawOver(nil)
				}
			}
			return
		}
		for _, view := range views {
			wordSlice := view.wordSlice
			word := wordSlice[0]
			if displayWordText(word.Text) != "" {
				view.glyph.DrawOver(func(p *ui.Painter, r ui.Rect) {
					position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
					paintKaraokeWordSweep(p, r, voice.stateColor(theme, lyricLineActive, key.audience), wordSlice, position, fontSize, style.Center)
				})
			}
			if view.hasRoman {
				romanText := view.romanText
				view.roman.DrawOver(func(p *ui.Painter, r ui.Rect) {
					position := int64(store.PlaybackPositionMS.Peek()) + store.LyricsOffsetMs.Peek()
					paintRomanWordSweep(p, r, romanText, voice.stateColor(theme, lyricLineActive, key.audience), romanSize, float32(wordProgress(word, position)))
				})
			}
		}
		ui.Effect(func() {
			store.PlaybackPositionMS.Get()
			store.LyricsOffsetMs.Get()
			for _, element := range repaint {
				element.Repaint()
			}
		})
	})
}

func paintRomanWordSweep(p *ui.Painter, r ui.Rect, text string, color style.Color, romanSize, progress float32) {
	shaped := p.ShapeText(text, centeredRomanTextAttrs(romanSize), 0)
	if shaped == nil || len(shaped.Lines) == 0 {
		return
	}
	line := shaped.Lines[0]
	fade := romanSize * 1.22 * 0.5
	p.TextColored(shaped, r.X, r.Y, color.Alpha(unsungAlpha), func(runeIndex int) (style.Color, bool) {
		gx := line.X
		for _, glyph := range line.Glyphs {
			if glyph.Cluster == runeIndex {
				gx = line.X + glyph.X + glyph.Advance/2
				break
			}
		}
		alpha := karaokeSweepAlpha(gx, line.X, line.Width, fade, progress)
		return color.Alpha(alpha), true
	})
}

func lyricBackgroundWords(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state *ui.Memo[lyricLineVisualState], key lyricsViewKey, fontSize float32) {
	if karaokeWordsDisplayText(line.BgWords) == "" {
		return
	}
	ui.Show(func() bool { return state.Get() == lyricLineActive }, func() {
		karaokeText(store, theme, line.BgWords, voice, state, key.audience, max(10, fontSize*0.7), 0.7)
	})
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
			out.WriteString(lyricengine.WordTokenGap(word, words[i+1]))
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
			at += utf8.RuneCountInString(lyricengine.WordTokenGap(word, words[i+1]))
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

// unsungAlpha dims the words of the line being sung that are still to come.
const unsungAlpha = float32(0.65)

func karaokeSweepAlpha(x, start, width, fade, progress float32) float32 {
	if progress <= 0 {
		return unsungAlpha
	}
	if progress >= 1 {
		return 1
	}
	if width <= 0 || fade <= 0 {
		return unsungAlpha + (1-unsungAlpha)*progress
	}
	boundary := start - fade + progress*(width+fade)
	if x <= boundary {
		return 1
	}
	if x >= boundary+fade {
		return unsungAlpha
	}
	return 1 - (1-unsungAlpha)*(x-boundary)/fade
}

func karaokeTextAttrs(fontSize float32) style.Attr {
	return style.Of(style.FontSize(fontSize), style.FontWeight(style.Medium), style.LetterSpacing(-0.02*fontSize), style.LineHeight(lyricLineHeight))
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
			if !match(lyricengine.WordTokenGap(word, words[i+1])) {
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
	shaped := *p.ShapeText(text, karaokeTextAttrs(fontSize), width)
	if len(shaped.Lines) == 0 {
		return nil
	}
	shaped.Lines = append(shaped.Lines[:0:0], shaped.Lines...)
	for i := range shaped.Lines {
		line := &shaped.Lines[i]
		line.Glyphs = append(line.Glyphs[:0:0], line.Glyphs...)
		if align == style.Center || align == style.End {
			dx := (width-line.Width)*pick(align == style.Center, float32(0.5), 1) - line.X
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
	entry := &karaokeSweepEntry{text: text, ranges: ranges, geometry: geometry, glyphs: glyphs, runeCount: runeCount}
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

func paintKaraokeWordSweep(p *ui.Painter, r ui.Rect, base style.Color, words []model.LyricWord, positionMS int64, fontSize float32, align style.Alignment) {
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
	entry.paint(p, r.X, r.Y, base.Alpha(0.4), func(runeIndex int) (style.Color, bool) {
		if runeIndex >= 0 && runeIndex < len(alphas) {
			return base.Alpha(alphas[runeIndex]), true
		}
		return base.Alpha(0.4), true
	})
}

func renderPlainLyricsLines(theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	fontSize := standardLyricsFontSize(key.fontStep) * 0.72
	uikit.Col(14, func() {
		for i, line := range doc.Lines {
			var roman *string
			if key.roman {
				roman = effectiveRoman(line, i, key)
			}
			if roman == nil {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(theme.Text))
				continue
			}
			uikit.Col(2, func() {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(theme.Text))
				ui.Text(*roman).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize*0.78), style.FontWeight(style.Medium), style.TextColor(theme.TextDim))
			}).Style(style.Width(style.Fill))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyrics(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, starts []int) {
	page := min(max(key.page, 0), len(starts)-1)
	fontSize := lyricFontSizeForStep(key.fontStep, true)
	uikit.Col(40, func() {
		for _, index := range plainPageIndices(len(doc.Lines), page, starts) {
			line := doc.Lines[index]
			var roman *string
			if key.roman {
				roman = effectiveRoman(line, index, key)
			}
			if roman == nil {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff")))
				continue
			}
			uikit.Col(plainRomanGap, func() {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff")))
				ui.Text(*roman).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize*plainRomanScale), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff").Alpha(0.65)))
			}).Style(style.Width(style.Fill))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyricsPageControls(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, starts []int) {
	page := min(max(key.page, 0), len(starts)-1)
	pages := len(starts)
	// Keyboard paging reads the stored count, so keep it in step with the
	// partition, which pronunciation rows and the window size change.
	if state := store.PlainTextPage.Peek(); state.PageCount != pages {
		state.PageCount = pages
		store.PlainTextPage.Set(state)
	}
	overlay := ui.Box().Style(style.Position(style.Absolute), style.Right(16), style.Top(0), style.Width(48), style.Height(style.Fill), style.Justify(style.Center), style.ZIndex(10))
	overlay.Children(func() {
		uikit.Col(12, func() {
			uikit.Button(theme, "⌃", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page <= 0, AriaLabel: tr(store, "lyrics.previousPage"), Tooltip: tr(store, "lyrics.previousPage"), OnClick: func() { setPlainTextPage(store, page-1, pages) }})
			uikit.Button(theme, "⌄", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page >= pages-1, AriaLabel: tr(store, "lyrics.nextPage"), Tooltip: tr(store, "lyrics.nextPage"), OnClick: func() { setPlainTextPage(store, page+1, pages) }})
		})
	})
}

// compactLyricsButton draws an SVG icon: text glyphs sit off the centre of
// their line box, which leaves them off the centre of the highlight.
func compactLyricsButton[V ui.BoolValue](theme uikit.Theme, label string, icon *ui.SVG, active V, onClick func()) ui.Element {
	button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: label, Tooltip: label, OnClick: onClick}).Selected(active).Style(style.MinWidth(28), style.Width(28), style.Height(28), style.Padding(0), style.Radius(7))
	button.Children(func() { uikit.SvgIcon(icon, 14) })
	return button
}

// LyricsPanelToolbar exposes the floating lyrics presentation controls;
// styleOpen is whether its style menu shows.
func LyricsPanelToolbar(store *appstate.Store, styleOpen *ui.Signal[bool]) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Gap(2))
	row.Children(func() {
		compactLyricsButton(theme, tr(store, "lyrics.romanizeTooltip"), lucideLanguages, store.LyricsRomanization.Get, store.ToggleLyricsRomanization)
		compactLyricsButton(theme, tr(store, "lyrics.editTooltip"), lucidePencil, false, func() { openLyricsEditor(store) })
		ui.Show(func() bool { return timedLyrics(store) }, func() { lyricsStyleButton(store, theme, styleOpen) })
		// Switching alignment no longer rebuilds the lyrics, so this button follows it itself.
		ui.Dynamic(func() {
			if store.LyricsStyle.Get() != config.LyricsStyleScroll {
				return
			}
			left := store.LyricsAlign.Get() == config.LyricsAlignmentLeft
			compactLyricsButton(theme, pick(left, tr(store, "lyrics.switchToCentered"), tr(store, "lyrics.switchToLeftAligned")), lucideAlignLeft, left, store.ToggleLyricsAlignment)
		})
	})
	return row
}

func timedLyrics(store *appstate.Store) bool {
	doc := store.Lyrics.Get()
	return doc != nil && doc.Timing != model.LyricsTimingPlain
}

var lucideGalleryVertical = lucideSVG(`<path d="M3 2h18"/><rect width="18" height="12" x="3" y="6" rx="2"/><path d="M3 22h18"/>`)

func lyricsStyleButton(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool]) {
	button := compactLyricsButton(theme, tr(store, "lyrics.styleTooltip"), lucideGalleryVertical, false, nil)
	button.PopoverMenuButton(func(m *ui.Menu) {
		for _, id := range config.LyricsStyles {
			m.Item(tr(store, "lyrics.style_"+string(id))).Radio(store.LyricsStyle.Peek() == id).OnClick(func() { store.SetLyricsStyle(id) })
		}
		if runtime.GOOS != "js" {
			m.Separator()
			m.Submenu(tr(store, "lyrics.audienceStyle"), func(m *ui.Menu) { AudienceLyricsStyleMenu(store, m) })
		}
	}, ui.PopoverMenuButtonOptions{Open: open})
}

// AudienceLyricsStyleMenu fills m with the styles of the audience display.
func AudienceLyricsStyleMenu(store *appstate.Store, m *ui.Menu) {
	for _, id := range slices.Concat([]config.LyricsStyle{""}, config.LyricsStyles, []config.LyricsStyle{config.LyricsStyleVideo}) {
		label := "lyrics.style_" + string(id)
		if id == "" {
			label = "lyrics.styleSameAsMain"
		}
		m.Item(tr(store, label)).Radio(store.AudienceLyricsStyle.Peek() == id).OnClick(func() { store.SetAudienceLyricsStyle(id) })
		if id == "" {
			m.Separator()
		}
	}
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

var lucideALargeSmall = lucideSVG(`<path d="M21 14h-5"/><path d="M16 16v-3.5a2.5 2.5 0 0 1 5 0V16"/><path d="M4.5 13h6"/><path d="m3 16 4.5-9 4.5 9"/>`)

// lyricsAdjustButton opens the panel of lyrics timing and size, the
// steppers the toolbar keeps out of its row, with moveBar, the way to move
// the toolbar without dragging it (WCAG 2.5.7).
func lyricsAdjustButton(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool], moveBar func()) {
	button := compactLyricsButton(theme, tr(store, "lyrics.adjustTooltip"), lucideALargeSmall, false, func() { open.Set(!open.Peek()) })
	button.Style(style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text))).Checked(open.Get)
	ui.PopoverBase(button, open, func(panel ui.Element) {
		panel.Style(stepperPanel(theme)).Label(tr(store, "a11y.lyricsTimingSize"))
		stepperRow(theme, stepper{label: tr(store, "lyrics.offsetLabel"), decrease: tr(store, "lyrics.offsetDecrease"), increase: tr(store, "lyrics.offsetIncrease"), reset: tr(store, "lyrics.offsetReset"),
			value:   func() string { return fmt.Sprintf("%+.1fs", float64(store.LyricsOffsetMs.Get())/1000) },
			changed: func() bool { return store.LyricsOffsetMs.Get() != 0 },
			atMin:   func() bool { return false },
			atMax:   func() bool { return false },
			step:    func(d int) { adjustLyricsOffset(store, int64(d)*500) },
			restore: func() { setLyricsOffset(store, 0) }})
		step := func() int { _ = store.LyricsFontSize.Get(); return lyricsFontStep(store) }
		stepperRow(theme, stepper{label: tr(store, "lyrics.sizeLabel"), decrease: tr(store, "lyrics.fontSizeDecrease"), increase: tr(store, "lyrics.fontSizeIncrease"), reset: tr(store, "lyrics.fontSizeReset"),
			value:   func() string { return [5]string{"XS", "S", "M", "L", "XL"}[step()+2] },
			changed: func() bool { return step() != 0 },
			atMin:   func() bool { return step() <= -2 },
			atMax:   func() bool { return step() >= 2 },
			step:    func(d int) { AdjustLyricsFontStep(store, d) },
			restore: func() { SetLyricsFontStep(store, 0) },
			mods:    ui.Cmd, keys: [3]ui.Key{ui.KeyMinus, ui.KeyEqual, ui.Key0}})
		panelDivider(theme)
		uikit.Button(theme, tr(store, "lyrics.moveControls"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			moveBar()
		}})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6})
}

func AdjustLyricsFontStep(store *appstate.Store, delta int) {
	SetLyricsFontStep(store, lyricsFontStep(store)+delta)
}

func SetLyricsFontStep(store *appstate.Store, step int) {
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
