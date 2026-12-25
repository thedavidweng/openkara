package stage

import (
	"hash/fnv"
	"image"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// The lyric video is for those who watch rather than sing: each word comes
// in as it is sung, over the moving colors of the cover. Everything it paints
// follows from where playback is, so a seek or AirPlay shows the same picture.

// videoComposition is how the words of a line are set.
type videoComposition int

const (
	// videoScatter sets words loosely, each a little off its place.
	videoScatter videoComposition = iota
	// videoStairs steps the rows to the right, from alternate sides.
	videoStairs
	// videoSlant tilts the whole line, its last row larger.
	videoSlant
	// videoImpact is a few words as large as they fit.
	videoImpact
)

const (
	// videoLead is how long before it is sung a word starts to come in.
	videoLead = 60
	// videoExit is how long a line takes to leave.
	videoExit = 160
	// videoStagger parts the words of a line without word times.
	videoStagger = 110
)

// videoWord is a word on the stage: its place from the middle of its line's
// area, in units of the font size, and how it is turned and sized.
type videoWord struct {
	text         string
	start, end   int64
	width        float32
	x, y         float32
	turn, scale  float32
	fromX, fromY float32
	strong       bool
}

type videoLine struct {
	words       []videoWord
	composition videoComposition
	fontSize    float32
	voice       style.Color
}

// videoVerse is the lines sung together, shown from show to hide.
type videoVerse struct {
	lines      []videoLine
	text       string
	show, hide int64
}

func textSeed(text string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(strings.Join(strings.Fields(text), " "))))
	return h.Sum32()
}

// seeded is a number from -1 to 1 that is always the same for seed and i.
func seeded(seed uint32, i int) float32 {
	x := math.Sin(float64(seed%100003)*0.37+float64(i)*12.9898) * 43758.5453
	return float32((x-math.Floor(x))*2 - 1)
}

// videoCompositionOf sets a repeated line, as in a chorus, the same way each
// time, and no other line as the one before it.
func videoCompositionOf(text string, words int, previousText string, previous videoComposition) videoComposition {
	if words <= 3 && len([]rune(text)) <= 18 {
		return videoImpact
	}
	c := videoComposition(textSeed(text) % 3)
	if c == previous && textSeed(text) != textSeed(previousText) {
		c = (c + 1) % 3
	}
	return c
}

// videoWordsOf is the words of a line with their times. Syllables of a word
// come in together. A line without word times brings its words in quickly.
func videoWordsOf(line model.LyricLine, end int64) []videoWord {
	source := line.Words
	if len(source) == 0 {
		source = line.BgWords
	}
	var words []videoWord
	for i, word := range source {
		text := displayWordText(word.Text)
		if text == "" {
			continue
		}
		if i > 0 && len(words) > 0 && joinedSyllables(source[i-1], word) {
			last := &words[len(words)-1]
			last.text, last.end = last.text+text, int64(word.EndMS)
			continue
		}
		words = append(words, videoWord{text: text, start: int64(word.TimeMS), end: int64(word.EndMS)})
	}
	if len(words) > 0 {
		return words
	}
	fields := strings.Fields(line.Text)
	step := min(videoStagger, (end-int64(line.TimeMS))/int64(2*max(1, len(fields))))
	for i, text := range fields {
		start := int64(line.TimeMS) + int64(i)*step
		words = append(words, videoWord{text: text, start: start, end: start + step})
	}
	return words
}

// noRowStart is what Japanese and Chinese do not start a row with.
const noRowStart = "ーぁぃぅぇぉっゃゅょァィゥェォッャュョ、。，．！？・」』）!?,."

func firstRune(text string) string {
	_, n := utf8.DecodeRuneInString(text)
	return text[:n]
}

// videoRows splits words into rows of about the same width.
func videoRows(words []videoWord, gap float32, rows int) [][]videoWord {
	total := float32(0)
	for _, word := range words {
		total += word.width + gap
	}
	var out [][]videoWord
	from, used := 0, float32(0)
	for i, word := range words {
		used += word.width + gap
		if len(out) < rows-1 && i+1 < len(words) && !strings.ContainsAny(firstRune(words[i+1].text), noRowStart) && used+words[i+1].width/2 >= total*float32(len(out)+1)/float32(rows) {
			out = append(out, words[from:i+1])
			from = i + 1
		}
	}
	return append(out, words[from:])
}

