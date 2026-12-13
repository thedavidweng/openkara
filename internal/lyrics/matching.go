package lyrics

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// onlineMetadataAgrees is the trust boundary for public lyric lookup results:
// normalized title and artist sets must match exactly, and durations must be
// within two seconds. Without all three, the lookup is a miss rather than a
// silent wrong-song attachment.
func onlineMetadataAgrees(query LookupQuery, title, artist string, durationSeconds *float64) bool {
	if query.DurationSeconds == nil || durationSeconds == nil || normalizeAMLLName(title) != normalizeAMLLName(query.TrackName) {
		return false
	}
	if !sameStringSet(splitAMLLArtists(artist), splitAMLLArtists(query.ArtistName)) {
		return false
	}
	diff := *durationSeconds - float64(*query.DurationSeconds)
	return diff >= -2 && diff <= 2
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	seen := map[string]int{}
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		if seen[v] == 0 {
			return false
		}
		seen[v]--
	}
	return true
}

var (
	featNoise    = regexp.MustCompile(`(?i)([\(\[][^\)\]]*\b(?:feat\.?|ft\.?|featuring|with)\b[^\)\]]*[\)\]]|\s+(?:feat\.?|ft\.?|featuring)\b.*$)`)
	versionNoise = regexp.MustCompile(`(?i)[\(\[]\s*(?:official(?:\s+(?:music\s+)?video)?|lyric\s+video|audio|mv|karaoke|instrumental|off[\s-]?vocal|live|radio\s+edit|remaster(?:ed)?(?:\s+\d{4})?|deluxe|explicit|clean|bonus(?:\s+track)?|version|edit|mono|stereo|re-?record(?:ed)?)\s*[\)\]]`)
	artistSplit  = regexp.MustCompile(`\s*[,/&;+]\s*|\s+[x×]\s+|\s+(?i:feat\.?|ft\.?|featuring|with)\s+`)
)

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiSpaceCollapsed(s string) bool {
	if s == "" {
		return true
	}
	if s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r' {
			return false
		}
		if c == ' ' && s[i+1] == ' ' {
			return false
		}
	}
	return true
}

func collapseWhitespace(s string) string {
	if asciiSpaceCollapsed(s) {
		return s
	}
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func normalizeAMLLName(s string) string {
	if isASCIIString(s) {
		// NFKC is the identity on pure ASCII, and without brackets or noise
		// words neither regex can match, so clean lowercase input is already
		// normalized apart from whitespace collapsing.
		lower := strings.ToLower(s)
		if !strings.ContainsAny(lower, "([") && !strings.Contains(lower, "feat") && !strings.Contains(lower, "ft") {
			return collapseWhitespace(lower)
		}
		s = versionNoise.ReplaceAllString(featNoise.ReplaceAllString(lower, ""), "")
		return collapseWhitespace(s)
	}
	s = strings.ToLower(norm.NFKC.String(s))
	s = versionNoise.ReplaceAllString(featNoise.ReplaceAllString(s, ""), "")
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func lowerNFKC(s string) string {
	if isASCIIString(s) {
		return strings.ToLower(s)
	}
	return strings.ToLower(norm.NFKC.String(s))
}

func splitAMLLArtists(s string) []string {
	var out []string
	for _, part := range artistSplit.Split(lowerNFKC(s), -1) {
		if part = normalizeAMLLName(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func similarTokens(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	shorter, longer := a, b
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	if strings.Contains(longer, shorter) && len(shorter)*5 >= len(longer)*4 {
		return true
	}
	left, right := map[string]bool{}, map[string]bool{}
	for _, token := range strings.Fields(a) {
		left[token] = true
	}
	for _, token := range strings.Fields(b) {
		right[token] = true
	}
	intersection, union := 0, len(left)
	for token := range right {
		if left[token] {
			intersection++
		} else {
			union++
		}
	}
	return len(left) > 0 && intersection*5 >= union*4
}

func amllTitleSimilar(songTitle, candidateTitle string) bool {
	return similarTokens(normalizeAMLLName(songTitle), normalizeAMLLName(candidateTitle))
}

func TitleSimilar(songTitle, candidateTitle string) bool {
	return amllTitleSimilar(songTitle, candidateTitle)
}

func ArtistsOverlap(songArtist string, candidateArtists []string) bool {
	return amllArtistsOverlap(songArtist, candidateArtists)
}

func ExactTitleArtist(trackName, artistName string, musicNames, artistNames []string) bool {
	title := normalizeAMLLName(trackName)
	exact := false
	for _, candidate := range musicNames {
		exact = exact || title != "" && normalizeAMLLName(candidate) == title
	}
	left, right := artistSet([]string{artistName}), artistSet(artistNames)
	if !exact || len(left) != len(right) {
		return false
	}
	for token := range left {
		if !right[token] {
			return false
		}
	}
	return true
}

func amllArtistsOverlap(songArtist string, candidateArtists []string) bool {
	var candidates []string
	for _, artist := range candidateArtists {
		candidates = append(candidates, splitAMLLArtists(artist)...)
	}
	for _, song := range splitAMLLArtists(songArtist) {
		for _, candidate := range candidates {
			a, b := song, candidate
			if len(a) > len(b) {
				a, b = b, a
			}
			if song == candidate || len(a) >= 2 && strings.Contains(b, a) {
				return true
			}
		}
	}
	return false
}

func artistSet(parts []string) map[string]bool {
	out := map[string]bool{}
	for _, part := range parts {
		for _, token := range splitAMLLArtists(part) {
			out[token] = true
		}
	}
	return out
}

func exactAMLLTitleArtist(query LookupQuery, item amllSongItem) bool {
	return ExactTitleArtist(query.TrackName, query.ArtistName, item.MusicNames, item.ArtistNames)
}

func selectConfidentAMLLIndex(query LookupQuery, items []amllSongItem) int {
	var filtered []int
	for i, item := range items {
		title := false
		for _, name := range item.MusicNames {
			title = title || amllTitleSimilar(query.TrackName, name)
		}
		if title && amllArtistsOverlap(query.ArtistName, item.ArtistNames) {
			filtered = append(filtered, i)
		}
	}
	if len(filtered) == 1 {
		return filtered[0]
	}
	exact := -1
	for _, index := range filtered {
		if exactAMLLTitleArtist(query, items[index]) {
			if exact >= 0 {
				return -1
			}
			exact = index
		}
	}
	return exact
}
