package stage

import (
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	lyricengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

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

func lyricTextAttrs(fontSize float32, bold bool) style.Attr {
	if bold {
		return style.Of(karaokeTextAttrs(fontSize), style.FontWeight(style.Bold))
	}
	return karaokeTextAttrs(fontSize)
}

type karaokeSweepKey struct {
	words     *model.LyricWord
	wordCount int
	widthBits uint32
	fontBits  uint32
	bold      bool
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
	words     []model.LyricWord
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

var karaokeAlphaPool = sync.Pool{New: func() any {
	alphas := make([]float32, 0, 256)
	return &alphas
}}

func buildKaraokeSweepEntry(p *ui.Painter, width float32, words []model.LyricWord, text string, fontSize float32, bold bool, align style.Alignment) *karaokeSweepEntry {
	shaped := *p.ShapeText(text, lyricTextAttrs(fontSize, bold), width)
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
	glyphCount := 0
	for _, line := range shaped.Lines {
		glyphCount += len(line.Glyphs)
	}
	glyphs := make([]karaokeSweepGlyph, 0, glyphCount)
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
	entry := &karaokeSweepEntry{words: slices.Clone(words), ranges: ranges, geometry: geometry, glyphs: glyphs, runeCount: runeCount}
	entry.paint = func(p *ui.Painter, x, y float32, base style.Color, colorAt func(int) (style.Color, bool)) {
		p.TextColored(&shaped, x, y, base, colorAt)
	}
	return entry
}

func cachedKaraokeSweepEntry(p *ui.Painter, width float32, words []model.LyricWord, fontSize float32, bold bool, align style.Alignment) *karaokeSweepEntry {
	if len(words) == 0 {
		return nil
	}
	key := karaokeSweepKey{words: &words[0], wordCount: len(words), widthBits: math.Float32bits(width), fontBits: math.Float32bits(fontSize), bold: bold, align: align}
	valid := func(entry *karaokeSweepEntry) bool {
		return entry != nil && slices.Equal(entry.words, words)
	}
	karaokeSweepCache.Lock()
	if entry := karaokeSweepCache.items[key]; valid(entry) {
		karaokeSweepCache.Unlock()
		return entry
	}
	karaokeSweepCache.Unlock()

	text := karaokeWordsDisplayText(words)
	entry := buildKaraokeSweepEntry(p, width, words, text, fontSize, bold, align)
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

func paintKaraokeWordSweep(p *ui.Painter, r ui.Rect, base style.Color, words []model.LyricWord, positionMS int64, fontSize float32, bold bool, align style.Alignment) {
	if len(words) == 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	entry := cachedKaraokeSweepEntry(p, r.W, words, fontSize, bold, align)
	if entry == nil || entry.runeCount == 0 {
		return
	}

	alphasPtr := karaokeAlphaPool.Get().(*[]float32)
	if cap(*alphasPtr) < entry.runeCount {
		*alphasPtr = make([]float32, entry.runeCount)
	} else {
		*alphasPtr = (*alphasPtr)[:entry.runeCount]
	}
	alphas := *alphasPtr
	defer func() {
		*alphasPtr = alphas[:0]
		karaokeAlphaPool.Put(alphasPtr)
	}()
	for i := range alphas {
		alphas[i] = 0.4
	}

	var progressStack [256]float32
	progresses := progressStack[:0]
	if len(entry.ranges) <= len(progressStack) {
		progresses = progresses[:len(entry.ranges)]
	} else {
		progresses = make([]float32, len(entry.ranges))
	}
	for i, word := range entry.ranges {
		progresses[i] = float32(wordProgress(word.word, positionMS))
	}

	fade := fontSize * 1.22 * 0.5
	for _, glyph := range entry.glyphs {
		wordIndex := int(glyph.word)
		progress := progresses[wordIndex]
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
