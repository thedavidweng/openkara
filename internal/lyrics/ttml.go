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

type xmlPart struct {
	text string
	node *xmlNode
}

type xmlNode struct {
	name  xml.Name
	attrs []xml.Attr
	parts []xmlPart
}

func xmlAttr(attrs []xml.Attr, local string) (string, bool) {
	for _, attr := range attrs {
		if attr.Name.Local == local {
			return attr.Value, true
		}
	}
	return "", false
}

func parseXMLTree(raw string) (*xmlNode, error) {
	decoder := xml.NewDecoder(strings.NewReader(raw))
	var root *xmlNode
	var stack []*xmlNode
	var textBuf strings.Builder
	var textNode *xmlNode
	flushText := func() {
		if textNode != nil {
			// Whitespace-only runs containing a line break are pretty-print
			// indentation; dropping them at flush time keeps the parts list
			// lean while preserving line breaks embedded in real text.
			if text := textBuf.String(); !isPrettyPrintSpace(text) {
				textNode.parts = append(textNode.parts, xmlPart{text: text})
			}
			textBuf.Reset()
			textNode = nil
		}
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			flushText()
			node := &xmlNode{name: token.Name, attrs: token.Attr}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.parts = append(parent.parts, xmlPart{node: node})
			} else if root == nil {
				root = node
			}
			stack = append(stack, node)
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			node := stack[len(stack)-1]
			if textNode != node {
				flushText()
				textNode = node
			}
			textBuf.WriteString(string(token))
		case xml.EndElement:
			flushText()
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	flushText()
	if root == nil {
		return nil, errors.New("not valid TTML XML: no XML tags found")
	}
	return root, nil
}

func nonemptyTrimmed(text string) (string, bool) {
	text = strings.TrimSpace(text)
	return text, text != ""
}

func isPrettyPrintSpace(text string) bool {
	return strings.TrimSpace(text) == "" && strings.ContainsAny(text, "\n\r")
}

func elementText(node *xmlNode) string {
	var out strings.Builder
	for _, part := range node.parts {
		if part.node != nil {
			out.WriteString(elementText(part.node))
		} else {
			out.WriteString(part.text)
		}
	}
	return out.String()
}

func walkNodes(node *xmlNode, fn func(*xmlNode)) {
	fn(node)
	for _, part := range node.parts {
		if part.node != nil {
			walkNodes(part.node, fn)
		}
	}
}

type lyricAgents struct {
	declared    map[string]model.LyricAgent
	personCount int
}

