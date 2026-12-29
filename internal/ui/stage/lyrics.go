package stage

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"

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
	options   StageOptions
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

// resume goes back to the line being sung.
func (f lyricsFollowState) resume() {
	f.enabled.Set(true)
	f.nonce.Set(f.nonce.Peek() + 1)
}

// LyricsPanel is the scrolling karaoke lyrics surface.
func LyricsPanel(store *appstate.Store) ui.Element { return lyricsPanel(store, false) }

func lyricsPanel(store *appstate.Store, audience bool) ui.Element {
	return lyricsPanelWith(store, audience, StageOptions{})
}

func lyricsPanelWith(store *appstate.Store, audience bool, options StageOptions) ui.Element {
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
				ui.DynamicOn(func() lyricsViewKey {
					key := lyricsPanelKey(store, audience)
					key.options = options
					return key
				}, func(key lyricsViewKey) {
					if message := mobileLyricsMessage(store, key); message != "" {
						renderMobileLyricsMessage(theme, message)
						return
					}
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
		if !audience && !options.NoToolbar {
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

const (
	lyricsOpticalCenterRatio = float32(0.45)
	lyricsSideInset          = float32(40)
	lyricsColumnMaxWidth     = float32(760)
)

// Timed lyric lines share one box in both alignments, as v0.23.1's focus
// stage did: text at a 1.22 line height inside 0.42em of padding above and
// below, 16 px between boxes. A blank line keeps only its padding.
const (
	lyricLineHeight     = float32(1.22)
	lyricLinePaddingEm  = float32(0.42)
	lyricLineGap        = float32(16)
	lyricRowGap         = float32(4) // Between the text of a line and its romanization.
	lyricAlignGlideTime = 250 * time.Millisecond
)

var (
	lyricAlignGlide = &ui.Transition{Animation: ui.Animation{Duration: lyricAlignGlideTime, Ease: ui.EaseInOut}, Position: true}
	lyricScaleGlide = &ui.Transition{Animation: ui.Animation{Duration: lyricAlignGlideTime, Ease: ui.EaseInOut}, Pose: true}
	// lyricGrowGlide scrolls to a line that is larger while it is sung.
	lyricGrowGlide = &ui.Animation{Duration: lyricAlignGlideTime, Ease: ui.EaseInOut}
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
	inset, returns := key.options.sideInset(), timed && key.options.ReturnAfter > 0
	padding := style.Padding(28, inset, 72, inset)
	switch {
	case returns:
		padding = style.Padding(0)
	case timed:
		padding = style.Padding(0, inset, 0, inset)
	case key.options.MobileText:
		padding = style.Padding(24, inset, 24, inset)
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
		surface.initRowStates()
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
	cancelReturn := func() {}
	onScroll := func(ui.ScrollEvent) bool {
		paused = false
		follow.enabled.Set(false)
		if returns {
			cancelReturn()
			cancelReturn = ui.Current().After(key.options.ReturnAfter, follow.resume)
		}
		return false
	}
	scroll.OnScroll(onScroll)
	content := func() {
		if !timed {
			if audience {
				ui.DynamicOn(func() [2]float32 { s := scroll.Size().Get(); return [2]float32{s.Width, s.Height} }, func(size [2]float32) {
					renderPlainLyrics(store, theme, doc, key, plainAudiencePageStarts(doc, key, size[0], size[1], lyricFontSizeForStep(key.fontStep, true)))
				})
			} else if key.options.MobileText {
				renderMobilePlainLyrics(theme, doc, key)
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
		}).Role(ui.RoleGroup).Label(tr(store, "phone.lyrics")).Orientation(ui.Vertical).FocusGroup(ui.Vertical).Style(style.Width(style.Fill), style.MaxWidth(lyricsColumnMaxWidth), style.MarginX(style.AutoMargin))
	}
	if returns {
		// A finger scrolling tells the elements inside the scroll view, not
		// the scroll view itself: this one fills it, sides included.
		scroll.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.PaddingX(inset)).OnScroll(onScroll).Children(content)
		})
	} else {
		scroll.Children(content)
	}
	if timed {
		surface.watchRowPlayback()
		surface.watchEntryTabStop()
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
				glide := &ui.Smooth
				if key.options.Lyrics.Current > 0 {
					glide = lyricGrowGlide
				}
				centerLyricMarker(surface.markers[cur.marker], scroll, follow.scroll, audience, glide)
			}
		})
	}
	if audience && !timed {
		ui.DynamicOn(func() [2]float32 { s := scroll.Size().Get(); return [2]float32{s.Width, s.Height} }, func(size [2]float32) {
			renderPlainLyricsPageControls(store, theme, doc, key, plainAudiencePageStarts(doc, key, size[0], size[1], lyricFontSizeForStep(key.fontStep, true)))
		})
	}
}