// compose places the words of a line, whose widths are in units of the font
// size, around the middle of an area, at the font size that fits it.
func (l *videoLine) compose(seed uint32, area ui.Size) {
	const rowHeight = 1.3
	total, gap := float32(0), float32(0.34)
	for i, word := range l.words {
		total += word.width
		// Chinese and Japanese words follow each other closely.
		if i > 0 && len(word.text) > len([]rune(word.text)) && len(l.words[i-1].text) > len([]rune(l.words[i-1].text)) {
			gap = 0.12
		}
	}
	total += gap * float32(len(l.words)-1)
	// The more rows, the larger the words, until they fill the height.
	rows := int(math.Round(math.Sqrt(float64(total * area.Height / (rowHeight * area.Width)))))
	rows = max(1, min(rows, len(l.words), 4))
	if l.composition == videoStairs {
		rows = max(rows, min(2, len(l.words)))
	}
	at := 0
	split := videoRows(l.words, gap, rows)
	var left, right, top, bottom float32
	for r, row := range split {
		size := float32(1)
		if l.composition == videoSlant && r == len(split)-1 && len(split) > 1 {
			size = 1.3
		}
		width := -gap * size
		for _, word := range row {
			width += (word.width + gap) * size
		}
		x := -width / 2
		if l.composition == videoStairs {
			x += (float32(r) - float32(len(split)-1)/2) * 1.1
		}
		y := (float32(r) - float32(len(split)-1)/2) * rowHeight
		for range row {
			word := &l.words[at]
			word.x, word.y, word.scale = x+word.width*size/2, y, size
			word.strong = size > 1
			x += (word.width + gap) * size
			word.fromY = 0.7
			switch l.composition {
			case videoScatter:
				word.y += seeded(seed, at) * 0.13
				word.turn = seeded(seed, at+50) * 3.5
				word.scale = 1 + seeded(seed, at+100)*0.07
				word.fromX = seeded(seed, at+150) * 0.6
			case videoStairs:
				word.fromX, word.fromY = pick(r%2 == 0, float32(-1.4), 1.4), 0
			}
			left, right = min(left, word.x-word.width*size/2), max(right, word.x+word.width*size/2)
			top, bottom = min(top, word.y-rowHeight/2*size), max(bottom, word.y+rowHeight/2*size)
			at++
		}
	}
	// Steps and scattered words lean to a side: put their middle in the middle.
	for i := range l.words {
		l.words[i].x -= (left + right) / 2
		l.words[i].y -= (top + bottom) / 2
	}
	// Room for the tilt, the drift, and a word that overshoots.
	l.fontSize = min(area.Width*0.82/max(right-left, 0.1), area.Height*0.8/max(bottom-top, 0.1), area.Height*0.34)
}

const videoSlantTurn = float32(-5)

func videoTextAttrs(fontSize float32) style.Attr {
	return style.Of(style.FontSize(fontSize), style.FontWeight(style.Black), style.LetterSpacing(-0.02*fontSize), style.LineHeight(1), style.NoWrap(true))
}

func (s *lyricsSurface) videoVerses(lines []model.LyricLine, size ui.Size) []videoVerse {
	const measure = float32(100)
	turns := singerTurns(lines)
	duet := slices.Contains(turns, true)
	var out []videoVerse
	previous, previousText := videoComposition(-1), ""
	for _, verse := range newLyricVerses(lines, s.timeline) {
		if verse.pause {
			continue
		}
		show := videoVerse{show: verse.start - videoLead, hide: verse.end + 1200}
		area := ui.Size{Width: size.Width, Height: size.Height / float32(verse.last-verse.first+1)}
		for _, row := range s.timeline.rows[verse.first : verse.last+1] {
			line := lines[row.line]
			words := videoWordsOf(line, row.end)
			for i := range words {
				words[i].width = ui.Current().ShapeText(words[i].text, videoTextAttrs(measure), 0).Width / measure
			}
			placed := videoLine{words: words, composition: videoCompositionOf(line.Text, len(words), previousText, previous), voice: lyricVoiceOf(s.theme, line.Agent, duet, true).color}
			placed.compose(textSeed(line.Text), area)
			previous, previousText = placed.composition, line.Text
			show.lines = append(show.lines, placed)
			show.text = strings.TrimSpace(show.text + "\n" + line.Text)
		}
		if n := len(out); n > 0 {
			out[n-1].hide = min(out[n-1].hide, show.show-videoExit*2/3)
		}
		out = append(out, show)
	}
	return out
}

// videoClock is where playback is between two reports of it.
type videoClock struct {
	reported int64
	at       time.Time
}

