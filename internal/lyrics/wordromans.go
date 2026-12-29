package lyrics

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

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

func isSokuon(r rune) bool { return r == 'っ' || r == 'ッ' }

// isSokuonWord reports whether a word is only っ or ッ, which is usually
// romanized as part of the next word (った is "tta").
func isSokuonWord(text string) bool {
	found := false
	for _, r := range text {
		if isSokuon(r) {
			found = true
		} else if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return false
		}
	}
	return found
}

// sokuonHasOwnPart reports whether the romanization writes っ as a part of its
// own, as in "t ta" and "t chi" instead of "tta" and "tchi".
func sokuonHasOwnPart(words []model.LyricWord, parts []string) bool {
	for i, part := range parts {
		part = strings.ToLower(part)
		if len(part) != 1 || !strings.Contains("bcdfghjkpqrstvwxyz", part) {
			continue
		}
		if i+1 == len(parts) {
			last := phoneticGlyphs(words[len(words)-1].Text)
			return len(last) > 0 && isSokuon(last[len(last)-1])
		}
		next := strings.ToLower(parts[i+1])
		if strings.HasPrefix(next, part) || part == "t" && strings.HasPrefix(next, "ch") {
			return true
		}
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

// kanaMoraCount is how many romanized parts a kana word takes. っ and ッ add one
// only with countSokuon.
func kanaMoraCount(text string, countSokuon bool) (int, bool) {
	glyphs := phoneticGlyphs(text)
	if len(glyphs) == 0 {
		return 0, true
	}
	for _, r := range glyphs {
		if !isKanaOrChoon(r) {
			return 0, false
		}
	}
	if !countSokuon && isSokuonWord(text) {
		return 0, true
	}
	mora := 0
	for _, r := range glyphs {
		if isSmallKana(r) || !countSokuon && isSokuon(r) {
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

// assignPartsToWords returns how many parts each word takes. A word that is only
// っ takes none, unless the romanization gives っ a part or nothing else could
// take one.
func assignPartsToWords(words []model.LyricWord, parts []string) []int {
	skipSokuon := !sokuonHasOwnPart(words, parts) && slices.ContainsFunc(words, func(word model.LyricWord) bool { return !isSokuonWord(word.Text) })
	if skipSokuon {
		if counts := countPartsByText(words, parts, false); counts != nil {
			return counts
		}
	}
	if counts := countPartsByText(words, parts, true); counts != nil {
		return counts
	}
	weights := make([]int, len(words))
	for i, word := range words {
		if skipSokuon && isSokuonWord(word.Text) {
			continue
		}
		weights[i] = max(1, int(word.EndMS)-int(word.TimeMS))
	}
	return distributeProportionally(weights, len(parts))
}

// countPartsByText matches the parts to what the words say, or returns nil when
// the counts do not fit. っ takes a part only with countSokuon.
func countPartsByText(words []model.LyricWord, parts []string, countSokuon bool) []int {
	partCount := len(parts)
	ones, onesTotal := make([]int, len(words)), 0
	for i, word := range words {
		if countSokuon || !isSokuonWord(word.Text) {
			ones[i] = 1
			onesTotal++
		}
	}
	if partCount == onesTotal {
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
		if kana, ok := kanaMoraCount(word.Text, countSokuon); ok {
			known[i] = kana
			knownWithLatin[i] = kana
			if kana == 0 && !isSokuonWord(word.Text) {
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
	return nil
}

func splitRomanParts(roman string) []string {
	return strings.Fields(strings.TrimSpace(roman))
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
