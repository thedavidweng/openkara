package lyrics

import (
	"encoding/xml"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

const ttmlMetadataNS = "http://www.w3.org/ns/ttml#metadata"

func attrValue(attrs []scanAttr, local string) (string, bool) {
	for i := range attrs {
		if attrs[i].local == local {
			return attrs[i].value, true
		}
	}
	return "", false
}

func xmlAttr(attrs []xml.Attr, local string) (string, bool) {
	for i := range attrs {
		if attrs[i].Name.Local == local {
			return attrs[i].Value, true
		}
	}
	return "", false
}

func nonemptyTrimmed(text string) (string, bool) {
	text = strings.TrimSpace(text)
	return text, text != ""
}

func isPrettyPrintSpace(text string) bool {
	return strings.TrimSpace(text) == "" && strings.ContainsAny(text, "\n\r")
}

func isPrettyPrintSpaceBytes(text []byte) bool {
	hasBreak := false
	asciiOnly := true
	for _, c := range text {
		switch c {
		case '\n', '\r':
			hasBreak = true
		case ' ', '\t':
		default:
			if c >= 0x80 {
				asciiOnly = false
			} else {
				return false
			}
		}
	}
	if !asciiOnly {
		// Non-ASCII whitespace (e.g. ideographic space) still counts as
		// whitespace for pretty-print detection; defer to the exact check.
		return isPrettyPrintSpace(string(text))
	}
	return hasBreak
}

type lyricAgents struct {
	declared    map[string]model.LyricAgent
	personCount int
}

func (a *lyricAgents) resolve(refs string) *model.LyricAgent {
	seen := map[string]bool{}
	var ids []string
	for _, id := range strings.Fields(refs) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if len(ids) == 1 {
		if agent, ok := a.declared[ids[0]]; ok {
			copy := agent
			return &copy
		}
		return &model.LyricAgent{ID: ids[0], Slot: model.LyricAgentOther}
	}
	agent := &model.LyricAgent{ID: strings.Join(ids, " "), Slot: model.LyricAgentGroup}
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		if item, ok := a.declared[id]; !ok || item.Label == nil {
			return agent
		} else {
			labels = append(labels, *item.Label)
		}
	}
	label := strings.Join(labels, " / ")
	agent.Label = &label
	return agent
}

type sidecarRoman struct {
	isLatn bool
	line   string
	parts  []string
}

func langIsLatn(lang string) bool {
	for _, part := range strings.FieldsFunc(lang, func(r rune) bool { return r == '-' || r == '_' }) {
		if strings.EqualFold(part, "Latn") {
			return true
		}
	}
	return false
}

type spanContext struct {
	begin, end                       uint64
	hasBegin, hasEnd                 bool
	bg, translation, roman, rubyText bool
}

type lyricLineState struct {
	lineTiming   bool
	words        []model.LyricWord
	bgWords      []model.LyricWord
	explicitEnds []bool
	textBuf      strings.Builder
	romanBuf     strings.Builder
	// wordOpen and bgOpen are whether nothing, not even a space, has come
	// since the last timed token: one that follows continues its word.
	wordOpen, bgOpen bool
}

// appendTimed adds the timed token text and reports whether it leaves its
// word open.
func appendTimed(words []model.LyricWord, open bool, word model.LyricWord, text string) ([]model.LyricWord, bool) {
	if open && len(words) > 0 && strings.TrimLeftFunc(text, unicode.IsSpace) == text {
		words[len(words)-1].JoinsNext = true
	}
	word.Text = strings.TrimSpace(text)
	return append(words, word), strings.TrimRightFunc(text, unicode.IsSpace) == text
}