func (c *videoClock) now(p *ui.Painter, store *appstate.Store) float64 {
	position, now := int64(store.PlaybackPositionMS.Peek())+store.LyricsOffsetMs.Peek(), p.Now()
	if position != c.reported || c.at.IsZero() {
		c.reported, c.at = position, now
	}
	if store.Playback.Peek().State != model.PlaybackPlaying {
		return float64(position)
	}
	p.AnimationFrame()
	return float64(position) + min(50, float64(now.Sub(c.at))/float64(time.Millisecond))
}

// repaintWithPlayback paints el again whenever playback moves.
func repaintWithPlayback(store *appstate.Store, el ui.Element) {
	ui.Effect(func() {
		store.PlaybackPositionMS.Get()
		store.LyricsOffsetMs.Get()
		store.Playback.Get()
		el.Repaint()
	})
}

func (s *lyricsSurface) videoStage(lines []model.LyricLine) {
	accent := videoAccent(s.store)
	ui.DynamicOn(func() ui.Size { return s.stage.Size().Get() }, func(size ui.Size) {
		if size.Width <= 0 || size.Height <= 0 {
			return
		}
		verses := s.videoVerses(lines, size)
		current := ui.NewMemo(func() int {
			at := s.positionMS()
			return slices.IndexFunc(verses, func(v videoVerse) bool { return v.show <= at && at < v.hide })
		})
		clock := &videoClock{}
		canvas := fillViewport(ui.Box()).Role(ui.RoleImage).Label(func() string {
			if i := current.Get(); i >= 0 {
				return verses[i].text
			}
			return ""
		})
		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			at := clock.now(p, s.store)
			for _, row := range s.timeline.rows {
				if row.line < 0 {
					s.paintVideoTitle(p, r, at, row, accent.Peek())
				}
			}
			for _, verse := range verses {
				if at >= float64(verse.show) && at < float64(verse.hide+videoExit) {
					verse.paint(p, r, at, accent.Peek())
				}
			}
		})
		repaintWithPlayback(s.store, canvas)
	})
}

// paintVideoTitle names the song during a break, once the last line has left.
func (s *lyricsSurface) paintVideoTitle(p *ui.Painter, r ui.Rect, at float64, pause lyricRow, accent style.Color) {
	song := s.store.CurrentSong.Peek()
	from, until := float64(pause.start), float64(pause.end)-300
	if pause.start > 0 {
		from += 1200 + videoExit
	}
	if song == nil || at < from || at >= until {
		return
	}
	alpha := float32(clamp01((at-from)/600) * clamp01((until-at)/500))
	y := r.Y + r.H*0.42
	for i, text := range []string{stringOr(song.Title, ""), stringOr(song.Artist, "")} {
		if text == "" {
			continue
		}
		fontSize := r.H * pick(i == 0, float32(0.13), 0.05)
		shaped := p.ShapeText(text, videoTextAttrs(fontSize), 0)
		if wide := shaped.Width / (r.W * 0.84); wide > 1 {
			fontSize /= wide
			shaped = p.ShapeText(text, videoTextAttrs(fontSize), 0)
		}
		p.Text(shaped, r.X+(r.W-shaped.Width)/2, y-fontSize/2, pick(i == 0, style.Hex("#ffffff"), accent).Alpha(alpha))
		y += r.H * 0.13
	}
}

// about turns, in degrees, and scales around a point, then moves by dx, dy.
func about(x, y, turn, scale, dx, dy float32) ui.Matrix {
	sin, cos := math.Sincos(float64(turn) * math.Pi / 180)
	a, b := float32(cos)*scale, float32(sin)*scale
	return ui.Matrix{A: a, B: b, C: -b, D: a, X: x - a*x + b*y + dx, Y: y - b*x - a*y + dy}
}

// videoSpring goes from 0 to 1 and settles after going a little past it.
func videoSpring(seconds float64) float32 {
	if seconds <= 0 {
		return 0
	}
	return float32(1 - math.Exp(-9*seconds)*math.Cos(11*seconds))
}

