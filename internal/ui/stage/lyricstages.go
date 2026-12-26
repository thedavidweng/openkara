package stage

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	// lyricScreenLines is how many lines share one half of the karaoke stage.
	lyricScreenLines = 2
	// lyricReadAheadMS is how long before its first word a screen comes back
	// after a break.
	lyricReadAheadMS = int64(4000)
	// lyricLingerMS is how long a screen stays once sung when none replaces it.
	lyricLingerMS = int64(1000)
	// lyricCueMS is how long the cue bar takes to reach the first word, and
	// lyricCuePauseMS the shortest silence that shows one.
	lyricCueMS      = int64(2000)
	lyricCuePauseMS = int64(2000)
)

// lyricScreen is the timeline rows from first to last, which the karaoke
// stage shows together in one half of it.
type lyricScreen struct {
	first, last int
	half        int
	// show and hide are when it is on the stage, start and end when it is sung.
	show, hide, start, end int64
	// cue is whether the singing resumes with it after a silence.
	cue bool
}

// lyricBreakSpan is a stretch without singing, until the next screen shows.
type lyricBreakSpan struct{ start, end int64 }

type lyricScreens struct {
	screens []lyricScreen
	breaks  []lyricBreakSpan
}

// newLyricScreens deals the lines out to the two halves of the stage by
// turns: while one half is sung, the other already shows what comes next.
func newLyricScreens(lines []model.LyricLine, timeline lyricTimeline) lyricScreens {
	var out lyricScreens
	turns := singerTurns(lines)
	// open is whether the last screen can take more lines, and resumed the
	// index of the first screen since the last break.
	open, resumed := false, 0
	breakStart := int64(-1)
	for first := 0; first < len(timeline.rows); {
		row := timeline.rows[first]
		last := row.last
		if row.line < 0 {
			breakStart, open, resumed = row.start, false, len(out.screens)
			first = last + 1
			continue
		}
		group := lyricScreen{first: first, last: last, start: row.start, end: row.end}
		turn, blank := false, true
		for _, r := range timeline.rows[first : last+1] {
			if r.line < 0 {
				continue
			}
			group.start, group.end = min(group.start, r.start), max(group.end, r.end)
			turn = turn || turns[r.line]
			blank = blank && strings.TrimSpace(lines[r.line].Text) == ""
		}
		first = last + 1
		if blank {
			open = false
			continue
		}
		n := len(out.screens)
		if open && !turn && group.last-out.screens[n-1].first < lyricScreenLines {
			out.screens[n-1].last, out.screens[n-1].end = group.last, max(out.screens[n-1].end, group.end)
			continue
		}
		group.half = (n - resumed) % 2
		group.hide = lyricNoEnd
		switch {
		case n == resumed:
			group.cue = group.start >= lyricCuePauseMS
			if breakStart >= 0 {
				group.show = max(breakStart, group.start-lyricReadAheadMS)
				out.breaks = append(out.breaks, lyricBreakSpan{start: breakStart, end: group.show})
			}
			for i := max(0, n-2); i < n; i++ {
				out.screens[i].hide = min(out.screens[i].hide, max(out.screens[i].end, min(out.screens[i].end+lyricLingerMS, group.show)))
			}
		case n == resumed+1:
			group.show = out.screens[n-1].show
			group.cue = group.start-out.screens[n-1].end >= lyricCuePauseMS
		default:
			// It takes the place of the screen before the last as the last
			// line of the other half starts, so both are never swapped at once.
			before := &out.screens[n-2]
			group.show = min(group.start, max(before.end, timeline.rows[out.screens[n-1].last].start))
			group.cue = group.start-out.screens[n-1].end >= lyricCuePauseMS
			before.hide = group.show
		}
		out.screens = append(out.screens, group)
		open = true
	}
	return out
}

// screenAt is the screen that half of the stage shows, or -1.
func (s lyricScreens) screenAt(half int, positionMS int64) int {
	for i := len(s.screens) - 1; i >= 0; i-- {
		if screen := s.screens[i]; screen.half == half && screen.show <= positionMS && positionMS < screen.hide {
			return i
		}
	}
	return -1
}