// centerLyricMarker scrolls the marker to the middle of the list. The audience
// stage is drawn scaled, where ScrollIntoView compares the scaled place of the
// marker with the unscaled one of the list, so it goes by the layout instead.
func centerLyricMarker(marker, list ui.Element, state *ui.ScrollState, audience bool, glide *ui.Animation) {
	if !audience {
		marker.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: glide})
		return
	}
	ui.Current().After(0, func() { // Once this change is laid out.
		at, view := marker.LayoutBounds(), list.LayoutBounds()
		if view.H == 0 {
			return
		}
		y := state.Y() + at.Y + at.H/2 - view.Y - view.H/2
		state.ScrollTo(0, min(max(y, 0), state.MaxY()), *glide)
	})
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
	rowEvents     map[int64][]int
	states        []*ui.Signal[lyricLineVisualState]
	blurs         []*ui.Signal[float32]
	stateMarks    rowMarks
	blurMarks     rowMarks
}

type rowMarks struct {
	words   []uint64
	touched []int
}

func newRowMarks(n int) rowMarks {
	return rowMarks{words: make([]uint64, (n+63)/64), touched: make([]int, 0, 8)}
}

func (m *rowMarks) mark(index int) {
	word, bit := index/64, uint64(1)<<(index%64)
	if m.words[word]&bit == 0 {
		m.words[word] |= bit
		m.touched = append(m.touched, index)
	}
}

func (m *rowMarks) clear() {
	for _, index := range m.touched {
		m.words[index/64] &^= uint64(1) << (index % 64)
	}
	m.touched = m.touched[:0]
}

type lyricsFrame struct {
	at    int64
	focus int
}

func (s *lyricsSurface) initRowStates() {
	rows := s.timeline.rows
	s.rowEvents = make(map[int64][]int, len(rows)*2)
	for index, row := range rows {
		s.rowEvents[row.start] = append(s.rowEvents[row.start], index)
		s.rowEvents[row.end] = append(s.rowEvents[row.end], index)
	}
	s.states = make([]*ui.Signal[lyricLineVisualState], len(rows))
	s.blurs = make([]*ui.Signal[float32], len(rows))
	s.stateMarks, s.blurMarks = newRowMarks(len(rows)), newRowMarks(len(rows))
	at, focus := s.at.Peek(), s.focus.Peek()
	for index := range rows {
		state := s.timeline.stateAt(index, focus, at)
		s.states[index] = ui.NewSignal(state)
		s.blurs[index] = ui.NewSignal(s.blurAt(index, state, focus))
	}
}

func (s *lyricsSurface) positionMS() int64 {
	return int64(s.store.PlaybackPositionMS.Get()) + s.store.LyricsOffsetMs.Get()
}

func (s *lyricsSurface) stateOf(index int) ui.Reader[lyricLineVisualState] {
	return s.states[index]
}

func (s *lyricsSurface) blurAt(index int, state lyricLineVisualState, focus int) float32 {
	if focus < 0 || state == lyricLineActive {
		return 0
	}
	row, sung := s.timeline.rows[index], s.timeline.rows[focus]
	return float32(min(4, 1+max(sung.first-row.last, row.first-sung.last, 0)))
}

