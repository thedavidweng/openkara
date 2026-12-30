// Package align finds when each word of line-timed lyrics is sung, with models
// that run on this computer.
package align

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode"

	"github.com/thedavidweng/openkara/internal/audio"
)

type Line struct {
	Start, End time.Duration
	Text       string
}

// Word is a part of a line. The words of a line together are its text.
type Word struct {
	Start, End time.Duration
	Text       string
}

const (
	// A line starts up to some tenths of a second away from its timestamp.
	leadIn     = 600 * time.Millisecond
	leadOut    = 300 * time.Millisecond
	maxLine    = 30 * time.Second
	latinDelay = 24 * time.Millisecond  // how late ultrastar reports a letter
	latinTail  = 200 * time.Millisecond // how long the last letter sounds
	// The right lyrics score 0.55 to 0.8 on the median line, and other lyrics
	// at most 0.25. A single line varies more.
	minSongScore = 0.4
	minLineScore = 0.2
	// minModelShare is the share of the lines that makes a model worth its
	// download when another model times the rest.
	minModelShare = 0.1
)

var (
	ErrUnsupported = errors.New("no alignment model for the language of these lyrics")
	ErrMismatch    = errors.New("the lyrics do not match the audio")
)

type plan struct {
	lines   []Line
	units   [][]unit
	models  []*Model
	dialect dialect
}

func newPlan(lines []Line, languages []string) plan {
	p := plan{lines: lines, units: make([][]unit, len(lines)), models: make([]*Model, len(lines))}
	chinese := ""
	for _, language := range languages {
		if chinese == "" && slices.Contains([]string{"zh", "yue", "nan", "ja"}, language) {
			chinese = language
		}
	}
	switch chinese {
	case "yue":
		p.dialect = loadDialect("cantonese", "yue/", cantoneseSyllables)
	case "", "zh":
		p.dialect = loadDialect("mandarin", "zh/", mandarinSyllables)
	}
	uses, timed := map[*Model]int{}, 0
	for i, line := range lines {
		p.units[i] = splitUnits(line.Text)
		p.models[i] = p.modelFor(line.Text)
		if p.models[i] != nil {
			uses[p.models[i]]++
			timed++
		}
	}
	for i, m := range p.models {
		if m != nil && float64(uses[m]) < minModelShare*float64(timed) {
			p.models[i] = nil
		}
	}
	return p
}

func (p plan) modelFor(text string) *Model {
	han, latin := false, false
	for _, r := range text {
		switch {
		case isHan(r):
			han = true
		case unicode.Is(unicode.Latin, r):
			latin = true
		case unicode.IsLetter(r):
			return nil
		}
	}
	switch {
	case han && p.dialect.phones != nil:
		return ChineseModel
	case latin && !han:
		return LatinModel
	}
	return nil
}

func ModelsFor(lines []Line, languages []string) []*Model {
	return newPlan(lines, languages).needed()
}

func (p plan) needed() []*Model {
	var out []*Model
	for _, m := range p.models {
		if m != nil && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

type Session interface {
	RunSequence(ctx context.Context, inputs map[string][]float32) (data []float32, dims []int64, err error)
	Close() error
}

// Align times the words of the lines. A line without words in the result keeps
// its line timing: no model knows it, or its text does not match the audio.
func Align(ctx context.Context, lines []Line, languages []string, vocals audio.PCM, engine Romanizer, open func(*Model) (Session, error), progress func(done, total int)) ([][]Word, error) {
	p := newPlan(lines, languages)
	models := p.needed()
	if len(models) == 0 {
		return nil, ErrUnsupported
	}
	if slices.Contains(models, ChineseModel) {
		var chinese [][]unit
		for i, units := range p.units {
			if p.models[i] == ChineseModel {
				chinese = append(chinese, units)
			}
		}
		if err := p.dialect.setPhones(engine, chinese); err != nil {
			return nil, err
		}
	}
	mono := downmix(vocals)
	out := make([][]Word, len(lines))
	var scores []float64
	done, total := 0, 0
	for _, m := range p.models {
		if m != nil {
			total++
		}
	}
	for _, m := range models {
		samples, err := audio.ResampleSinc(mono, 1, vocals.SampleRate, m.sampleRate)
		if err != nil {
			return nil, err
		}
		session, err := open(m)
		if err != nil {
			return nil, err
		}
		for i := range lines {
			if p.models[i] != m {
				continue
			}
			words, score, err := p.alignLine(ctx, session, i, samples)
			if err != nil {
				_ = session.Close()
				return nil, err
			}
			scores = append(scores, score)
			if score >= minLineScore {
				out[i] = words
			}
			done++
			progress(done, total)
		}
		if err := session.Close(); err != nil {
			return nil, err
		}
	}
	slices.Sort(scores)
	if scores[len(scores)/2] < minSongScore {
		return nil, ErrMismatch
	}
	return out, nil
}

func downmix(pcm audio.PCM) []float32 {
	if pcm.Channels <= 1 {
		return pcm.Samples
	}
	mono := make([]float32, len(pcm.Samples)/pcm.Channels)
	for i := range mono {
		for _, v := range pcm.Samples[i*pcm.Channels : (i+1)*pcm.Channels] {
			mono[i] += v / float32(pcm.Channels)
		}
	}
	return mono
}

func (p plan) alignLine(ctx context.Context, session Session, i int, samples []float32) ([]Word, float64, error) {
	line, m := p.lines[i], p.models[i]
	end := line.End
	if end <= line.Start || end > line.Start+maxLine {
		end = line.Start + maxLine
	}
	if i+1 < len(p.lines) && p.lines[i+1].Start > line.Start {
		end = min(end, p.lines[i+1].Start)
	}
	from := max(0, line.Start-leadIn)
	at := func(d time.Duration) int { return min(len(samples), int(d.Seconds()*float64(m.sampleRate))) }
	clip := samples[at(from):at(end+leadOut)]
	if len(clip) < m.sampleRate/5 {
		return nil, 0, nil
	}
	units := p.units[i]
	spans, score, err := m.spans(ctx, session, clip, units)
	if err != nil || spans == nil {
		return nil, 0, err
	}
	return words(units, spans, from), score, nil
}

type timeSpan struct{ start, end time.Duration }

// words places the units on the time line. A unit that was not heard shares
// the time between its neighbors.
func words(units []unit, spans []timeSpan, offset time.Duration) []Word {
	if !slices.ContainsFunc(spans, func(s timeSpan) bool { return s.end > s.start }) {
		return nil
	}
	out := make([]Word, len(units))
	for i := 0; i < len(units); {
		if spans[i].end > spans[i].start {
			out[i] = Word{Start: offset + spans[i].start, End: offset + spans[i].end, Text: units[i].text}
			i++
			continue
		}
		next := i
		for next < len(units) && spans[next].end <= spans[next].start {
			next++
		}
		run := time.Duration(next - i)
		start, end := time.Duration(0), time.Duration(0)
		switch {
		case i > 0 && next < len(units):
			start, end = out[i-1].End, offset+spans[next].start
		case i > 0:
			start = out[i-1].End
			end = start + run*latinTail
		default:
			end = offset + spans[next].start
			start = max(0, end-run*latinTail)
		}
		end = max(start, end)
		for k := i; k < next; k++ {
			part := (end - start) / run
			out[k] = Word{Start: start + part*time.Duration(k-i), End: start + part*time.Duration(k-i+1), Text: units[k].text}
		}
		i = next
	}
	return out
}
