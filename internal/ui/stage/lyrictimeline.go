package stage

import (
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

// lyricBreakMS is the shortest stretch without singing that shows a break.
const lyricBreakMS = int64(5000)

// lyricNoEnd is the end of a last line whose source gives none.
const lyricNoEnd = int64(math.MaxInt64 / 4)

// lyricRow is one row of the timed lyrics: a line, or a break when line < 0.
type lyricRow struct {
	line       int
	start, end int64
	// first and last are the rows sung together with this one, itself included.
	first, last int
}

// sungTogether is whether two rows overlap for at least half of the shorter:
// a line that starts on the last syllable of another follows it instead.
func (r lyricRow) sungTogether(other lyricRow) bool {
	overlap := min(r.end, other.end) - max(r.start, other.start)
	return overlap > 0 && overlap*2 >= min(r.end-r.start, other.end-other.start)
}

type lyricTimeline struct {
	rows []lyricRow
	// changes are the times at which some row's state can change.
	changes []int64
}

func newLyricTimeline(lines []model.LyricLine) lyricTimeline {
	ends := lyricLineEnds(lines)
	var t lyricTimeline
	covered, blanks := int64(0), 0
	for i, line := range lines {
		start := int64(line.TimeMS)
		if strings.TrimSpace(line.Text) == "" {
			blanks++
			t.rows = append(t.rows, lyricRow{line: i, start: start, end: ends[i]})
			continue
		}
		if start-covered >= lyricBreakMS {
			t.rows = append(t.rows[:len(t.rows)-blanks], lyricRow{line: -1, start: covered, end: start})
		}
		covered, blanks = max(covered, ends[i]), 0
		t.rows = append(t.rows, lyricRow{line: i, start: start, end: ends[i]})
	}
	for first := 0; first < len(t.rows); {
		// Comparing with the longest row, not with any, keeps a round in
		// which the singers always overlap from becoming one group.
		last, longest := first, t.rows[first]
		for last+1 < len(t.rows) && longest.sungTogether(t.rows[last+1]) {
			last++
			if row := t.rows[last]; row.end-row.start > longest.end-longest.start {
				longest = row
			}
		}
		// The first singer's lines stay above the second's through the song.
		slices.SortStableFunc(t.rows[first:last+1], func(a, b lyricRow) int {
			return secondSinger(lines, a) - secondSinger(lines, b)
		})
		for i := first; i <= last; i++ {
			t.rows[i].first, t.rows[i].last = first, last
		}
		first = last + 1
	}
	for _, row := range t.rows {
		t.changes = append(t.changes, row.start, row.end)
	}
	slices.Sort(t.changes)
	t.changes = slices.Compact(t.changes)
	return t
}

func secondSinger(lines []model.LyricLine, row lyricRow) int {
	if row.line < 0 || lines[row.line].Agent == nil {
		return 0
	}
	return pick(lines[row.line].Agent.Slot == model.LyricAgentSinger2, 1, 0)
}

// lyricLineEnds is when each line has been sung. A line whose source gives no
// end lasts until the next one starts.
func lyricLineEnds(lines []model.LyricLine) []int64 {
	ends := make([]int64, len(lines))
	next, nextStart := lyricNoEnd, lyricNoEnd
	for i := len(lines) - 1; i >= 0; i-- {
		start := int64(lines[i].TimeMS)
		if start < nextStart {
			next, nextStart = nextStart, start
		}
		ends[i] = next
		if end := int64(lines[i].EndMS); end > start {
			ends[i] = end
		}
	}
	return ends
}

// changeAt is the latest change up to positionMS, or -1 before the first.
func (t lyricTimeline) changeAt(positionMS int64) int64 {
	i := sort.Search(len(t.changes), func(i int) bool { return t.changes[i] > positionMS })
	if i == 0 {
		return -1
	}
	return t.changes[i-1]
}

// focusAt is the row that started last, or -1 before the first.
func (t lyricTimeline) focusAt(at int64) int {
	focus := -1
	for i, row := range t.rows {
		if row.start <= at && (focus < 0 || row.start >= t.rows[focus].start) {
			focus = i
		}
	}
	return focus
}

// lyricAt is the last row up to focus with words to it, or else the first.
func (t lyricTimeline) lyricAt(lines []model.LyricLine, focus int) int {
	at := -1
	for i, row := range t.rows {
		if i > focus && at >= 0 {
			break
		}
		if row.line >= 0 && strings.TrimSpace(lines[row.line].Text) != "" {
			at = i
		}
	}
	return at
}

// stateAt is active while the row is sung. The rows sung together last also
// stay active until the next one starts, so a short pause does not darken them.
func (t lyricTimeline) stateAt(index, focus int, at int64) lyricLineVisualState {
	row := t.rows[index]
	if at < row.start {
		return lyricLineFuture
	}
	if at < row.end {
		return lyricLineActive
	}
	if focus < row.first || focus > row.last {
		return lyricLinePast
	}
	for _, other := range t.rows[row.first : row.last+1] {
		if other.start <= at && other.start >= row.end {
			return lyricLinePast
		}
	}
	return lyricLineActive
}

func isDuet(lines []model.LyricLine) bool { return slices.Contains(singerTurns(lines), true) }

// singerTurns reports which lines start a singer's turn: those sung by
// someone who did not sing just before. A song with one singer has none.
func singerTurns(lines []model.LyricLine) []bool {
	turns := make([]bool, len(lines))
	ends := lyricLineEnds(lines)
	var before, now []string
	together, changes := lyricRow{}, 0
	for i, line := range lines {
		if line.Agent == nil {
			continue
		}
		row := lyricRow{start: int64(line.TimeMS), end: ends[i]}
		if !together.sungTogether(row) {
			together, before, now = row, now, nil
		}
		if !slices.Contains(before, line.Agent.ID) && !slices.Contains(now, line.Agent.ID) {
			turns[i] = true
			changes++
		}
		now = append(now, line.Agent.ID)
	}
	if changes < 2 {
		clear(turns)
	}
	return turns
}

// singerPart is a stretch of the song that a singer sings, in song time.
type singerPart struct {
	slot       model.LyricAgentSlot
	start, end int64
}

// singerParts is when each of a duet's two singers sings. Lines closer than a
// break join into one part, and a group line belongs to both.
func singerParts(lines []model.LyricLine) []singerPart {
	if !isDuet(lines) {
		return nil
	}
	ends := lyricLineEnds(lines)
	var parts []singerPart
	for _, slot := range []model.LyricAgentSlot{model.LyricAgentSinger1, model.LyricAgentSinger2} {
		from := len(parts)
		for i, line := range lines {
			if line.Agent == nil || line.Agent.Slot != slot && line.Agent.Slot != model.LyricAgentGroup {
				continue
			}
			start := int64(line.TimeMS)
			if n := len(parts); n > from && start-parts[n-1].end < lyricBreakMS {
				parts[n-1].end = max(parts[n-1].end, ends[i])
			} else {
				parts = append(parts, singerPart{slot: slot, start: start, end: ends[i]})
			}
		}
	}
	return parts
}
