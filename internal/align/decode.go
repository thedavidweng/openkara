package align

import "math"

var negInf = float32(math.Inf(-1))

type span struct{ start, end int }

func (s span) empty() bool { return s.end <= s.start }

// skipPenalty is the score that TIFA's decoder pays for a token that is not
// heard. It is the default of the reference decoder.
const skipPenalty = 0.5

// decodeSimilarity finds the most similar path through a frames x tokens
// matrix. Silence before a token costs nothing where gapBefore allows it, and
// a token that is not heard gets an empty span.
func decodeSimilarity(sim []float32, frames, tokens int, gapBefore func(int) bool) []span {
	const (
		wait = iota
		exit
		skip
	)
	width := tokens + 1
	gapBack := make([]uint8, (frames+1)*width)
	entered := make([]bool, (frames+1)*tokens)
	gap, token := make([]float32, width), make([]float32, tokens)
	nextGap, nextToken := make([]float32, width), make([]float32, tokens)
	for i := range tokens {
		token[i] = negInf
		gap[i+1] = gap[i] - skipPenalty
		gapBack[i+1] = skip
	}
	for t := 1; t <= frames; t++ {
		for i := range tokens {
			best := token[i]
			if gap[i] > best {
				best, entered[t*tokens+i] = gap[i], true
			}
			nextToken[i] = best + sim[(t-1)*tokens+i]
		}
		for i := range width {
			nextGap[i] = negInf
			if i == 0 || i == tokens || gapBefore(i) {
				nextGap[i] = gap[i]
			}
		}
		for i := range tokens {
			if nextToken[i] > nextGap[i+1] {
				nextGap[i+1], gapBack[t*width+i+1] = nextToken[i], exit
			}
			if skipped := nextGap[i] - skipPenalty; skipped > nextGap[i+1] {
				nextGap[i+1], gapBack[t*width+i+1] = skipped, skip
			}
		}
		gap, nextGap = nextGap, gap
		token, nextToken = nextToken, token
	}
	spans := make([]span, tokens)
	for t, i := frames, tokens; t > 0 || i > 0; {
		switch gapBack[t*width+i] {
		case wait:
			t--
		case skip:
			i--
			spans[i] = span{t, t}
		case exit:
			i--
			end := t
			for !entered[t*tokens+i] {
				t--
			}
			t--
			spans[i] = span{t, end}
		}
	}
	return spans
}

// decodeCTC finds the best path of the labels through a frames x classes matrix
// of logits. It returns nil when the labels do not fit in the frames.
func decodeCTC(logits []float32, frames, classes, blank int, labels []int) []span {
	states := 2*len(labels) + 1
	class := func(s int) int {
		if s%2 == 0 {
			return blank
		}
		return labels[s/2]
	}
	back := make([]uint8, frames*states)
	score, next := make([]float32, states), make([]float32, states)
	for s := range score {
		score[s] = negInf
	}
	for t := range frames {
		row := logits[t*classes : (t+1)*classes]
		norm := logSumExp(row)
		for s := range states {
			best, from := score[s], uint8(0)
			if t == 0 {
				best = negInf
				if s < 2 {
					best = 0
				}
			} else {
				if s > 0 && score[s-1] > best {
					best, from = score[s-1], 1
				}
				if s > 2 && s%2 == 1 && class(s) != class(s-2) && score[s-2] > best {
					best, from = score[s-2], 2
				}
			}
			next[s], back[t*states+s] = best+row[class(s)]-norm, from
		}
		score, next = next, score
	}
	s := states - 1
	if states > 1 && score[s-1] > score[s] {
		s--
	}
	if math.IsInf(float64(score[s]), -1) {
		return nil
	}
	spans := make([]span, len(labels))
	for t := frames - 1; t >= 0; t-- {
		if s%2 == 1 {
			if spans[s/2].end == 0 {
				spans[s/2].end = t + 1
			}
			spans[s/2].start = t
		}
		s -= int(back[t*states+s])
	}
	return spans
}

// similarityScore is how alike the tokens and their frames are on average. A
// token that is not heard counts as not alike.
func similarityScore(sim []float32, spans []span) float64 {
	total := 0.0
	for i, s := range spans {
		sum := 0.0
		for t := s.start; t < s.end; t++ {
			sum += float64(sim[t*len(spans)+i])
		}
		total += sum / float64(max(1, s.end-s.start))
	}
	return total / float64(max(1, len(spans)))
}

func ctcScore(logits []float32, classes, skip int, labels []int, spans []span) float64 {
	total, count := 0.0, 0
	for i, s := range spans {
		if labels[i] == skip {
			continue
		}
		best := 0.0
		for t := s.start; t < s.end; t++ {
			row := logits[t*classes : (t+1)*classes]
			best = max(best, math.Exp(float64(row[labels[i]]-logSumExp(row))))
		}
		total += best
		count++
	}
	return total / float64(max(1, count))
}

func logSumExp(row []float32) float32 {
	peak := negInf
	for _, v := range row {
		peak = max(peak, v)
	}
	sum := 0.0
	for _, v := range row {
		sum += math.Exp(float64(v - peak))
	}
	return peak + float32(math.Log(sum))
}
