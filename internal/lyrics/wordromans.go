package lyrics

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

// RomanFillUnit is one romanized syllable with the time range it fills,
// matching main's lyric-word-romans.ts.
type RomanFillUnit struct {
	Text   string
	TimeMS float64
	EndMS  float64
}

func isCJKOrKana(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || // CJK unified ideographs (一-鿿)
		(r >= 0x3040 && r <= 0x309F) || // hiragana (぀-ゟ)
		(r >= 0x30A0 && r <= 0x30FF) || // katakana (゠-ヿ)
		(r >= 0xAC00 && r <= 0xD7AF) // hangul syllables (가-힯)
}

func isKanaOrChoon(r rune) bool {
	return (r >= 0x3041 && r <= 0x3096) || // ぁ-ん
		(r >= 0x30A1 && r <= 0x30F3) || // ァ-ン
		r == 0x30FC // ー
}

func isSmallKana(r rune) bool {
	switch r {
	case 'ぁ', 'ぃ', 'ぅ', 'ぇ', 'ぉ', 'ゃ', 'ゅ', 'ょ', 'ゎ',
		'ァ', 'ィ', 'ゥ', 'ェ', 'ォ', 'ャ', 'ュ', 'ョ', 'ヮ':
		return true
	}
	return false
}

func phoneticGlyphs(text string) []rune {
	text = strings.TrimSpace(text)
	out := make([]rune, 0, len(text))
	for _, r := range text {
		if isCJKOrKana(r) || r == 0x30FC {
			out = append(out, r)
		}
	}
	return out
}

func kanaMoraCount(text string) (int, bool) {
	glyphs := phoneticGlyphs(text)
	if len(glyphs) == 0 {
		return 0, true
	}
	for _, r := range glyphs {
		if !isKanaOrChoon(r) {
			return 0, false
		}
	}
	mora := 0
	for _, r := range glyphs {
		if isSmallKana(r) {
			continue
		}
		mora++
	}
	return max(1, mora), true
}

func chineseGlyphCount(text string) (int, bool) {
	glyphs := phoneticGlyphs(text)
	if len(glyphs) == 0 {
		return 0, true
	}
	for _, r := range glyphs {
		if !(isCJKOrKana(r) && !isKanaOrChoon(r)) {
			return 0, false
		}
	}
	return len(glyphs), true
}

func distributeProportionally(weights []int, total int) []int {
	if len(weights) == 0 {
		return nil
	}
	sum := 0
	for _, weight := range weights {
		sum += weight
	}
	if sum <= 0 || total <= 0 {
		return make([]int, len(weights))
	}
	type frac struct {
		index int
		frac  float64
	}
	raw := make([]float64, len(weights))
	counts := make([]int, len(weights))
	remain := total
	order := make([]frac, len(weights))
	for i, weight := range weights {
		raw[i] = float64(weight) / float64(sum) * float64(total)
		counts[i] = int(math.Floor(raw[i]))
		remain -= counts[i]
		order[i] = frac{index: i, frac: raw[i] - math.Floor(raw[i])}
	}
	sort.SliceStable(order, func(a, b int) bool { return order[a].frac > order[b].frac })
	for step := 0; step < remain && len(order) > 0; step++ {
		counts[order[step%len(order)].index]++
	}
	return counts
}

func latinWordTokenCount(text string) int {
	count := 0
	for _, field := range strings.Fields(text) {
		for _, r := range field {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				count++
				break
			}
		}
	}
	return count
}

// partsCoverLatinWords reports whether every Latin token in the words has a
// matching romanized part, so a part is reserved only for tokens the
// romanization actually carries.
func partsCoverLatinWords(words []model.LyricWord, parts []string) bool {
	found := false
	for _, word := range words {
		if len(phoneticGlyphs(word.Text)) > 0 {
			continue
		}
		for _, field := range strings.Fields(word.Text) {
			if latinWordTokenCount(field) == 0 {
				continue
			}
			found = true
			if !slices.ContainsFunc(parts, func(part string) bool { return SameRomanizationAsOriginal(field, part) }) {
				return false
			}
		}
	}
	return found
}