func (s lyricScreens) breakAt(positionMS int64) int {
	return slices.IndexFunc(s.breaks, func(b lyricBreakSpan) bool { return b.start <= positionMS && positionMS < b.end })
}

// lyricVerse is the lines the line-by-line stage shows at once: those sung
// together, or a break when it has none.
type lyricVerse struct {
	first, last int
	start, end  int64
	pause       bool
}

func newLyricVerses(lines []model.LyricLine, timeline lyricTimeline) []lyricVerse {
	var verses []lyricVerse
	for first := 0; first < len(timeline.rows); first = timeline.rows[first].last + 1 {
		row := timeline.rows[first]
		verse := lyricVerse{first: first, last: row.last, start: row.start, end: row.end, pause: row.line < 0}
		blank := !verse.pause
		for _, r := range timeline.rows[first : row.last+1] {
			verse.start, verse.end = min(verse.start, r.start), max(verse.end, r.end)
			blank = blank && strings.TrimSpace(lines[r.line].Text) == ""
		}
		if !blank {
			verses = append(verses, verse)
		}
	}
	return verses
}

// verseAt is the verse being sung or, once it has been, the next one.
func verseAt(verses []lyricVerse, positionMS int64) int {
	at := 0
	for i, verse := range verses {
		if verse.start <= positionMS || i > 0 && verses[i-1].end <= positionMS {
			at = i
		}
	}
	return at
}

// lyricTextLook is how the words of a line show on the karaoke and
// line-by-line stages.
type lyricTextLook struct {
	fontSize, romanSize float32
	weight              style.Weight
	unsung, sung        style.Color
	// pop swells each word while it is sung.
	pop bool
}

func (l lyricTextLook) attrs() style.Attr {
	return style.Of(karaokeTextAttrs(l.fontSize), style.FontWeight(l.weight))
}

func (l lyricTextLook) scaled(k float32) lyricTextLook {
	l.fontSize, l.romanSize = l.fontSize*k, l.romanSize*k
	return l
}

func (s *lyricsSurface) sungColor(voice lyricVoice) style.Color {
	if voice.color.IsSet() {
		return voice.color
	}
	return pick(s.key.audience, audienceTheme, s.theme).Accent
}

func (s *lyricsSurface) unsungColor() style.Color {
	return lyricStateColorFor(s.theme, lyricLineActive, s.key.audience)
}

// lyricWordGlide moves a word as it is sung.
var lyricWordGlide = &ui.Transition{Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 320 * time.Millisecond, Bounce: 0.25}}, Pose: true}

// lyricScreenFade is how one screen or verse gives way to the next: the old
// one goes first, as two in the same place cannot be read.
var lyricScreenFade = &ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut}, ExitDuration: 100 * time.Millisecond, ExitEase: ui.EaseIn, AfterExits: true}

// lyricStageMaxWidth keeps a line short enough to read at a glance.
const lyricStageMaxWidth = float32(1100)

func (s *lyricsSurface) stageWidth(width float32) float32 {
	return max(1, min(width-80, pick(s.key.audience, width, lyricStageMaxWidth)))
}

// karaokeStage shows the lyrics as karaoke machines do: two groups of lines
// that hold still, and trade places with the next ones once sung.
func (s *lyricsSurface) karaokeStage(lines []model.LyricLine) {
	screens := newLyricScreens(lines, s.timeline)
	turns := singerTurns(lines)
	base := lyricFontSizeForStep(s.key.fontStep, s.key.audience) * pick(s.key.audience, float32(1), 1.25)
	ui.DynamicOn(func() ui.Size { return s.stage.Size().Get() }, func(size ui.Size) {
		if size.Width <= 0 || size.Height <= 0 {
			return
		}
		width := s.stageWidth(size.Width)
		// One size for the whole song: the longest screen decides it.
		look := lyricTextLook{fontSize: base, romanSize: base * 0.5, weight: style.Bold}
		k := float32(1)
		for _, screen := range screens.screens {
			k = min(k, s.fit(lines, screen.first, screen.last, look, width, size.Height/2-base*0.5))
		}
		look = look.scaled(k)
		for half := range 2 {
			ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Height(size.Height/2), pick(half == 0, style.Top(0), style.Bottom(0))).Children(func() {
				current := ui.NewMemo(func() int { return screens.screenAt(half, s.positionMS()) })
				ui.DynamicOn(current.Get, func(index int) {
					if index < 0 {
						return
					}
					screen := screens.screens[index]
					// Both halves keep to the middle, so a short one leaves no hole there.
					fadingLayer().Style(style.Align(style.Center), style.Justify(pick(half == 0, style.End, style.Start)), style.Gap(look.fontSize*0.2), style.PaddingY(look.fontSize*0.2)).Children(func() {
						for i := screen.first; i <= screen.last; i++ {
							cue := int64(-1)
							if screen.cue && i == screen.first {
								cue = screen.start
							}
							s.stageLine(lines, i, turns, look, width, cue)
						}
					})
				})
			})
		}
	})
	pause := ui.NewMemo(func() int { return screens.breakAt(s.positionMS()) })
	ui.DynamicOn(pause.Get, func(index int) {
		if index < 0 {
			return
		}
		fadingLayer().Style(style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			s.breakBar(base, func() bool { return true }, screens.breaks[index].start, screens.breaks[index].end)
		})
	})
}

