package catalog

import (
	"sort"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/text/unicode/norm"
)

const (
	playableDurationToleranceMS = 3000
	maxPlayableCandidates       = 10
)

var playableASCIIMarks = []struct{ word, mark string }{
	{"live", "live"}, {"remix", "remix"}, {"instrumental", "instrumental"}, {"inst", "instrumental"}, {"karaoke", "karaoke"}, {"acoustic", "acoustic"},
}
var playableCJKMarks = []struct{ text, mark string }{
	{"伴奏", "instrumental"}, {"现场", "live"}, {"現場", "live"}, {"純音樂", "instrumental"}, {"纯音乐", "instrumental"}, {"ライブ", "live"}, {"カラオケ", "karaoke"},
}

func playableVersionMarks(title string) map[string]bool {
	lower := strings.ToLower(norm.NFKC.String(title))
	words := stringsFieldsAlphanumeric(lower)
	marks := map[string]bool{}
	for _, item := range playableASCIIMarks {
		for _, word := range words {
			if word == item.word {
				marks[item.mark] = true
			}
		}
	}
	for i, word := range words {
		if word == "offvocal" || word == "off" && i+1 < len(words) && words[i+1] == "vocal" {
			marks["instrumental"] = true
		}
	}
	for _, item := range playableCJKMarks {
		if strings.Contains(lower, item.text) {
			marks[item.mark] = true
		}
	}
	return marks
}

func stringsFieldsAlphanumeric(s string) []string {
	out := []string{}
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			out = append(out, s[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

func sameMarks(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for mark := range a {
		if !b[mark] {
			return false
		}
	}
	return true
}

func playableDurationDelta(original, candidate model.StreamingTrack) (uint64, bool) {
	if original.DurationMS == nil || candidate.DurationMS == nil {
		return 0, false
	}
	if *original.DurationMS >= *candidate.DurationMS {
		return *original.DurationMS - *candidate.DurationMS, true
	}
	return *candidate.DurationMS - *original.DurationMS, true
}

func playableTier(original, candidate model.StreamingTrack) (uint8, bool) {
	if original.ISRC != nil && candidate.ISRC != nil && *original.ISRC == *candidate.ISRC {
		return 0, true
	}
	if delta, ok := playableDurationDelta(original, candidate); ok && delta > playableDurationToleranceMS {
		return 0, false
	}
	if lyrics.ExactTitleArtist(original.Title, original.Artist, []string{candidate.Title}, []string{candidate.Artist}) {
		return 1, true
	}
	if lyrics.TitleSimilar(original.Title, candidate.Title) && lyrics.ArtistsOverlap(original.Artist, []string{candidate.Artist}) {
		return 2, true
	}
	return 0, false
}

func rankPlayableCandidates(original model.StreamingTrack, candidates []model.StreamingTrack) []model.StreamingTrack {
	originalMarks := playableVersionMarks(original.Title)
	type rankedTrack struct {
		marksDiffer bool
		tier        uint8
		delta       uint64
		index       int
		track       model.StreamingTrack
	}
	ranked := []rankedTrack{}
	for i, candidate := range candidates {
		if candidate.Refusal != nil || candidate.SourceID == original.SourceID {
			continue
		}
		tier, ok := playableTier(original, candidate)
		if !ok {
			continue
		}
		delta, known := playableDurationDelta(original, candidate)
		if !known {
			delta = ^uint64(0)
		}
		ranked = append(ranked, rankedTrack{marksDiffer: !sameMarks(playableVersionMarks(candidate.Title), originalMarks), tier: tier, delta: delta, index: i, track: candidate})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.marksDiffer != b.marksDiffer {
			return !a.marksDiffer
		}
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.delta != b.delta {
			return a.delta < b.delta
		}
		return a.index < b.index
	})
	if len(ranked) > maxPlayableCandidates {
		ranked = ranked[:maxPlayableCandidates]
	}
	out := make([]model.StreamingTrack, len(ranked))
	for i, item := range ranked {
		out[i] = item.track
	}
	return out
}