func assignPartsToWords(words []model.LyricWord, parts []string) []int {
	partCount := len(parts)
	if partCount == len(words) {
		ones := make([]int, len(words))
		for i := range ones {
			ones[i] = 1
		}
		return ones
	}
	japaneseLine := false
	for _, word := range words {
		for _, r := range word.Text {
			if isKanaOrChoon(r) {
				japaneseLine = true
				break
			}
		}
		if japaneseLine {
			break
		}
	}
	known := make([]int, len(words))
	knownWithLatin := make([]int, len(words))
	unknown := make([]bool, len(words))
	unknownIndexes := []int{}
	knownTotal := 0
	knownWithLatinTotal := 0
	for i, word := range words {
		if kana, ok := kanaMoraCount(word.Text); ok {
			known[i] = kana
			knownWithLatin[i] = kana
			if kana == 0 {
				knownWithLatin[i] = latinWordTokenCount(word.Text)
			}
		} else if japaneseLine {
			unknown[i] = true
		} else if count, ok := chineseGlyphCount(word.Text); ok {
			known[i] = count
			knownWithLatin[i] = count
		} else {
			unknown[i] = true
		}
		if unknown[i] {
			unknownIndexes = append(unknownIndexes, i)
		} else {
			knownTotal += known[i]
			knownWithLatinTotal += knownWithLatin[i]
		}
	}
	if len(unknownIndexes) == 0 {
		if knownTotal == partCount {
			return known
		}
		if knownWithLatinTotal == partCount {
			return knownWithLatin
		}
	}
	if len(unknownIndexes) > 0 {
		base, baseTotal := known, knownTotal
		if knownWithLatinTotal > knownTotal && partCount >= knownWithLatinTotal+len(unknownIndexes) && partsCoverLatinWords(words, parts) {
			base, baseTotal = knownWithLatin, knownWithLatinTotal
		}
		if partCount >= baseTotal+len(unknownIndexes) {
			leftover := partCount - baseTotal
			extras := leftover - len(unknownIndexes)
			durations := make([]int, len(unknownIndexes))
			for slot, index := range unknownIndexes {
				durations[slot] = max(1, int(words[index].EndMS)-int(words[index].TimeMS))
			}
			extraCounts := distributeProportionally(durations, extras)
			assigned := append([]int(nil), base...)
			for slot, wordIndex := range unknownIndexes {
				count := 1
				if slot < len(extraCounts) {
					count += extraCounts[slot]
				}
				assigned[wordIndex] = count
			}
			return assigned
		}
	}
	weights := make([]int, len(words))
	for i, word := range words {
		weights[i] = max(1, int(word.EndMS)-int(word.TimeMS))
	}
	return distributeProportionally(weights, partCount)
}

func expandFillUnits(words []model.LyricWord, parts []string, counts []int) []RomanFillUnit {
	units := []RomanFillUnit{}
	offset := 0
	for i, word := range words {
		count := 0
		if i < len(counts) {
			count = counts[i]
		}
		end := min(offset+count, len(parts))
		slice := parts[min(offset, len(parts)):end]
		offset += count
		if len(slice) == 0 {
			continue
		}
		span := max(1, int64(word.EndMS)-int64(word.TimeMS))
		for partIndex, part := range slice {
			start := float64(word.TimeMS) + float64(span)*float64(partIndex)/float64(len(slice))
			endMS := float64(word.TimeMS) + float64(span)*float64(partIndex+1)/float64(len(slice))
			units = append(units, RomanFillUnit{Text: part, TimeMS: start, EndMS: endMS})
		}
	}
	return units
}

func splitRomanParts(roman string) []string {
	return strings.Fields(strings.TrimSpace(roman))
}

// ResolveRomanFillUnits distributes a line's romanized syllables across its
// word tokens, mirroring main's resolveRomanFillUnits.
func ResolveRomanFillUnits(words []model.LyricWord, lineRoman string) []RomanFillUnit {
	if len(words) == 0 {
		return nil
	}
	if parts := splitRomanParts(lineRoman); len(parts) > 0 {
		return expandFillUnits(words, parts, assignPartsToWords(words, parts))
	}
	supplied := []RomanFillUnit{}
	for _, word := range words {
		if word.Roman == nil {
			continue
		}
		parts := splitRomanParts(*word.Roman)
		if len(parts) == 0 {
			continue
		}
		supplied = append(supplied, expandFillUnits([]model.LyricWord{word}, parts, []int{len(parts)})...)
	}
	if len(supplied) > 0 {
		return supplied
	}
	return nil
}

// ResolveWordRomans maps romanized text onto individual word tokens,
// mirroring main's resolveWordRomans.
func ResolveWordRomans(words []model.LyricWord, lineRoman string) []*string {
	if len(words) == 0 {
		return nil
	}
	supplied := make([]string, len(words))
	any := false
	for i, word := range words {
		if word.Roman != nil {
			supplied[i] = strings.TrimSpace(*word.Roman)
		}
		if supplied[i] != "" {
			any = true
		}
	}
	if any {
		out := make([]*string, len(words))
		for i, roman := range supplied {
			if roman != "" {
				roman := roman
				out[i] = &roman
			}
		}
		return out
	}
	parts := splitRomanParts(lineRoman)
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == len(words) {
		out := make([]*string, len(words))
		for i, part := range parts {
			part := part
			out[i] = &part
		}
		return out
	}
	counts := assignPartsToWords(words, parts)
	total := 0
	for _, count := range counts {
		total += count
	}
	if total != len(parts) {
		return nil
	}
	out := make([]*string, len(words))
	offset := 0
	for i, count := range counts {
		end := min(offset+count, len(parts))
		slice := parts[min(offset, len(parts)):end]
		offset += count
		if len(slice) > 0 {
			joined := strings.Join(slice, " ")
			out[i] = &joined
		}
	}
	return out
}