func collectAgent(agents *lyricAgents, node *xmlNode) {
	if node.name.Space != ttmlMetadataNS {
		return
	}
	id, _ := xmlAttr(node.attrs, "id")
	if id = strings.TrimSpace(id); id == "" {
		return
	}
	if _, exists := agents.declared[id]; exists {
		return
	}
	kind, _ := xmlAttr(node.attrs, "type")
	slot := model.LyricAgentOther
	switch kind {
	case "person":
		agents.personCount++
		if agents.personCount == 1 {
			slot = model.LyricAgentSinger1
		} else if agents.personCount == 2 {
			slot = model.LyricAgentSinger2
		}
	case "group":
		slot = model.LyricAgentGroup
	}
	agent := model.LyricAgent{ID: id, Slot: slot}
	walkNodes(node, func(child *xmlNode) {
		if agent.Label == nil && child.name.Space == ttmlMetadataNS && child.name.Local == "name" {
			if label, ok := nonemptyTrimmed(elementText(child)); ok {
				agent.Label = &label
			}
		}
	})
	agents.declared[id] = agent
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

func sidecarText(node *xmlNode, inBG bool) (string, []string) {
	if node.name.Local == "span" {
		if role, _ := xmlAttr(node.attrs, "role"); role == "x-bg" {
			inBG = true
		}
	}
	var line strings.Builder
	var parts []string
	for _, part := range node.parts {
		text := part.text
		if part.node != nil {
			childLine, childParts := sidecarText(part.node, inBG)
			line.WriteString(childLine)
			parts = append(parts, childParts...)
			continue
		}
		if inBG || isPrettyPrintSpace(text) {
			continue
		}
		line.WriteString(text)
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return line.String(), parts
}

// scanTTMLMetadata collects the declared agents and the transliteration
// sidecar in a single tree walk, replacing what used to be two full passes.
func scanTTMLMetadata(root *xmlNode) (*lyricAgents, map[string]sidecarRoman) {
	agents := &lyricAgents{declared: map[string]model.LyricAgent{}}
	chosen := map[string]sidecarRoman{}
	var walk func(*xmlNode, bool)
	walk = func(node *xmlNode, inTranslations bool) {
		switch node.name.Local {
		case "agent":
			collectAgent(agents, node)
		case "translations":
			inTranslations = true
		case "transliteration", "transcription":
			if !inTranslations {
				lang, _ := xmlAttr(node.attrs, "lang")
				trackLatn := langIsLatn(lang)
				walkNodes(node, func(parent *xmlNode) {
					if parent.name.Local != "text" {
						return
					}
					key, _ := xmlAttr(parent.attrs, "for")
					line, parts := sidecarText(parent, false)
					key, line = strings.TrimSpace(key), strings.TrimSpace(line)
					if key != "" && line != "" {
						if existing, ok := chosen[key]; !ok || !existing.isLatn && trackLatn {
							chosen[key] = sidecarRoman{isLatn: trackLatn, line: line, parts: parts}
						}
					}
				})
			}
		}
		for _, part := range node.parts {
			if part.node != nil {
				walk(part.node, inTranslations)
			}
		}
	}
	walk(root, false)
	return agents, chosen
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

type spanContext struct {
	begin, end                       *uint64
	bg, translation, roman, rubyText bool
}

type lyricLineState struct {
	lineTiming   bool
	words        []model.LyricWord
	bgWords      []model.LyricWord
	explicitEnds []bool
	textBuf      strings.Builder
	romanBuf     strings.Builder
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
		} else if ctx.begin != nil && len(s.words) > 0 {
			appendWordRoman(&s.words[len(s.words)-1], text)
		} else {
			s.romanBuf.WriteString(text)
		}
		return
	}
	if ctx.bg {
		if ctx.begin != nil {
			end := uint64(500)
			if ctx.end != nil {
				end = *ctx.end
			} else {
				end += *ctx.begin
			}
			s.bgWords = append(s.bgWords, model.LyricWord{TimeMS: *ctx.begin, EndMS: end, Text: strings.TrimSpace(text)})
		}
		return
	}
	s.textBuf.WriteString(text)
	if !s.lineTiming && ctx.begin != nil {
		end := *ctx.begin + 500
		if ctx.end != nil {
			end = *ctx.end
		}
		s.words = append(s.words, model.LyricWord{TimeMS: *ctx.begin, EndMS: end, Text: strings.TrimSpace(text)})
		s.explicitEnds = append(s.explicitEnds, ctx.end != nil)
	}
}

func (s *lyricLineState) walk(parts []xmlPart, ctx spanContext) {
	for _, part := range parts {
		if part.node == nil {
			s.pushText(part.text, ctx)
			continue
		}
		node := part.node
		child := ctx
		if node.name.Local == "span" {
			role, _ := xmlAttr(node.attrs, "role")
			if ruby, ok := xmlAttr(node.attrs, "ruby"); ok && (ruby == "text" || ruby == "textContainer") {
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
				if !s.lineTiming {
					if begin, ok := xmlAttr(node.attrs, "begin"); ok {
						child.begin = parseTTMLTimestamp(begin)
					}
					if end, ok := xmlAttr(node.attrs, "end"); ok {
						child.end = parseTTMLTimestamp(end)
					}
				}
			}
		}
		s.walk(node.parts, child)
	}
}

func parseTTMLLine(node *xmlNode, section *string, inheritedTiming bool, agents *lyricAgents) (model.LyricLine, string, bool) {
	beginValue, ok := xmlAttr(node.attrs, "begin")
	if !ok {
		return model.LyricLine{}, "", false
	}
	begin := parseTTMLTimestamp(beginValue)
	if begin == nil {
		return model.LyricLine{}, "", false
	}
	timing := inheritedTiming
	if value, ok := xmlAttr(node.attrs, "timing"); ok {
		timing = value == "Line"
	}
	state := lyricLineState{lineTiming: timing}
	state.walk(node.parts, spanContext{})
	text := strings.TrimSpace(state.textBuf.String())
	if text == "" {
		return model.LyricLine{}, "", false
	}
	var end *uint64
	if value, ok := xmlAttr(node.attrs, "end"); ok {
		end = parseTTMLTimestamp(value)
	}
	if end != nil && len(state.words) > 0 && len(state.explicitEnds) == len(state.words) && !state.explicitEnds[len(state.explicitEnds)-1] {
		state.words[len(state.words)-1].EndMS = *end
	}
	line := model.LyricLine{TimeMS: *begin, Text: text, Section: section}
	if timingValue, ok := xmlAttr(node.attrs, "agent"); ok {
		line.Agent = agents.resolve(timingValue)
	}
	if len(state.words) > 0 && !timing {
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
	key, _ := xmlAttr(node.attrs, "key")
	return line, strings.TrimSpace(key), true
}

func ParseTTML(ttml string) ([]model.LyricLine, error) {
	trimmed := strings.TrimSpace(ttml)
	if !strings.Contains(trimmed, "<") {
		return nil, errors.New("not valid TTML XML: no XML tags found")
	}
	root, err := parseXMLTree(ttml)
	if err != nil {
		return nil, err
	}
	agents, sidecar := scanTTMLMetadata(root)
	var lines []model.LyricLine
	var keys []string
	var walk func(*xmlNode, *string, bool)
	walk = func(node *xmlNode, section *string, timing bool) {
		if node.name.Local == "div" {
			if value, ok := xmlAttr(node.attrs, "song-part"); ok {
				section = &value
			}
			if value, ok := xmlAttr(node.attrs, "timing"); ok {
				timing = value == "Line"
			}
		}
		if node.name.Local == "p" {
			if line, key, ok := parseTTMLLine(node, section, timing, agents); ok {
				lines = append(lines, line)
				keys = append(keys, key)
			}
		}
		for _, part := range node.parts {
			if part.node != nil {
				walk(part.node, section, timing)
			}
		}
	}
	walk(root, nil, false)
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].TimeMS < lines[j].TimeMS })
	for i := range lines {
		if i >= len(keys) || keys[i] == "" {
			continue
		}
		roman, ok := sidecar[keys[i]]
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
	if len(parts) > 3 {
		return nil
	}
	var total, multiplier uint64 = 0, 1
	for i := len(parts) - 1; i >= 0; i-- {
		secs, ms, err := parseTTMLSecondsAndMS(parts[i])
		if err != nil {
			return nil
		}
		total += (secs*1000 + ms) * multiplier
		multiplier *= 60
		if len(parts) == 3 && i == 1 {
			multiplier = 3600
		}
	}
	return &total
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