func (s *lyricsSurface) markStateGroup(focus int) {
	if focus < 0 {
		return
	}
	row := s.timeline.rows[focus]
	for index := row.first; index <= row.last; index++ {
		s.stateMarks.mark(index)
	}
}

func (s *lyricsSurface) markBlurGroup(index int) {
	row := s.timeline.rows[index]
	for i := row.first; i <= row.last; i++ {
		s.blurMarks.mark(i)
	}
}

func (s *lyricsSurface) markBlurAround(focus int) {
	if focus < 0 {
		return
	}
	sung := s.timeline.rows[focus]
	s.markBlurGroup(focus)
	for index := sung.first - 1; index >= 0; {
		row := s.timeline.rows[index]
		if sung.first-row.last > 2 {
			break
		}
		s.markBlurGroup(index)
		index = row.first - 1
	}
	for index := sung.last + 1; index < len(s.timeline.rows); {
		row := s.timeline.rows[index]
		if row.first-sung.last > 2 {
			break
		}
		s.markBlurGroup(index)
		index = row.last + 1
	}
}

func (s *lyricsSurface) updateRowStates(prev, cur lyricsFrame) {
	s.markStateGroup(prev.focus)
	s.markStateGroup(cur.focus)
	lo, hi := min(prev.at, cur.at), max(prev.at, cur.at)
	changes := s.timeline.changes
	for i := sort.Search(len(changes), func(i int) bool { return changes[i] >= lo }); i < len(changes) && changes[i] <= hi; i++ {
		for _, index := range s.rowEvents[changes[i]] {
			s.stateMarks.mark(index)
		}
	}
	for _, index := range s.stateMarks.touched {
		s.states[index].Set(s.timeline.stateAt(index, cur.focus, cur.at))
		s.blurMarks.mark(index)
	}
	if (prev.focus < 0) != (cur.focus < 0) {
		for index := range s.timeline.rows {
			s.blurMarks.mark(index)
		}
	} else {
		s.markBlurAround(prev.focus)
		s.markBlurAround(cur.focus)
	}
	for _, index := range s.blurMarks.touched {
		s.blurs[index].Set(s.blurAt(index, s.states[index].Peek(), cur.focus))
	}
	s.stateMarks.clear()
	s.blurMarks.clear()
}

func (s *lyricsSurface) watchRowPlayback() {
	first := true
	ui.Watch(func() lyricsFrame { return lyricsFrame{at: s.at.Get(), focus: s.focus.Get()} }, func(cur, prev lyricsFrame) {
		if first {
			first = false
			return
		}
		s.updateRowStates(prev, cur)
	})
}

func (s *lyricsSurface) watchEntryTabStop() {
	first := true
	ui.Watch(func() int { return s.entry.Get() }, func(cur, prev int) {
		if !first && prev >= 0 && prev < len(s.rows) {
			s.rows[prev].TabStop(false)
		}
		first = false
		if cur >= 0 && cur < len(s.rows) {
			s.rows[cur].TabStop(true)
		}
	})
}