func (s *lyricLineState) pushText(text string, ctx spanContext) {
	if ctx.translation || ctx.rubyText || isPrettyPrintSpace(text) {
		return
	}
	if ctx.roman {
		if ctx.bg {
			if len(s.bgWords) > 0 {
				appendWordRoman(&s.bgWords[len(s.bgWords)-1], text)
			}
		} else if ctx.hasBegin && len(s.words) > 0 {
			appendWordRoman(&s.words[len(s.words)-1], text)
		} else {
			s.romanBuf.WriteString(text)
		}
		return
	}
	if ctx.bg {
		if ctx.hasBegin && strings.TrimSpace(text) != "" {
			end := uint64(500)
			if ctx.hasEnd {
				end = ctx.end
			} else {
				end += ctx.begin
			}
			s.bgWords, s.bgOpen = appendTimed(s.bgWords, s.bgOpen, model.LyricWord{TimeMS: ctx.begin, EndMS: end}, text)
		} else {
			s.bgOpen = false
		}
		return
	}
	s.textBuf.WriteString(text)
	if !s.lineTiming && ctx.hasBegin && strings.TrimSpace(text) != "" {
		end := ctx.begin + 500
		if ctx.hasEnd {
			end = ctx.end
		}
		s.words, s.wordOpen = appendTimed(s.words, s.wordOpen, model.LyricWord{TimeMS: ctx.begin, EndMS: end}, text)
		s.explicitEnds = append(s.explicitEnds, ctx.hasEnd)
	} else {
		s.wordOpen = false
	}
}

func appendWordRoman(word *model.LyricWord, text string) {
	piece := strings.TrimSpace(text)
	if word == nil || piece == "" {
		return
	}
	if word.Roman != nil && *word.Roman != "" {
		*word.Roman += " " + piece
	} else {
		word.Roman = &piece
	}
}

func joinedWordRomans(words []model.LyricWord) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(words))
	for _, word := range words {
		if word.Roman == nil || strings.TrimSpace(*word.Roman) == "" {
			return "", false
		}
		parts = append(parts, strings.TrimSpace(*word.Roman))
	}
	return strings.Join(parts, " "), true
}

// ttmlStreamParser compiles TTML directly from the decoder token stream,
// without materializing a DOM: element context (div sections, span roles,
// transliteration sidecars) is carried on explicit stacks as tokens arrive.
type ttmlStreamParser struct {
	agents  *lyricAgents
	sidecar map[string]sidecarRoman

	records           []ttmlLineRecord
	translationsDepth int

	section    string
	hasSection bool
	timing     bool

	depth    int
	rootSeen bool
	rootDone bool
	divs     []divFrame

	// per-node text run accumulation, flushed at element boundaries; a
	// single-token run stays a zero-copy slice of the input
	runSingle string
	runMulti  bool
	textRun   []byte

	// pooled scratch reused across lines; contents never escape because
	// finishLine copies what it keeps
	ctxPool  []spanContext
	wordPool []model.LyricWord
	bgPool   []model.LyricWord
	endsPool []bool

	// open line state (nil outside <p>)
	line *ttmlLineParse

	// agent metadata collection
	agentDepth      int
	agent           model.LyricAgent
	agentID         string
	agentName       strings.Builder
	inAgentName     bool
	agentLabelFound bool

	// transliteration sidecar collection
	transDepth   int
	transIsLatn  bool
	sidecarKey   string
	inSidecar    bool
	sidecarLine  strings.Builder
	sidecarPart  []string
	sidecarBG    int
	sidecarSpans []bool
}

type ttmlLineRecord struct {
	line     model.LyricLine
	key      string
	agentRef string
}

type ttmlLineParse struct {
	state     lyricLineState
	begin     uint64
	end       uint64
	hasEnd    bool
	section   *string
	key       string
	agent     string
	valid     bool
	lineDepth int
	ctxs      []spanContext // stack parallel to open elements inside the line
}

type divFrame struct {
	section    string
	hasSection bool
	timing     bool
	hasTiming  bool
}

func (p *ttmlStreamParser) appendText(text string) {
	if text == "" {
		return
	}
	if p.runSingle == "" && !p.runMulti {
		p.runSingle = text
		return
	}
	if !p.runMulti {
		p.textRun = append(p.textRun[:0], p.runSingle...)
		p.runMulti = true
		p.runSingle = ""
	}
	p.textRun = append(p.textRun, text...)
}

