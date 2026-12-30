package phone

import (
	"slices"
	"sync"
	"sync/atomic"

	lyricsengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
)

// pronunciations generates the pronunciation of lyrics that carry none, for
// the current song only. Generating can take a second, so lyrics go out
// without it first and version changes once it is ready.
type pronunciations struct {
	engine  songlang.Engine
	version atomic.Uint64

	mu        sync.Mutex
	texts     []string
	languages []string
	generated []string
}

// fill returns lines with generated pronunciation where they have none. It
// leaves lines itself, which the lyrics cache shares, as it is.
func (p *pronunciations) fill(lines []model.LyricLine, languages []string) []model.LyricLine {
	if p.engine == nil || !slices.ContainsFunc(lines, lyricsengine.LineMissesRomanization) {
		return lines
	}
	texts := make([]string, len(lines))
	for i, line := range lines {
		texts[i] = line.Text
	}
	p.mu.Lock()
	if !slices.Equal(p.languages, languages) || !slices.Equal(p.texts, texts) {
		p.texts, p.languages, p.generated = texts, languages, nil
		go p.generate(texts, languages)
	}
	generated := p.generated
	p.mu.Unlock()
	if generated == nil {
		return lines
	}
	filled := slices.Clone(lines)
	for i, line := range filled {
		if lyricsengine.LineMissesRomanization(line) {
			filled[i].Roman = &generated[i]
		}
	}
	return filled
}

func (p *pronunciations) generate(texts []string, languages []string) {
	generated, err := songlang.Romanize(p.engine, texts, languages)
	if err != nil || len(generated) != len(texts) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Equal(p.languages, languages) && slices.Equal(p.texts, texts) {
		p.generated = generated
		p.version.Add(1)
	}
}