// lineByLineStage shows only the line being sung, large in the middle, its
// words swelling one by one, with the next line small below it.
func (s *lyricsSurface) lineByLineStage(lines []model.LyricLine) {
	verses := newLyricVerses(lines, s.timeline)
	if len(verses) == 0 {
		return
	}
	turns := singerTurns(lines)
	base := lyricFontSizeForStep(s.key.fontStep, s.key.audience) * pick(s.key.audience, float32(1.3), 1.7)
	current := ui.NewMemo(func() int { return verseAt(verses, s.positionMS()) })
	const nextShare = float32(0.28)
	ui.DynamicOn(func() ui.Size { return s.stage.Size().Get() }, func(size ui.Size) {
		if size.Width <= 0 || size.Height <= 0 {
			return
		}
		width := s.stageWidth(size.Width)
		ui.DynamicOn(current.Get, func(index int) {
			verse := verses[index]
			fadingLayer().Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(size.Height*(1-nextShare)), style.Align(style.Center), style.Justify(style.Center), style.Gap(base*0.3), style.PaddingTop(size.Height*nextShare/2)).Children(func() {
					if verse.pause {
						s.breakBar(base, func() bool { return true }, verse.start, verse.end)
						return
					}
					look := lyricTextLook{fontSize: base, romanSize: base * 0.45, weight: style.Bold, pop: true}
					look = look.scaled(s.fit(lines, verse.first, verse.last, look, width, size.Height*(1-1.5*nextShare)))
					for i := verse.first; i <= verse.last; i++ {
						s.stageLine(lines, i, turns, look, width, -1)
					}
				})
				next := index + 1
				for next < len(verses) && verses[next].pause {
					next++
				}
				if next == len(verses) {
					return
				}
				ui.Column().Style(style.Width(style.Fill), style.Height(size.Height*nextShare), style.Align(style.Center), style.Overflow(style.Clip), style.Gap(4)).Children(func() {
					for i := verses[next].first; i <= verses[next].last; i++ {
						ui.Text(lines[s.timeline.rows[i].line].Text).Style(style.MaxWidth(width), style.TextAlign(style.Center), style.FontSize(base*0.5), style.FontWeight(style.Medium), style.LineHeight(lyricLineHeight), style.TextColor(s.unsungColor().Alpha(0.66)))
					}
				})
			})
		})
	})
}

// fadingLayer fills its parent, and fades as it comes and goes.
func fadingLayer() ui.Element {
	return fillViewport(ui.Column()).Style(ui.Animate(lyricScreenFade), style.Enter(style.Opacity(0)), style.Exit(style.Opacity(0)))
}