// row lays out one row and marks where it scrolls to.
func (s *lyricsSurface) row(index int, voice lyricVoice, state ui.Reader[lyricLineVisualState], children func()) ui.Element {
	blurAttr := style.Blur(float32(0))
	if s.key.blur {
		blurAttr = style.Blur(s.blurs[index])
	}
	s.rows[index] = uikit.Col(lyricRowGap, func() {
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
	font := lyricFont{size: key.lineSize(), bold: key.options.Lyrics.Bold}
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
	romanSize := key.romanSize()
	font.sung = s.sungSize(line, wordRomans, romanSize)
	active := func() bool { return state.Get() == lyricLineActive }
	el := s.row(index, voice, state, func() {
		ui.Show(turn, func() {
			LyricSingerBadge(store, line.Agent, voice.stateColor(theme, lyricLineActive, key.audience)).Style(ui.Animate(lyricAlignGlide))
		})
		if wordRomans != nil {
			columns := func() {
				lyricWordRomanColumns(store, theme, line, voice, state, key, font, romanSize, wordRomans)
			}
			if key.options.Lyrics.RomanCurrentOnly {
				ui.Show(active, columns, func() { lyricMainText(store, theme, line, voice, state, key, font) })
			} else {
				columns()
			}
		} else {
			lyricMainText(store, theme, line, voice, state, key, font)
			romanText := func() {
				ui.Text(*roman).Style(lyricSidewaysStyle(store, voice, key.audience), style.FontSize(romanSize), style.FontWeight(style.Medium), key.romanGap(lyricRowGap), style.TextColor(func() style.Color {
					return key.romanColor(voice.stateColor(theme, state.Get(), key.audience))
				}))
			}
			shown := key.roman && roman != nil
			if shown && key.options.Lyrics.RomanCurrentOnly {
				ui.Show(active, romanText)
			} else {
				ui.Show(shown, romanText)
			}
		}
		lyricBackgroundWords(store, theme, line, voice, state, key, font)
	}).Style(style.Cursor(style.CursorPointer), style.Radius(8)).OnClick(func() {
		seekTo(store, uint64(max(0, int64(line.TimeMS)-store.LyricsOffsetMs.Peek())))
		if key.options.ReturnAfter > 0 {
			s.follow.resume()
		}
	})
	if strings.TrimSpace(line.Text) == "" {
		return
	}
	el.Role(ui.RoleButton).Label(line.Text).FocusRingOffset(4)
	if roman != nil && key.roman {
		el.Description(*roman)
	}
	el.TabStop(false)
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

func lyricMainText(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state ui.Reader[lyricLineVisualState], key lyricsViewKey, font lyricFont) {
	if len(line.Words) > 0 {
		karaokeText(store, theme, line.Words, voice, state, key.audience, font, 1)
		return
	}
	if strings.TrimSpace(line.Text) != "" {
		ui.Text(line.Text).Style(lyricSidewaysStyle(store, voice, key.audience), font.follow(state.Get, font.lineAttrs), style.TextColor(func() style.Color {
			return voice.stateColor(theme, state.Get(), key.audience)
		}))
	}
}

// karaokeText is timed words that light up as they are sung while their line is active.
func karaokeText(store *appstate.Store, theme uikit.Theme, words []model.LyricWord, voice lyricVoice, state ui.Reader[lyricLineVisualState], audience bool, font lyricFont, opacity float32) {
	text := karaokeWordsDisplayText(words)
	runs := func(size float32) []ui.Span { return []ui.Span{{Text: text, Style: font.attrs(size)}} }
	var spans ui.Element
	if font.sung == nil {
		spans = ui.Spans(runs(font.size))
	} else {
		spans = ui.Spans(func() []ui.Span { return runs(font.sizeIn(state.Get())) })
	}
	spans.Style(
		lyricSidewaysStyle(store, voice, audience),
		font.follow(state.Get, font.attrs),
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
			paintKaraokeWordSweep(p, r, color, words, position, font.sungSize(), font.bold, voice.textAlign(store.LyricsAlign.Peek(), audience))
		})
		ui.Effect(func() { store.PlaybackPositionMS.Get(); store.LyricsOffsetMs.Get(); spans.Repaint() })
	})
}

type lyricWordRomanColumnElements struct {
	column, glyph, roman ui.Element
	wordSlice            []model.LyricWord
	romanText            string
	sweepsRoman          bool // Whether roman lights up with its word.
}

func centeredRomanTextAttrs(romanSize float32) style.Attr {
	return style.Of(style.FontSize(romanSize), style.FontWeight(style.Medium), style.LetterSpacing(0.025*romanSize), style.LineHeight(1.1), style.NoWrap(true))
}