func (v videoVerse) paint(p *ui.Painter, r ui.Rect, at float64, accent style.Color) {
	still := p.ReduceMotion()
	leaving := float32(clamp01((at - float64(v.hide)) / videoExit))
	alpha := 1 - leaving
	// The camera moves in slowly, and through the line as it leaves.
	zoom := 1 + 0.05*float32(clamp01((at-float64(v.show))/8000)) + 0.18*leaving*leaving
	if still {
		zoom = 1
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	p.Transform(about(cx, cy, 0, zoom, 0, 0), func() {
		height := r.H / float32(len(v.lines))
		for i, line := range v.lines {
			color := pick(line.voice.IsSet(), line.voice, accent)
			ly := r.Y + height*(float32(i)+0.5)
			turn := pick(line.composition == videoSlant, videoSlantTurn, 0)
			p.Transform(about(cx, ly, turn, 1, 0, 0), func() {
				for j := range line.words {
					line.paintWord(p, j, cx, ly, at, alpha, color, still)
				}
			})
		}
	})
}

func (l videoLine) paintWord(p *ui.Painter, i int, cx, cy float32, at float64, alpha float32, accent style.Color, still bool) {
	word := l.words[i]
	since := (at - float64(word.start) + videoLead) / 1000
	if since <= 0 {
		return
	}
	f := l.fontSize
	x, y := cx+word.x*f, cy+word.y*f
	enter := videoSpring(since)
	scale := word.scale * (0.6 + 0.4*enter)
	if l.composition == videoImpact {
		scale = word.scale * (1.7 - 0.7*enter)
	}
	dx, dy := word.fromX*f*(1-enter), word.fromY*f*(1-enter)
	dy += float32(math.Sin(at/1400+float64(i)*1.7)) * f * 0.025
	if still {
		scale, dx, dy = word.scale, 0, 0
	}
	alpha *= float32(clamp01(since / 0.12))
	// A word glows while it is sung, then cools to white.
	heat := float32(1 - clamp01((at-float64(word.end))/500))
	color := style.Hex("#ffffff").Mix(accent, heat)
	if word.strong || l.voice.IsSet() {
		color = style.Hex("#ffffff").Mix(accent, 0.65+0.35*heat)
	}
	shaped := p.ShapeText(word.text, videoTextAttrs(f), 0)
	p.Transform(about(x, y, word.turn, scale, dx, dy), func() {
		if heat > 0 {
			w, h := shaped.Width+f*1.6, f*2.4
			p.FillRadialGradient(ui.Rect{X: x - w/2, Y: y - h/2, W: w, H: h}, ui.RadialGradient{
				Stops: []ui.GradientStop{{Color: accent.Alpha(0.34 * heat * alpha)}, {Color: accent.Alpha(0), At: 1}}, Radius: h / 2,
			}, 0)
		}
		p.Text(shaped, x-shaped.Width/2, y-f/2, color.Alpha(alpha))
	})
	if i == len(l.words)-1 && !still {
		paintVideoSparks(p, x, y, shaped.Width*scale/2, f, since, accent.Alpha(alpha), textSeed(word.text))
	}
}

// paintVideoSparks throws sparks off the last word of a line.
func paintVideoSparks(p *ui.Painter, x, y, reach, fontSize float32, since float64, color style.Color, seed uint32) {
	const life = 0.9
	if since >= life {
		return
	}
	t := float32(since / life)
	out := 1 - (1-t)*(1-t)
	for i := range 18 {
		angle := float64(i)/18*2*math.Pi + float64(seeded(seed, i))*0.3
		far := fontSize * (0.5 + 0.9*(1+seeded(seed, i+30))/2) * out
		side := fontSize * 0.07 * (1 - t) * (1.2 + seeded(seed, i+60)*0.6)
		px := x + float32(math.Cos(angle))*(reach+far)
		py := y + float32(math.Sin(angle))*(fontSize*0.5+far)
		p.Fill(ui.Rect{X: px - side/2, Y: py - side/2, W: side, H: side}, color.Alpha(1-t), side/2)
	}
}

// ambientPixelsOf is the blurred cover of the song playing, once it is ready.
func ambientPixelsOf(store *appstate.Store) *image.RGBA {
	song := store.CurrentSong.Peek()
	if song == nil {
		return nil
	}
	// The AirPlay mirror has no library and paints on a thread of its own: it
	// only reads what the app has loaded.
	if store.Services != nil && store.Services.Library != nil {
		ambientCoverBitmap(store, song)
	}
	return cachedAmbientPixels(ambientKey(song))
}

// videoCover follows the blurred cover. It looks again each second, as
// covers load in the background.
func videoCover(store *appstate.Store) *ui.Memo[*image.RGBA] {
	second := ui.NewMemo(func() uint64 { return store.PlaybackPositionMS.Get() / 1000 })
	return ui.NewMemo(func() *image.RGBA {
		second.Get()
		store.CurrentSong.Get()
		return ambientPixelsOf(store)
	})
}

func videoAccent(store *appstate.Store) *ui.Memo[style.Color] {
	cover := videoCover(store)
	return ui.NewMemo(func() style.Color { return coverAccent(cover.Get()) })
}

// coverAccent is the most vivid color of a cover, made bright enough to read
// on a dark stage. A gray cover gives the theme's.
func coverAccent(cover *image.RGBA) style.Color {
	if cover == nil {
		return audienceTheme.Accent
	}
	best, chroma := [3]float64{}, 0.0
	for i := 0; i+3 < len(cover.Pix); i += 4 {
		c := [3]float64{float64(cover.Pix[i]), float64(cover.Pix[i+1]), float64(cover.Pix[i+2])}
		if d := max(c[0], c[1], c[2]) - min(c[0], c[1], c[2]); d > chroma {
			best, chroma = c, d
		}
	}
	if chroma < 24 {
		return audienceTheme.Accent
	}
	low := min(best[0], best[1], best[2])
	channel := func(v float64) uint8 { return uint8(math.Round(90 + 165*(v-low)/chroma)) }
	return style.RGB(channel(best[0]), channel(best[1]), channel(best[2]))
}

// coverShade is how much black over a cover leaves it dark enough for white
// words, whether the cover is black or white.
func coverShade(cover *image.RGBA) float32 {
	sum := 0.0
	for i := 0; i+3 < len(cover.Pix); i += 4 {
		sum += 0.2126*float64(cover.Pix[i]) + 0.7152*float64(cover.Pix[i+1]) + 0.0722*float64(cover.Pix[i+2])
	}
	mean := sum / float64(len(cover.Pix)/4)
	return float32(1 - min(0.6, 42/max(mean, 1)))
}

// lyricVideoBackdrop is the cover's colors, slowly turning, with dust that
// rises through them.
func lyricVideoBackdrop(store *appstate.Store) {
	cover := videoCover(store)
	ui.DynamicOn(cover.Get, func(pixels *image.RGBA) {
		accent := coverAccent(pixels)
		var bitmap *ui.Bitmap
		shade := float32(0)
		if pixels != nil {
			bitmap, shade = ui.NewBitmap(pixels), coverShade(pixels)
		}
		clock := &videoClock{}
		canvas := fillViewport(ui.Box()).Style(style.Overflow(style.Clip), ui.Animate(ambienceFade), style.Enter(style.Opacity(0)), style.Exit(style.Opacity(0)))
		canvas.Draw(func(p *ui.Painter, r ui.Rect) {
			t := clock.now(p, store) / 1000
			if p.ReduceMotion() {
				t = 0
			}
			wave := func(period, phase float64) float32 { return float32(math.Sin(t/period*2*math.Pi + phase)) }
			if bitmap != nil {
				// Turning, it still covers the corners.
				side := float32(math.Hypot(float64(r.W), float64(r.H))) * 1.25
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				p.Transform(about(cx, cy, float32(math.Mod(t*2.4, 360)), 1+0.08*wave(23, 0), r.W*0.05*wave(31, 1), r.H*0.05*wave(27, 2)), func() {
					p.Image(bitmap, ui.Rect{X: cx - side/2, Y: cy - side/2, W: side, H: side}, ui.Cover)
				})
			}
			p.Fill(r, style.Hex("#000000").Alpha(shade), 0)
			for i := range 3 {
				phase := float64(i) * 2.1
				radius := r.H * (0.55 + 0.1*wave(17+float64(i)*5, phase))
				p.FillRadialGradient(r, ui.RadialGradient{
					Stops:  []ui.GradientStop{{Color: accent.Alpha(0.26)}, {Color: accent.Alpha(0), At: 1}},
					Center: ui.Point{X: 0.5 + 0.42*wave(37+float64(i)*7, phase), Y: 0.5 + 0.4*wave(29+float64(i)*9, phase+1)}, Radius: radius,
				}, 0)
			}
			for i := range 36 {
				speed := 0.018 + 0.014*float64(1+seeded(7, i))
				rise := math.Mod(t*speed+float64(1+seeded(11, i))/2, 1)
				size := r.H * (0.002 + 0.002*(1+seeded(13, i)))
				x := r.X + r.W*((1+seeded(17, i))/2+0.012*wave(9, float64(i)))
				fade := float32(math.Sin(rise * math.Pi))
				p.Fill(ui.Rect{X: x, Y: r.Y + r.H*(1-float32(rise)), W: size, H: size}, style.Hex("#ffffff").Alpha(0.35*fade), size/2)
			}
		})
		repaintWithPlayback(store, canvas)
	})
}