// fit is how much smaller the lines must be to stay within height, at most
// by half. Long lines wrap, so their height is measured at each size.
func (s *lyricsSurface) fit(lines []model.LyricLine, first, last int, look lyricTextLook, width, height float32) float32 {
	for k := float32(1); k > 0.5; k -= 0.1 {
		at, used := look.scaled(k), float32(0)
		for i := first; i <= last; i++ {
			line := lines[s.timeline.rows[i].line]
			rows := func(text string, look lyricTextLook) float32 {
				return float32(len(ui.Current().ShapeText(text, look.attrs(), width).Lines))
			}
			wrapped := rows(line.Text, at)
			used += wrapped*at.fontSize*lyricLineHeight + at.fontSize*0.3
			if s.key.roman && effectiveRoman(line, s.timeline.rows[i].line, s.key) != nil {
				used += wrapped * at.romanSize * lyricLineHeight
			}
			if backing := karaokeWordsDisplayText(line.BgWords); backing != "" {
				used += rows(backing, at.scaled(0.6)) * at.fontSize * 0.6 * lyricLineHeight
			}
		}
		if used <= height {
			return k
		}
	}
	return 0.5
}

// stageLine is one line with its pronunciation and backing vocals. A cue
// at or after 0 shows a bar that reaches its first word at that time.
func (s *lyricsSurface) stageLine(lines []model.LyricLine, index int, turns []bool, look lyricTextLook, width float32, cue int64) {
	row := s.timeline.rows[index]
	line := lines[row.line]
	voice := lyricVoiceOf(s.theme, line.Agent, slices.Contains(turns, true), s.key.audience)
	look.unsung, look.sung = s.unsungColor(), s.sungColor(voice)
	if look.pop {
		look.unsung = look.unsung.Alpha(0.5)
		if !voice.color.IsSet() {
			look.sung = s.unsungColor()
		}
	}
	if len(line.Words) == 0 && sameLyricText(karaokeWordsDisplayText(line.BgWords), line.Text) {
		line.Words, line.BgWords = line.BgWords, nil
	}
	var roman *string
	if s.key.roman {
		roman = effectiveRoman(line, row.line, s.key)
	}
	ui.Column().Role(ui.RoleButton).Label(line.Text).Style(style.Align(style.Center), style.MaxWidth(width), style.Cursor(style.CursorPointer)).OnClick(func() {
		seekTo(s.store, uint64(max(0, int64(line.TimeMS)-s.store.LyricsOffsetMs.Peek())))
	}).Children(func() {
		if turns[row.line] {
			LyricSingerBadge(s.store, line.Agent, look.sung)
		}
		var text ui.Element
		if len(line.Words) > 0 {
			var romans []*string
			if s.key.roman {
				lineRoman := ""
				if roman != nil {
					lineRoman = *roman
				}
				romans = lyricengine.ResolveWordRomans(line.Words, lineRoman)
			}
			text = s.stageWords(line.Words, romans, look)
			if romans != nil {
				roman = nil
			}
		} else {
			// Without word times the line changes color as a whole.
			sung := ui.NewMemo(func() bool { return s.positionMS() >= row.start })
			text = ui.Text(line.Text).Style(style.TextAlign(style.Center), look.attrs(), style.TextColor(func() style.Color { return pick(sung.Get(), look.sung, look.unsung) }))
		}
		if cue >= 0 {
			s.cueBar(text, cue, look)
		}
		if roman != nil {
			ui.Text(*roman).Style(style.TextAlign(style.Center), centeredRomanTextAttrs(look.romanSize), style.NoWrap(false), style.TextColor(look.unsung.Alpha(0.65)))
		}
		if karaokeWordsDisplayText(line.BgWords) != "" {
			backing := look.scaled(0.6)
			backing.unsung, backing.sung = look.unsung.Alpha(0.7), look.sung.Alpha(0.85)
			s.stageWords(line.BgWords, nil, backing)
		}
	})
}

// cueBar slides into the first word over the last two seconds before it.
func (s *lyricsSurface) cueBar(text ui.Element, at int64, look lyricTextLook) {
	left := func() int64 { return at - s.positionMS() }
	visible := ui.NewMemo(func() bool { l := left(); return l > 0 && l <= lyricCueMS })
	ui.Watch(visible.Get, func(on, _ bool) {
		if !on {
			text.DrawOver(nil)
			return
		}
		text.DrawOver(func(p *ui.Painter, r ui.Rect) {
			position := int64(s.store.PlaybackPositionMS.Peek()) + s.store.LyricsOffsetMs.Peek()
			remaining := float32(at-position) / float32(lyricCueMS)
			w, h := look.fontSize*0.7, look.fontSize*0.7
			p.Fill(ui.Rect{X: r.X - w - remaining*look.fontSize*3, Y: r.Y + (look.fontSize*lyricLineHeight-h)/2, W: w, H: h}, look.sung.Alpha(min(1, (1-remaining)*4)), look.fontSize*0.12)
		})
		ui.Effect(func() { s.positionMS(); text.Repaint() })
	})
}

