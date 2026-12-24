package phone

import (
	"slices"
	"sync"
	"sync/atomic"

	lyricsengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

type romanizer interface {
	RomanizeLines(lines []string, language string) ([]string, error)
}

// pronunciations generates the pronunciation of lyrics that carry none, for
// the current song only. Generating can take a second, so lyrics go out
// without it first and version changes once it is ready.
type pronunciations struct {
	engine  romanizer
	version atomic.Uint64

	mu        sync.Mutex
	texts     []string
	language  string
	generated []string
}

// fill returns lines with generated pronunciation where they have none. It
// leaves lines itself, which the lyrics cache shares, as it is.
func (p *pronunciations) fill(lines []model.LyricLine, language string) []model.LyricLine {
	if p.engine == nil || !slices.ContainsFunc(lines, lyricsengine.LineMissesRomanization) {
		return lines
	}
	texts := make([]string, len(lines))
	for i, line := range lines {
		texts[i] = line.Text
	}
	p.mu.Lock()
	if p.language != language || !slices.Equal(p.texts, texts) {
		p.texts, p.language, p.generated = texts, language, nil
		go p.generate(texts, language)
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

func (p *pronunciations) generate(texts []string, language string) {
	generated, err := p.engine.RomanizeLines(texts, language)
	if err != nil || len(generated) != len(texts) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.language == language && slices.Equal(p.texts, texts) {
		p.generated = generated
		p.version.Add(1)
	}
}