func (p *ttmlStreamParser) flushTextRun() {
	var text string
	if p.runMulti {
		if len(p.textRun) == 0 {
			return
		}
		text = string(p.textRun)
		p.textRun = p.textRun[:0]
		p.runMulti = false
	} else {
		if p.runSingle == "" {
			return
		}
		text = p.runSingle
		p.runSingle = ""
	}
	active := (p.line != nil && len(p.line.ctxs) > 0) || p.inAgentName || p.inSidecar
	if !active {
		return
	}
	// Whitespace-only runs containing a line break are pretty-print
	// indentation and never reach any consumer.
	if isPrettyPrintSpace(text) {
		if p.line != nil {
			p.line.state.wordOpen, p.line.state.bgOpen = false, false
		}
		return
	}
	if p.line != nil && len(p.line.ctxs) > 0 {
		p.line.state.pushText(text, p.line.ctxs[len(p.line.ctxs)-1])
	}
	if p.inAgentName {
		p.agentName.WriteString(text)
	}
	if p.inSidecar {
		if p.sidecarBG == 0 {
			p.sidecarLine.WriteString(text)
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				p.sidecarPart = append(p.sidecarPart, trimmed)
			}
		}
	}
}

func (p *ttmlStreamParser) startElement(space, local string, attrs []scanAttr) {
	p.flushTextRun()
	p.depth++
	if !p.rootSeen {
		p.rootSeen = true
	}

	if local == "translations" {
		p.translationsDepth++
	}

	// div context for section/timing inheritance
	if local == "div" {
		frame := divFrame{section: p.section, hasSection: p.hasSection, timing: p.timing, hasTiming: true}
		if value, ok := attrValue(attrs, "song-part"); ok {
			p.section = value
			p.hasSection = true
		}
		if value, ok := attrValue(attrs, "timing"); ok {
			p.timing = value == "Line"
		}
		p.divs = append(p.divs, frame)
	}

	// agent metadata
	if p.agentDepth == 0 && space == ttmlMetadataNS && local == "agent" {
		id, _ := attrValue(attrs, "id")
		id = strings.TrimSpace(id)
		if id != "" {
			if _, exists := p.agents.declared[id]; !exists {
				p.agentDepth = p.depth
				p.agentID = id
				kind, _ := attrValue(attrs, "type")
				slot := model.LyricAgentOther
				switch kind {
				case "person":
					p.agents.personCount++
					if p.agents.personCount == 1 {
						slot = model.LyricAgentSinger1
					} else if p.agents.personCount == 2 {
						slot = model.LyricAgentSinger2
					}
				case "group":
					slot = model.LyricAgentGroup
				}
				p.agent = model.LyricAgent{ID: id, Slot: slot}
				p.agentName.Reset()
				p.inAgentName = false
				p.agentLabelFound = false
			}
		}
	} else if p.agentDepth > 0 && space == ttmlMetadataNS && local == "name" {
		p.inAgentName = true
		p.agentName.Reset()
	}

	// transliteration sidecar
	if p.translationsDepth == 0 && (local == "transliteration" || local == "transcription") && p.transDepth == 0 {
		lang, _ := attrValue(attrs, "lang")
		p.transDepth = p.depth
		p.transIsLatn = langIsLatn(lang)
	} else if p.transDepth > 0 && local == "text" && !p.inSidecar {
		key, _ := attrValue(attrs, "for")
		p.inSidecar = true
		p.sidecarKey = key
		p.sidecarLine.Reset()
		p.sidecarPart = p.sidecarPart[:0]
		p.sidecarBG = 0
	}
	if p.inSidecar && local == "span" {
		role, _ := attrValue(attrs, "role")
		bg := role == "x-bg"
		p.sidecarSpans = append(p.sidecarSpans, bg)
		if bg {
			p.sidecarBG++
		}
	}

	// lyric line
	if local == "p" && p.line == nil {
		timing := p.timing
		if value, ok := attrValue(attrs, "timing"); ok {
			timing = value == "Line"
		}
		lp := &ttmlLineParse{lineDepth: p.depth}
		lp.ctxs = p.ctxPool[:0]
		lp.state.words = p.wordPool[:0]
		lp.state.bgWords = p.bgPool[:0]
		lp.state.explicitEnds = p.endsPool[:0]
		lp.state.lineTiming = timing
		lp.valid = false
		if beginValue, ok := attrValue(attrs, "begin"); ok {
			if begin, ok := parseTTMLTimestamp(beginValue); ok {
				lp.begin = begin
				lp.valid = true
			}
		}
		if value, ok := attrValue(attrs, "end"); ok {
			if end, ok := parseTTMLTimestamp(value); ok {
				lp.end = end
				lp.hasEnd = true
			}
		}
		if p.hasSection {
			section := p.section
			lp.section = &section
		}
		lp.key, _ = attrValue(attrs, "key")
		lp.agent, _ = attrValue(attrs, "agent")
		lp.ctxs = append(lp.ctxs, spanContext{})
		p.line = lp
	} else if p.line != nil {
		// element inside the line: derive the child span context
		parent := p.line.ctxs[len(p.line.ctxs)-1]
		child := parent
		if local == "span" {
			role, _ := attrValue(attrs, "role")
			if ruby, ok := attrValue(attrs, "ruby"); ok && (ruby == "text" || ruby == "textContainer") {
				child.rubyText = true
			}
			switch role {
			case "x-translation":
				child.translation = true
			case "x-roman":
				child.roman = true
			case "x-bg":
				child.bg = true
			default:
				if !p.line.state.lineTiming {
					if begin, ok := attrValue(attrs, "begin"); ok {
						if ts, valid := parseTTMLTimestamp(begin); valid {
							child.begin = ts
							child.hasBegin = true
						} else {
							// An unsupported timestamp drops the inherited
							// timing instead of silently reusing the parent's,
							// matching the reference parser, where the failed
							// parse overwrote the inherited value with nil.
							child.begin = 0
							child.hasBegin = false
						}
					}
					if end, ok := attrValue(attrs, "end"); ok {
						if ts, valid := parseTTMLTimestamp(end); valid {
							child.end = ts
							child.hasEnd = true
						} else {
							child.end = 0
							child.hasEnd = false
						}
					}
				}
			}
		}
		p.line.ctxs = append(p.line.ctxs, child)
	}
}