// stageWords is timed words whose color changes at a sharp edge that moves
// with the singing.
func (s *lyricsSurface) stageWords(words []model.LyricWord, romans []*string, look lyricTextLook) ui.Element {
	var sweeps []func()
	word := func(i int) {
		word := words[i]
		progress := func() float32 {
			return float32(wordProgress(word, int64(s.store.PlaybackPositionMS.Peek())+s.store.LyricsOffsetMs.Peek()))
		}
		sweep := func(el ui.Element, text string, attrs style.Attr, alpha float32) {
			// Each side of the edge is painted once, so no unsung color
			// shows around the sung letters.
			el.DrawOver(func(p *ui.Painter, r ui.Rect) {
				shaped, edge := p.ShapeText(text, attrs, 0), r.W*progress()
				if edge > 0 {
					p.Clip(ui.Rect{X: r.X, Y: r.Y, W: edge, H: r.H}, 0, func() { p.Text(shaped, r.X, r.Y, look.sung.Alpha(alpha)) })
				}
				if edge < r.W {
					p.Clip(ui.Rect{X: r.X + edge, Y: r.Y, W: r.W - edge, H: r.H}, 0, func() { p.Text(shaped, r.X, r.Y, look.unsung.Alpha(alpha)) })
				}
			})
			sweeps = append(sweeps, el.Repaint)
		}
		column := ui.Column().Style(style.Align(style.Center))
		if look.pop {
			singing := ui.NewMemo(func() bool {
				at := s.positionMS()
				return int64(word.TimeMS) <= at && at < int64(word.EndMS)
			})
			column.Style(ui.Animate(lyricWordGlide), style.Scale(func() float32 { return pick(singing.Get(), float32(1.04), 1) }))
		}
		column.Children(func() {
			text := displayWordText(word.Text)
			sweep(ui.Text(text).Style(look.attrs(), style.TextColor(style.Transparent)), text, look.attrs(), 1)
			if i < len(romans) && romans[i] != nil {
				if roman := lyricengine.VisibleRomanization(word.Text, romans[i]); roman != nil {
					attrs := centeredRomanTextAttrs(look.romanSize)
					sweep(ui.Text(*roman).Style(attrs, style.TextColor(style.Transparent)), *roman, attrs, 0.75)
				}
			}
		})
	}
	text := ui.RichText(func() {
		for from := 0; from < len(words); {
			to := from + 1
			for to < len(words) && joinedSyllables(words[to-1], words[to]) {
				to++
			}
			if to-from == 1 {
				word(from)
			} else {
				ui.Row().Style(style.Wrap(true), style.MaxWidth(style.Fill)).Children(func() {
					for i := from; i < to; i++ {
						word(i)
					}
				})
			}
			if to < len(words) {
				if gap := lyricengine.WordTokenGap(words[to-1], words[to]); gap != "" {
					ui.Text(gap)
				}
			}
			from = to
		}
	}).Style(style.TextAlign(style.Center), look.attrs())
	ui.Effect(func() {
		s.positionMS()
		for _, repaint := range sweeps {
			repaint()
		}
	})
	return text
}

// joinedSyllables is whether b continues the word of a, so that a line
// must not wrap between them. Chinese and Japanese wrap anywhere.
func joinedSyllables(a, b model.LyricWord) bool {
	if lyricengine.WordTokenGap(a, b) != "" {
		return false
	}
	end, _ := utf8.DecodeLastRuneInString(displayWordText(a.Text))
	start, _ := utf8.DecodeRuneInString(displayWordText(b.Text))
	return !unicode.In(end, unicode.Han, unicode.Hiragana, unicode.Katakana) && !unicode.In(start, unicode.Han, unicode.Hiragana, unicode.Katakana)
}
