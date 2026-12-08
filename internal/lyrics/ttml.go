package lyrics

import (
	"encoding/xml"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

const ttmlMetadataNS = "http://www.w3.org/ns/ttml#metadata"

func attrKeyMatches(key, local string) bool {
	return key == local || strings.HasSuffix(key, ":"+local)
}

func xmlAttr(attrs []xml.Attr, local string) (string, bool) {
	for _, attr := range attrs {
		if attr.Name.Local == local || attrKeyMatches(attr.Name.Space+":"+attr.Name.Local, local) || attrKeyMatches(attr.Name.Local, local) {
			return attr.Value, true
		}
	}
	return "", false
}

func nonemptyTrimmed(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	return trimmed, trimmed != ""
}

func isPrettyPrintSpace(text string) bool {
	return strings.TrimSpace(text) == "" && strings.ContainsAny(text, "\n\r")
}

func langIsLatn(lang string) bool {
	for _, part := range strings.FieldsFunc(lang, func(r rune) bool { return r == '-' || r == '_' }) {
		if strings.EqualFold(part, "Latn") {
			return true
		}
	}
	return false
}

type lyricAgents struct {
	declared    map[string]model.LyricAgent
	current     *model.LyricAgent
	inName      bool
	name        strings.Builder
	personCount int
}

func newLyricAgents() *lyricAgents {
	return &lyricAgents{declared: make(map[string]model.LyricAgent)}
}

func (a *lyricAgents) onStart(local string, start xml.StartElement) {
	switch local {
	case "agent":
		id, ok := xmlAttr(start.Attr, "id")
		if !ok {
			id, ok = xmlAttr(start.Attr, "xml:id")
		}
		if !ok {
			return
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := a.declared[id]; exists {
			return
		}
		kind, _ := xmlAttr(start.Attr, "type")
		slot := model.LyricAgentOther
		switch kind {
		case "person":
			a.personCount++
			if a.personCount == 1 {
				slot = model.LyricAgentSinger1
			} else if a.personCount == 2 {
				slot = model.LyricAgentSinger2
			}
		case "group":
			slot = model.LyricAgentGroup
		}
		a.current = &model.LyricAgent{ID: id, Slot: slot}
	case "name":
		if a.current != nil {
			a.inName = true
			a.name.Reset()
		}
	}
}

func (a *lyricAgents) pushText(text string) {
	if a.inName {
		a.name.WriteString(text)
	}
}

func (a *lyricAgents) onEnd(local string) {
	switch local {
	case "name":
		if a.inName && a.current != nil && a.current.Label == nil {
			if label, ok := nonemptyTrimmed(a.name.String()); ok {
				a.current.Label = &label
			}
		}
		a.inName = false
	case "agent":
		if a.current != nil {
			a.declared[a.current.ID] = *a.current
			a.current = nil
		}
		a.inName = false
	}
}

func (a *lyricAgents) resolve(refs string) *model.LyricAgent {
	var ids []string
	for _, id := range strings.Fields(refs) {
		seen := false
		for _, existing := range ids {
			if existing == id {
				seen = true
				break
			}
		}
		if !seen {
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
	labels := make([]string, 0, len(ids))
	allLabels := true
	for _, id := range ids {
		agent, ok := a.declared[id]
		if !ok || agent.Label == nil {
			allLabels = false
			break
		}
		labels = append(labels, *agent.Label)
	}
	agent := &model.LyricAgent{ID: strings.Join(ids, " "), Slot: model.LyricAgentGroup}
	if allLabels {
		label := strings.Join(labels, " / ")
		agent.Label = &label
	}
	return agent
}

type sidecarRoman struct {
	isLatn bool
	line   string
	parts  []string
}

type transliterationSidecar struct {
	inTranslations     bool
	inTransliterations bool
	inTrack            bool
	trackIsLatn        bool
	inText             bool
	textFor            string
	textBuf            strings.Builder
	textParts          []string
	chosen             map[string]sidecarRoman
}

func newTransliterationSidecar() *transliterationSidecar {
	return &transliterationSidecar{chosen: make(map[string]sidecarRoman)}
}

func (s *transliterationSidecar) onStart(local string, start xml.StartElement) {
	switch local {
	case "translations":
		s.inTranslations = true
	case "transliterations", "transcriptions":
		if !s.inTranslations {
			s.inTransliterations = true
		}
	case "transliteration", "transcription":
		if s.inTranslations {
			return
		}
		s.inTransliterations = true
		s.inTrack = true
		s.trackIsLatn = false
		if lang, ok := xmlAttr(start.Attr, "lang"); ok {
			s.trackIsLatn = langIsLatn(lang)
		}
	case "text":
		if s.inTranslations || !s.inTransliterations || !s.inTrack {
			return
		}
		s.inText = true
		s.textFor = ""
		s.textBuf.Reset()
		s.textParts = nil
		if forValue, ok := xmlAttr(start.Attr, "for"); ok {
			s.textFor = forValue
		}
	}
}

func (s *transliterationSidecar) onEnd(local string) {
	switch local {
	case "translations":
		s.inTranslations = false
	case "transliterations", "transcriptions":
		s.inTransliterations = false
		s.inTrack = false
		s.inText = false
	case "transliteration", "transcription":
		s.inTrack = false
		s.inText = false
	case "text":
		if s.inText {
			s.commitText()
			s.inText = false
		}
	}
}

func (s *transliterationSidecar) pushText(text string, inBG bool) {
	if !s.inText || inBG || isPrettyPrintSpace(text) {
		return
	}
	s.textBuf.WriteString(text)
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		s.textParts = append(s.textParts, trimmed)
	}
}

func (s *transliterationSidecar) commitText() {
	key := strings.TrimSpace(s.textFor)
	text := strings.TrimSpace(s.textBuf.String())
	if key == "" || text == "" {
		return
	}
	if existing, ok := s.chosen[key]; ok {
		if existing.isLatn || (!existing.isLatn && !s.trackIsLatn) {
			return
		}
	}
	s.chosen[key] = sidecarRoman{isLatn: s.trackIsLatn, line: text, parts: append([]string(nil), s.textParts...)}
}

func (s *transliterationSidecar) apply(lines []model.LyricLine, keys []string) {
	for i := range lines {
		if i >= len(keys) || keys[i] == "" {
			continue
		}
		sidecar, ok := s.chosen[keys[i]]
		if !ok {
			continue
		}
		if len(lines[i].Words) == len(sidecar.parts) && len(sidecar.parts) > 0 {
			for j := range lines[i].Words {
				if lines[i].Words[j].Roman == nil || strings.TrimSpace(*lines[i].Words[j].Roman) == "" {
					part := sidecar.parts[j]
					lines[i].Words[j].Roman = &part
				}
			}
		}
		if lines[i].Roman == nil || strings.TrimSpace(*lines[i].Roman) == "" {
			roman := sidecar.line
			lines[i].Roman = &roman
		}
	}
}

func appendWordRoman(word *model.LyricWord, text string) {
	if word == nil {
		return
	}
	piece := strings.TrimSpace(text)
	if piece == "" {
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

type ttmlParser struct {
	decoder *xml.Decoder
	pending xml.Token
	hasNext bool
}

func (p *ttmlParser) next() (xml.Token, error) {
	if p.hasNext {
		p.hasNext = false
		return p.pending, nil
	}
	return p.decoder.Token()
}

func (p *ttmlParser) unread(token xml.Token) {
	p.pending = token
	p.hasNext = true
}

func (p *ttmlParser) textRun(first xml.Token) (string, error) {
	var text strings.Builder
	token := first
	for {
		if chars, ok := token.(xml.CharData); ok {
			text.Write([]byte(chars))
		} else {
			p.unread(token)
			return text.String(), nil
		}
		var err error
		token, err = p.decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				p.unread(xml.EndElement{})
				return text.String(), nil
			}
			return "", err
		}
	}
}

func ParseTTML(ttml string) ([]model.LyricLine, error) {
	trimmed := strings.TrimSpace(ttml)
	if !strings.Contains(trimmed, "<") {
		return nil, errors.New("not valid TTML XML: no XML tags found")
	}
	parser := &ttmlParser{decoder: xml.NewDecoder(strings.NewReader(ttml))}
	var lines []model.LyricLine
	var lineKeys []string
	var currentSection *string
	var inP, inBGSpan, inTranslationSpan, inRomanSpan bool
	var rubyTextDepth int
	var divLineTimingMode, lineTimingMode bool
	type divContext struct {
		section        *string
		lineTimingMode bool
	}
	var divStack []divContext
	sidecar := newTransliterationSidecar()
	agents := newLyricAgents()
	var pAgent *model.LyricAgent
	var pBegin, pEnd *uint64
	var pKey string
	var words, bgWords []model.LyricWord
	var explicitEnds []bool
	var textBuf, romanBuf strings.Builder
	var currentSpanBegin, currentSpanEnd *uint64
	var spanRoleStack []string
	type spanTiming struct{ begin, end *uint64 }
	var spanTimingStack []spanTiming
	var spanRubyTextStack []bool

	for {
		token, err := parser.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch element := token.(type) {
		case xml.StartElement:
			local := element.Name.Local
			if element.Name.Space == ttmlMetadataNS {
				agents.onStart(local, element)
			}
			switch local {
			case "div":
				divStack = append(divStack, divContext{currentSection, divLineTimingMode})
				nextSection := currentSection
				nextTiming := divLineTimingMode
				if section, ok := xmlAttr(element.Attr, "song-part"); ok {
					sectionCopy := section
					nextSection = &sectionCopy
				}
				if timing, ok := xmlAttr(element.Attr, "timing"); ok {
					nextTiming = timing == "Line"
				}
				currentSection = nextSection
				divLineTimingMode = nextTiming
				lineTimingMode = nextTiming
			case "p":
				inP = true
				pBegin, pEnd = nil, nil
				pKey = ""
				pAgent = nil
				words, bgWords = nil, nil
				explicitEnds = nil
				textBuf.Reset()
				romanBuf.Reset()
				lineTimingMode = divLineTimingMode
				if begin, ok := xmlAttr(element.Attr, "begin"); ok {
					pBegin = parseTTMLTimestamp(begin)
				}
				if end, ok := xmlAttr(element.Attr, "end"); ok {
					pEnd = parseTTMLTimestamp(end)
				}
				if key, ok := xmlAttr(element.Attr, "key"); ok {
					if key, nonempty := nonemptyTrimmed(key); nonempty {
						pKey = key
					}
				}
				for _, attr := range element.Attr {
					if attr.Name.Local == "agent" && attr.Name.Space == ttmlMetadataNS {
						pAgent = agents.resolve(attr.Value)
					}
				}
				if timing, ok := xmlAttr(element.Attr, "timing"); ok {
					lineTimingMode = timing == "Line"
				}
			case "span":
				role, _ := xmlAttr(element.Attr, "role")
				var beginMS, endMS *uint64
				if begin, ok := xmlAttr(element.Attr, "begin"); ok {
					beginMS = parseTTMLTimestamp(begin)
				}
				if end, ok := xmlAttr(element.Attr, "end"); ok {
					endMS = parseTTMLTimestamp(end)
				}
				isRubyText := false
				if ruby, ok := xmlAttr(element.Attr, "ruby"); ok && (ruby == "text" || ruby == "textContainer") {
					isRubyText = true
				}
				spanRoleStack = append(spanRoleStack, role)
				spanTimingStack = append(spanTimingStack, spanTiming{currentSpanBegin, currentSpanEnd})
				spanRubyTextStack = append(spanRubyTextStack, isRubyText)
				if isRubyText {
					rubyTextDepth++
				}
				switch role {
				case "x-translation":
					inTranslationSpan = true
				case "x-roman":
					inRomanSpan = true
				case "x-bg":
					inBGSpan = true
				default:
					if inP && !lineTimingMode && beginMS != nil {
						currentSpanBegin = beginMS
						currentSpanEnd = endMS
					}
				}
			default:
				sidecar.onStart(local, element)
			}
		case xml.CharData:
			text, err := parser.textRun(element)
			if err != nil {
				return nil, err
			}
			if text == "" {
				continue
			}
			sidecar.pushText(text, inBGSpan)
			agents.pushText(text)
			if !inP || inTranslationSpan || rubyTextDepth > 0 {
				continue
			}
			if inRomanSpan {
				if isPrettyPrintSpace(text) {
					continue
				}
				if inBGSpan {
					if len(bgWords) > 0 {
						appendWordRoman(&bgWords[len(bgWords)-1], text)
					}
					continue
				}
				if currentSpanBegin != nil && len(words) > 0 {
					appendWordRoman(&words[len(words)-1], text)
				} else {
					romanBuf.WriteString(text)
				}
				continue
			}
			if isPrettyPrintSpace(text) {
				continue
			}
			if inBGSpan {
				if currentSpanBegin != nil {
					end := uint64(0)
					if currentSpanEnd != nil {
						end = *currentSpanEnd
					} else {
						end = *currentSpanBegin + 500
					}
					bgWords = append(bgWords, model.LyricWord{TimeMS: *currentSpanBegin, EndMS: end, Text: strings.TrimSpace(text)})
				}
			} else if !lineTimingMode {
				textBuf.WriteString(text)
				if currentSpanBegin != nil {
					end := uint64(0)
					if currentSpanEnd != nil {
						end = *currentSpanEnd
					} else {
						end = *currentSpanBegin + 500
					}
					words = append(words, model.LyricWord{TimeMS: *currentSpanBegin, EndMS: end, Text: strings.TrimSpace(text)})
					explicitEnds = append(explicitEnds, currentSpanEnd != nil)
				}
			} else {
				textBuf.WriteString(text)
			}
		case xml.EndElement:
			local := element.Name.Local
			if element.Name.Space == ttmlMetadataNS {
				agents.onEnd(local)
			}
			switch local {
			case "p":
				if inP {
					if pBegin != nil {
						text := strings.TrimSpace(textBuf.String())
						if text != "" {
							if pEnd != nil && len(words) > 0 && len(explicitEnds) == len(words) && !explicitEnds[len(explicitEnds)-1] {
								words[len(words)-1].EndMS = *pEnd
							}
							line := model.LyricLine{
								TimeMS:  *pBegin,
								Text:    text,
								Section: currentSection,
								Agent:   pAgent,
							}
							if len(words) > 0 && !lineTimingMode {
								line.Words = cloneWords(words)
							}
							if len(bgWords) > 0 {
								line.BgWords = cloneWords(bgWords)
							}
							if roman, ok := nonemptyTrimmed(romanBuf.String()); ok {
								line.Roman = &roman
							} else if roman, ok := joinedWordRomans(words); ok {
								line.Roman = &roman
							}
							lines = append(lines, line)
							lineKeys = append(lineKeys, pKey)
						}
					}
					inP = false
					lineTimingMode = divLineTimingMode
				}
			case "div":
				if len(divStack) > 0 {
					previous := divStack[len(divStack)-1]
					divStack = divStack[:len(divStack)-1]
					currentSection = previous.section
					divLineTimingMode = previous.lineTimingMode
				} else {
					currentSection = nil
					divLineTimingMode = false
				}
				lineTimingMode = divLineTimingMode
			case "span":
				if len(spanRoleStack) > 0 {
					role := spanRoleStack[len(spanRoleStack)-1]
					spanRoleStack = spanRoleStack[:len(spanRoleStack)-1]
					switch role {
					case "x-translation":
						inTranslationSpan = false
					case "x-roman":
						inRomanSpan = false
					case "x-bg":
						inBGSpan = false
					}
				}
				if len(spanTimingStack) > 0 {
					previous := spanTimingStack[len(spanTimingStack)-1]
					spanTimingStack = spanTimingStack[:len(spanTimingStack)-1]
					currentSpanBegin = previous.begin
					currentSpanEnd = previous.end
				} else {
					currentSpanBegin, currentSpanEnd = nil, nil
				}
				if len(spanRubyTextStack) > 0 {
					if spanRubyTextStack[len(spanRubyTextStack)-1] {
						rubyTextDepth--
						if rubyTextDepth < 0 {
							rubyTextDepth = 0
						}
					}
					spanRubyTextStack = spanRubyTextStack[:len(spanRubyTextStack)-1]
				}
			default:
				sidecar.onEnd(local)
			}
		}
	}
	sidecar.apply(lines, lineKeys)
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].TimeMS < lines[j].TimeMS })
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

func parseTTMLTimestamp(ts string) *uint64 {
	ts = strings.TrimSpace(ts)
	if strings.HasSuffix(ts, "s") && !strings.Contains(ts, ":") {
		seconds, err := strconv.ParseFloat(strings.TrimSuffix(ts, "s"), 64)
		if err != nil {
			return nil
		}
		ms := uint64(seconds * 1000)
		return &ms
	}
	parts := strings.Split(ts, ":")
	var total uint64
	switch len(parts) {
	case 3:
		hours, err1 := strconv.ParseUint(parts[0], 10, 64)
		minutes, err2 := strconv.ParseUint(parts[1], 10, 64)
		secs, ms, err3 := parseTTMLSecondsAndMS(parts[2])
		if err1 != nil || err2 != nil || err3 != nil {
			return nil
		}
		total = hours*3_600_000 + minutes*60_000 + secs*1_000 + ms
	case 2:
		minutes, err1 := strconv.ParseUint(parts[0], 10, 64)
		secs, ms, err2 := parseTTMLSecondsAndMS(parts[1])
		if err1 != nil || err2 != nil {
			return nil
		}
		total = minutes*60_000 + secs*1_000 + ms
	case 1:
		secs, ms, err := parseTTMLSecondsAndMS(parts[0])
		if err != nil {
			return nil
		}
		total = secs*1_000 + ms
	default:
		return nil
	}
	return &total
}

func parseTTMLSecondsAndMS(s string) (uint64, uint64, error) {
	if secText, fracText, ok := strings.Cut(s, "."); ok {
		secs, err := strconv.ParseUint(secText, 10, 64)
		if err != nil {
			return 0, 0, err
		}
		frac, err := strconv.ParseUint(fracText, 10, 64)
		if err != nil {
			return 0, 0, err
		}
		var ms uint64
		switch len(fracText) {
		case 1:
			ms = frac * 100
		case 2:
			ms = frac * 10
		case 3:
			ms = frac
		default:
			divisor := uint64(1)
			for range len(fracText) - 3 {
				divisor *= 10
			}
			ms = frac / divisor
		}
		return secs, ms, nil
	}
	secs, err := strconv.ParseUint(s, 10, 64)
	return secs, 0, err
}
