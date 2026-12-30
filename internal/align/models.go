package align

import (
	"context"
	"fmt"
	"math"
	"time"
)

type Model struct {
	ID     string
	Size   uint64
	SHA256 string
	URL    string
	// License is an SPDX identifier. The weights are not part of the app.
	License    string
	sampleRate int
	frame      time.Duration
	run        func(ctx context.Context, session Session, clip []float32, units []unit) (heard, error)
}

// heard is where a model hears the tokens of a line. An owner is the unit of a
// token, or -1. The score is 0 to 1 for how well the text fits the audio.
type heard struct {
	spans  []span
	owners []int
	score  float64
}

const releaseURL = "https://github.com/thedavidweng/openkara-models/releases/download/word-timing-v1/"

// ChineseModel is TIFA 1.0. It compares the audio with phones.
var ChineseModel = &Model{
	ID: "tifa-1.0", Size: 80786858, SHA256: "c157dee0bf02e273115dcfee4f4246247b3c0f3958f23aee5d8fba68a37bb9a1",
	License: "CC-BY-NC-SA-4.0", URL: releaseURL + "tifa-1.0.onnx",
	sampleRate: 48000, frame: 10 * time.Millisecond, run: runTIFA,
}

// LatinModel is ultrastar_pitch CTC v3. It spells the audio in letters.
var LatinModel = &Model{
	ID: "ultrastar-ctc-3", Size: 122434510, SHA256: "813c51606e74cc922b6ffc3e79437bbf057cbc53126f7b353b7cebb2372e97d3",
	License: "MIT", URL: releaseURL + "ultrastar-ctc-3.onnx",
	sampleRate: 16000, frame: 20 * time.Millisecond, run: runUltrastar,
}

var Models = []*Model{ChineseModel, LatinModel}

// spans returns the time of each unit in the clip, empty for a unit that was
// not heard, and how well the units fit the audio. The times are nil when the
// line does not fit in the clip.
func (m *Model) spans(ctx context.Context, session Session, clip []float32, units []unit) ([]timeSpan, float64, error) {
	found, err := m.run(ctx, session, clip, units)
	if err != nil || found.spans == nil {
		return nil, 0, err
	}
	out := make([]timeSpan, len(units))
	for i, s := range found.spans {
		if s.empty() || found.owners[i] < 0 {
			continue
		}
		own := &out[found.owners[i]]
		if own.end == 0 {
			own.start = time.Duration(s.start) * m.frame
		}
		own.end = time.Duration(s.end) * m.frame
	}
	if m == LatinModel {
		for i := range out {
			if out[i].end == 0 {
				continue
			}
			limit := time.Duration(math.MaxInt64)
			for _, later := range out[i+1:] {
				if later.end != 0 {
					limit = later.start
					break
				}
			}
			out[i].start = max(0, out[i].start-latinDelay)
			out[i].end = max(out[i].end-latinDelay, min(out[i].end-latinDelay+latinTail, limit-latinDelay))
		}
	}
	return out, found.score, nil
}

func runTIFA(ctx context.Context, session Session, clip []float32, units []unit) (heard, error) {
	var ids []float32
	var owners []int
	for i, u := range units {
		for _, token := range u.tokens {
			ids, owners = append(ids, float32(token)), append(owners, i)
		}
	}
	if len(ids) == 0 {
		return heard{}, nil
	}
	sim, dims, err := session.RunSequence(ctx, map[string][]float32{"waveform": clip, "tokens": ids})
	if err != nil {
		return heard{}, err
	}
	if len(dims) != 3 || int(dims[2]) != len(ids) || len(sim) != int(dims[1]*dims[2]) {
		return heard{}, fmt.Errorf("alignment model returned shape %v for %d tokens", dims, len(ids))
	}
	spans := decodeSimilarity(sim, int(dims[1]), len(ids), func(i int) bool { return owners[i-1] != owners[i] })
	return heard{spans, owners, similarityScore(sim, spans)}, nil
}

func runUltrastar(ctx context.Context, session Session, clip []float32, units []unit) (heard, error) {
	const blank, separator = 0, 1
	var labels, owners []int
	for i, u := range units {
		tokens := latinTokens(u.text)
		if len(tokens) == 0 {
			continue
		}
		if len(labels) > 0 {
			labels, owners = append(labels, separator), append(owners, -1)
		}
		for _, token := range tokens {
			labels, owners = append(labels, token), append(owners, i)
		}
	}
	if len(labels) == 0 {
		return heard{}, nil
	}
	logits, dims, err := session.RunSequence(ctx, map[string][]float32{"audio": normalized(clip)})
	if err != nil {
		return heard{}, err
	}
	if len(dims) != 3 || dims[2] <= int64(len([]rune(latinLabels))) || len(logits) != int(dims[1]*dims[2]) {
		return heard{}, fmt.Errorf("alignment model returned shape %v", dims)
	}
	spans := decodeCTC(logits, int(dims[1]), int(dims[2]), blank, labels)
	return heard{spans, owners, ctcScore(logits, int(dims[2]), separator, labels, spans)}, nil
}

func normalized(clip []float32) []float32 {
	mean, variance := 0.0, 0.0
	for _, v := range clip {
		mean += float64(v)
	}
	mean /= float64(len(clip))
	for _, v := range clip {
		variance += (float64(v) - mean) * (float64(v) - mean)
	}
	deviation := math.Sqrt(variance/float64(len(clip))) + 1e-7
	out := make([]float32, len(clip))
	for i, v := range clip {
		out[i] = float32((float64(v) - mean) / deviation)
	}
	return out
}