func (p *ttmlStreamParser) endElement(space, local string) {
	p.flushTextRun()

	if p.line != nil {
		if len(p.line.ctxs) > 1 {
			p.line.ctxs = p.line.ctxs[:len(p.line.ctxs)-1]
		}
		if p.line.lineDepth == p.depth && local == "p" {
			p.finishLine()
		}
	}
	if p.agentDepth > 0 {
		if space == ttmlMetadataNS && local == "name" && p.inAgentName {
			if !p.agentLabelFound {
				if label, ok := nonemptyTrimmed(p.agentName.String()); ok {
					p.agent.Label = &label
					p.agentLabelFound = true
				}
			}
			p.inAgentName = false
		}
		if p.agentDepth == p.depth && local == "agent" {
			p.agents.declared[p.agentID] = p.agent
			p.agentDepth = 0
			p.inAgentName = false
			p.agentLabelFound = false
		}
	}
	if p.inSidecar && local == "span" && len(p.sidecarSpans) > 0 {
		top := p.sidecarSpans[len(p.sidecarSpans)-1]
		p.sidecarSpans = p.sidecarSpans[:len(p.sidecarSpans)-1]
		if top {
			p.sidecarBG--
		}
	}
	if p.transDepth > 0 {
		if p.inSidecar && local == "text" {
			key, line := strings.TrimSpace(p.sidecarKey), strings.TrimSpace(p.sidecarLine.String())
			if key != "" && line != "" {
				if existing, ok := p.sidecar[key]; !ok || !existing.isLatn && p.transIsLatn {
					parts := append([]string(nil), p.sidecarPart...)
					p.sidecar[key] = sidecarRoman{isLatn: p.transIsLatn, line: line, parts: parts}
				}
			}
			p.inSidecar = false
		}
		if p.transDepth == p.depth && (local == "transliteration" || local == "transcription") {
			p.transDepth = 0
		}
	}
	if local == "div" && len(p.divs) > 0 {
		frame := p.divs[len(p.divs)-1]
		p.divs = p.divs[:len(p.divs)-1]
		p.section = frame.section
		p.hasSection = frame.hasSection
		p.timing = frame.timing
	}
	if local == "translations" {
		p.translationsDepth--
	}
	p.depth--
	if p.depth == 0 {
		p.rootDone = true
	}
}