// lyricWordRomanColumn is one inline word column: glyph above its roman,
// with the column as wide as either, as main's inline-flex word stacks.
func lyricWordRomanColumn(theme uikit.Theme, voice lyricVoice, wordSlice []model.LyricWord, roman *string, state func() lyricLineVisualState, key lyricsViewKey, font lyricFont, romanSize float32) lyricWordRomanColumnElements {
	out := lyricWordRomanColumnElements{wordSlice: wordSlice}
	word := wordSlice[0]
	roman = lyricengine.VisibleRomanization(word.Text, roman)
	out.column = ui.Column().Style(style.Align(style.Center)).Children(func() {
		out.glyph = ui.Text(displayWordText(word.Text)).Style(font.follow(state, font.attrs), style.TextColor(func() style.Color {
			return lyricWordBaseColor(theme, voice, state(), key.audience)
		}))
		if roman == nil {
			return
		}
		out.sweepsRoman = !key.options.Lyrics.RomanColor.IsSet()
		out.roman = ui.Text(*roman).Style(centeredRomanTextAttrs(romanSize), key.romanGap(0), style.TextColor(func() style.Color {
			s := state()
			color := key.romanColor(voice.stateColor(theme, s, key.audience))
			if s == lyricLineActive && out.sweepsRoman {
				return color.Alpha(0)
			}
			return color
		}))
		out.romanText = *roman
	})
	return out
}

// romanColumnsTextAttrs styles the text that holds the columns. Pango adds the
// letter spacing of that text after each column too, and a negative one makes
// the columns overlap. The words in the columns have their own.
func romanColumnsTextAttrs(fontSize float32) style.Attr {
	return style.Of(karaokeTextAttrs(fontSize), style.LetterSpacing(0))
}

func lyricWordRomanColumns(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state ui.Reader[lyricLineVisualState], key lyricsViewKey, font lyricFont, romanSize float32, wordRomans []*string) {
	views := make([]lyricWordRomanColumnElements, 0, len(line.Words))
	repaint := make([]ui.Element, 0, len(line.Words)*2)
	ui.RichText(func() {
		for i, word := range line.Words {
			var roman *string
			if i < len(wordRomans) {
				roman = wordRomans[i]
			}
			view := lyricWordRomanColumn(theme, voice, line.Words[i:i+1], roman, state.Get, key, font, romanSize)
			views = append(views, view)
			repaint = append(repaint, view.glyph)
			if view.sweepsRoman {
				repaint = append(repaint, view.roman)
			}
			if i+1 < len(line.Words) {
				if gap := lyricengine.WordTokenGap(word, line.Words[i+1]); gap != "" {
					ui.Text(gap)
				}
			}
		}
	}).Style(lyricSidewaysStyle(store, voice, key.audience), font.follow(state.Get, romanColumnsTextAttrs))
	ui.Watch(func() bool { return state.Get() == lyricLineActive }, func(active, _ bool) {
		if !active {
			for _, view := range views {
				view.glyph.DrawOver(nil)
				if view.sweepsRoman {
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
					paintKaraokeWordSweep(p, r, voice.stateColor(theme, lyricLineActive, key.audience), wordSlice, position, font.sungSize(), font.bold, style.Center)
				})
			}
			if view.sweepsRoman {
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

func lyricBackgroundWords(store *appstate.Store, theme uikit.Theme, line model.LyricLine, voice lyricVoice, state ui.Reader[lyricLineVisualState], key lyricsViewKey, font lyricFont) {
	if karaokeWordsDisplayText(line.BgWords) == "" {
		return
	}
	size := func(main float32) float32 { return max(10, main*0.7) }
	backing := lyricFont{size: size(font.size), bold: font.bold}
	if font.sung != nil {
		backing.sung = ui.NewMemo(func() float32 { return size(font.sung.Get()) })
	}
	ui.Show(func() bool { return state.Get() == lyricLineActive }, func() {
		karaokeText(store, theme, line.BgWords, voice, state, key.audience, backing, 0.7)
	})
}