func wordsEnd(words []model.LyricWord) uint64 {
	end := uint64(0)
	for _, word := range words {
		end = max(end, word.EndMS)
	}
	return end
}

func (p *ttmlStreamParser) finishLine() {
	lp := p.line
	p.line = nil
	p.ctxPool = lp.ctxs[:0]
	p.wordPool = lp.state.words[:0]
	p.bgPool = lp.state.bgWords[:0]
	p.endsPool = lp.state.explicitEnds[:0]
	if !lp.valid {
		return
	}
	state := &lp.state
	text := strings.TrimSpace(state.textBuf.String())
	if text == "" {
		return
	}
	if lp.hasEnd && len(state.words) > 0 && len(state.explicitEnds) == len(state.words) && !state.explicitEnds[len(state.explicitEnds)-1] {
		state.words[len(state.words)-1].EndMS = lp.end
	}
	line := model.LyricLine{TimeMS: lp.begin, EndMS: lp.end, Text: text, Section: lp.section}
	// Words without an end have a made-up one, which says nothing of the line.
	if !slices.Contains(state.explicitEnds, false) {
		line.EndMS = max(line.EndMS, wordsEnd(state.words))
	}
	if line.EndMS > 0 {
		line.EndMS = max(line.EndMS, wordsEnd(state.bgWords))
	}
	if len(state.words) > 0 && !state.lineTiming {
		line.Words = cloneWords(state.words)
	}
	if len(state.bgWords) > 0 {
		line.BgWords = cloneWords(state.bgWords)
	}
	if roman, ok := nonemptyTrimmed(state.romanBuf.String()); ok {
		line.Roman = &roman
	} else if roman, ok := joinedWordRomans(state.words); ok {
		line.Roman = &roman
	}
	p.records = append(p.records, ttmlLineRecord{line: line, key: strings.TrimSpace(lp.key), agentRef: lp.agent})
}

func ParseTTML(ttml string) ([]model.LyricLine, error) {
	trimmed := strings.TrimSpace(ttml)
	if !strings.Contains(trimmed, "<") {
		return nil, errors.New("not valid TTML XML: no XML tags found")
	}
	parser := &ttmlStreamParser{
		agents:  &lyricAgents{declared: map[string]model.LyricAgent{}},
		sidecar: map[string]sidecarRoman{},
	}
	scanner := newXMLScanner(ttml)
	rootClosed := false
	for {
		tok := scanner.next()
		if tok.kind == scanEOF {
			break
		}
		switch tok.kind {
		case scanStart:
			if !rootClosed {
				parser.startElement(tok.space, tok.local, tok.attrs)
				if tok.selfClosing {
					parser.endElement(tok.space, tok.local)
					if parser.rootDone {
						rootClosed = true
					}
				}
			}
		case scanEnd:
			if !rootClosed {
				parser.endElement(tok.space, tok.local)
				if parser.rootDone {
					rootClosed = true
				}
			}
		case scanText:
			if parser.depth > 0 && !rootClosed {
				parser.appendText(tok.text)
			}
		}
	}
	if scanner.err != nil {
		return nil, scanner.err
	}
	parser.flushTextRun()
	if !parser.rootSeen {
		return nil, errors.New("not valid TTML XML: no XML tags found")
	}
	records := parser.records
	for i := range records {
		if ref := strings.TrimSpace(records[i].agentRef); ref != "" {
			records[i].line.Agent = parser.agents.resolve(ref)
		}
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].line.TimeMS < records[j].line.TimeMS })
	lines := make([]model.LyricLine, len(records))
	for i := range records {
		lines[i] = records[i].line
		key := records[i].key
		if key == "" {
			continue
		}
		roman, ok := parser.sidecar[key]
		if !ok {
			continue
		}
		if len(lines[i].Words) == len(roman.parts) && len(roman.parts) > 0 {
			for j := range lines[i].Words {
				if lines[i].Words[j].Roman == nil || strings.TrimSpace(*lines[i].Words[j].Roman) == "" {
					part := roman.parts[j]
					lines[i].Words[j].Roman = &part
				}
			}
		}
		if lines[i].Roman == nil || strings.TrimSpace(*lines[i].Roman) == "" {
			romanLine := roman.line
			lines[i].Roman = &romanLine
		}
	}
	return lines, nil
}

func ParseTTMLDeclaredOffsetMS(raw string) (int64, bool) {
	decoder := xml.NewDecoder(strings.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err != nil {
			return 0, false
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if value, ok := xmlAttr(start.Attr, "timingOffset"); ok {
			if offset, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
				return offset, true
			}
		}
		if start.Name.Local == "meta" {
			key, keyOK := xmlAttr(start.Attr, "key")
			value, valueOK := xmlAttr(start.Attr, "value")
			if keyOK && valueOK && (key == "offset" || key == "offsetMs") {
				if offset, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
					return offset, true
				}
			}
		}
	}
}

func parseTTMLTimestamp(ts string) (uint64, bool) {
	ts = strings.TrimSpace(ts)
	if strings.HasSuffix(ts, "s") && !strings.Contains(ts, ":") {
		seconds, err := strconv.ParseFloat(strings.TrimSuffix(ts, "s"), 64)
		if err != nil {
			return 0, false
		}
		return uint64(seconds * 1000), true
	}
	// mm:ss.mmm or hh:mm:ss.mmm, parsed without slicing allocations
	first := strings.IndexByte(ts, ':')
	if first < 0 {
		secs, ms, err := parseTTMLSecondsAndMS(ts)
		if err != nil {
			return 0, false
		}
		return secs*1000 + ms, true
	}
	second := strings.IndexByte(ts[first+1:], ':')
	if second < 0 {
		m, err1 := strconv.ParseUint(ts[:first], 10, 64)
		secs, ms, err2 := parseTTMLSecondsAndMS(ts[first+1:])
		if err1 != nil || err2 != nil {
			return 0, false
		}
		return (m*60+secs)*1000 + ms, true
	}
	if strings.IndexByte(ts[first+1+second+1:], ':') >= 0 {
		return 0, false
	}
	h, err1 := strconv.ParseUint(ts[:first], 10, 64)
	m, err2 := strconv.ParseUint(ts[first+1:first+1+second], 10, 64)
	secs, ms, err3 := parseTTMLSecondsAndMS(ts[first+1+second+1:])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false
	}
	return (h*3600+m*60+secs)*1000 + ms, true
}

func parseTTMLSecondsAndMS(s string) (uint64, uint64, error) {
	secText, fracText, hasFraction := strings.Cut(s, ".")
	secs, err := strconv.ParseUint(secText, 10, 64)
	if err != nil {
		return 0, 0, err
	}
	if !hasFraction {
		return secs, 0, nil
	}
	if len(fracText) > 3 {
		fracText = fracText[:3]
	} else {
		fracText += strings.Repeat("0", 3-len(fracText))
	}
	frac, err := strconv.ParseUint(fracText, 10, 64)
	if err != nil || len(fracText) == 0 {
		return 0, 0, err
	}
	return secs, frac, nil
}
