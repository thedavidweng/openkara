package lyrics

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// xmlscan is a zero-copy XML tokenizer specialized for TTML input: element
// and attribute names, attribute values and character data are slices of the
// input string whenever no entity decoding or line-ending normalization is
// required. It implements the small XML subset TTML uses — elements,
// attributes, character data with entity references, CDATA sections,
// comments, processing instructions and namespace resolution — with the same
// namespace semantics as encoding/xml.

type scanTokenKind uint8

const (
	scanEOF scanTokenKind = iota
	scanStart
	scanEnd
	scanText
)

type scanAttr struct {
	space string
	local string
	value string
	raw   string // unresolved qname, used during namespace resolution
}

type scanToken struct {
	kind        scanTokenKind
	space       string
	local       string
	attrs       []scanAttr
	text        string
	selfClosing bool
}

type nsBinding struct {
	prefix string
	uri    string
}

type openElement struct {
	space  string
	local  string
	name   string
	nsMark int
}

type xmlScanner struct {
	data    string
	pos     int
	stack   []openElement
	ns      []nsBinding
	scratch []byte
	attrs   []scanAttr
	err     error
}

func newXMLScanner(data string) *xmlScanner {
	return &xmlScanner{data: data}
}

var errXMLSyntax = errors.New("not valid TTML XML")

func (s *xmlScanner) syntaxError(msg string) {
	if s.err == nil {
		s.err = errors.New("XML syntax error: " + msg)
	}
}

func isXMLNameByte(c byte) bool {
	return c == ':' || c == '_' || c == '-' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// validXMLChars reports whether s is free of the control characters XML 1.0
// forbids in character data and attribute values, matching encoding/xml,
// which rejects documents containing them.
func validXMLChars(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return false
		}
	}
	return true
}

// skipDeclaration advances past a `<!...>` declaration such as DOCTYPE,
// honoring quoted literals and the bracketed internal subset so a '>' inside
// either does not end the declaration early. Reports whether the closing
// '>' was found.
func (s *xmlScanner) skipDeclaration() bool {
	pos := s.pos + 2
	var quote byte
	depth := 0
	for pos < len(s.data) {
		c := s.data[pos]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '<' && strings.HasPrefix(s.data[pos:], "<!--"):
			// Comments inside the internal subset suspend quote scanning:
			// an apostrophe in prose must not start a quoted literal.
			end := strings.Index(s.data[pos+4:], "-->")
			if end < 0 {
				return false
			}
			pos += 4 + end + 3
			continue
		case c == '"' || c == '\'':
			quote = c
		case c == '[':
			depth++
		case c == ']':
			if depth > 0 {
				depth--
			}
		case c == '>' && depth == 0:
			s.pos = pos + 1
			return true
		}
		pos++
	}
	return false
}

// decodeEntities decodes entity references in raw, appending to scratch; it
// reports whether decoding was needed at all, so callers can keep the
// zero-copy slice when the input is clean.
func (s *xmlScanner) decodeEntities(raw string, normalize bool) (string, bool) {
	need := strings.IndexByte(raw, '&') >= 0
	if normalize && !need {
		for i := 0; i < len(raw); i++ {
			if raw[i] == '\r' {
				need = true
				break
			}
		}
	}
	if !need {
		return raw, false
	}
	s.scratch = s.scratch[:0]
	i := 0
	for i < len(raw) {
		c := raw[i]
		if c == '&' {
			semi := strings.IndexByte(raw[i:], ';')
			if semi < 0 {
				s.syntaxError("unterminated entity reference")
				return string(s.scratch), true
			}
			entity := raw[i+1 : i+semi]
			decoded := ""
			switch entity {
			case "amp":
				decoded = "&"
			case "lt":
				decoded = "<"
			case "gt":
				decoded = ">"
			case "apos":
				decoded = "'"
			case "quot":
				decoded = "\""
			default:
				if len(entity) > 1 && entity[0] == '#' {
					var cp uint64
					var err error
					if len(entity) > 2 && (entity[1] == 'x' || entity[1] == 'X') {
						cp, err = strconv.ParseUint(entity[2:], 16, 32)
					} else {
						cp, err = strconv.ParseUint(entity[1:], 10, 32)
					}
					if err != nil || cp == 0 || cp > utf8.MaxRune || cp >= 0xD800 && cp <= 0xDFFF {
						s.syntaxError("invalid character reference")
						return string(s.scratch), true
					}
					decoded = string(rune(cp))
				} else {
					s.syntaxError("undefined entity")
					return string(s.scratch), true
				}
			}
			s.scratch = append(s.scratch, decoded...)
			i += semi + 1
			continue
		}
		if normalize && c == '\r' {
			s.scratch = append(s.scratch, '\n')
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
			i++
			continue
		}
		s.scratch = append(s.scratch, c)
		i++
	}
	return string(s.scratch), true
}

// decodeAttrValue decodes an attribute value: entity references plus the XML
// whitespace normalization (tab, newline and carriage return each become a
// space).
func (s *xmlScanner) decodeAttrValue(raw string) string {
	need := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '&' || c == '\t' || c == '\n' || c == '\r' {
			need = true
			break
		}
	}
	if !need {
		return raw
	}
	s.scratch = s.scratch[:0]
	i := 0
	for i < len(raw) {
		c := raw[i]
		switch c {
		case '\t', '\n':
			s.scratch = append(s.scratch, ' ')
			i++
		case '\r':
			s.scratch = append(s.scratch, ' ')
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
			i++
		case '&':
			semi := strings.IndexByte(raw[i:], ';')
			if semi < 0 {
				s.syntaxError("unterminated entity reference")
				return string(s.scratch)
			}
			entity := raw[i+1 : i+semi]
			s.scratch = append(s.scratch, decodeEntityInto(s, entity)...)
			i += semi + 1
		default:
			s.scratch = append(s.scratch, c)
			i++
		}
	}
	return string(s.scratch)
}

func decodeEntityInto(s *xmlScanner, entity string) string {
	switch entity {
	case "amp":
		return "&"
	case "lt":
		return "<"
	case "gt":
		return ">"
	case "apos":
		return "'"
	case "quot":
		return "\""
	}
	if len(entity) > 1 && entity[0] == '#' {
		var cp uint64
		var err error
		if len(entity) > 2 && (entity[1] == 'x' || entity[1] == 'X') {
			cp, err = strconv.ParseUint(entity[2:], 16, 32)
		} else {
			cp, err = strconv.ParseUint(entity[1:], 10, 32)
		}
		if err != nil || cp == 0 || cp > utf8.MaxRune || cp >= 0xD800 && cp <= 0xDFFF {
			s.syntaxError("invalid character reference")
			return ""
		}
		return string(rune(cp))
	}
	s.syntaxError("undefined entity")
	return ""
}

func (s *xmlScanner) skipMarkup(start int, terminator string) int {
	idx := strings.Index(s.data[start:], terminator)
	if idx < 0 {
		s.syntaxError("unterminated markup")
		return len(s.data)
	}
	return start + idx + len(terminator)
}

func (s *xmlScanner) resolvePrefix(prefix string) (string, bool) {
	if prefix == "" {
		return "", false
	}
	if prefix == "xml" {
		return "http://www.w3.org/XML/1998/namespace", true
	}
	for i := len(s.ns) - 1; i >= 0; i-- {
		if s.ns[i].prefix == prefix {
			return s.ns[i].uri, true
		}
	}
	// encoding/xml keeps the unresolved prefix as the namespace name.
	return prefix, false
}

func (s *xmlScanner) defaultNS() string {
	for i := len(s.ns) - 1; i >= 0; i-- {
		if s.ns[i].prefix == "" {
			return s.ns[i].uri
		}
	}
	return ""
}

func splitQName(name string) (string, string) {
	if idx := strings.IndexByte(name, ':'); idx >= 0 {
		return name[:idx], name[idx+1:]
	}
	return "", name
}

func (s *xmlScanner) parseStartTag() scanToken {
	// s.pos is just past '<'
	nameStart := s.pos
	for s.pos < len(s.data) && isXMLNameByte(s.data[s.pos]) {
		s.pos++
	}
	name := s.data[nameStart:s.pos]
	if name == "" {
		s.syntaxError("expected element name")
		return scanToken{kind: scanEOF}
	}
	nsMark := len(s.ns)
	s.attrs = s.attrs[:0]
	selfClosing := false
	for {
		for s.pos < len(s.data) && (s.data[s.pos] == ' ' || s.data[s.pos] == '\t' || s.data[s.pos] == '\n' || s.data[s.pos] == '\r') {
			s.pos++
		}
		if s.pos >= len(s.data) {
			s.syntaxError("unterminated start tag")
			return scanToken{kind: scanEOF}
		}
		if s.data[s.pos] == '>' {
			s.pos++
			break
		}
		if s.data[s.pos] == '/' {
			if s.pos+1 < len(s.data) && s.data[s.pos+1] == '>' {
				s.pos += 2
				selfClosing = true
				break
			}
			s.syntaxError("unexpected '/' in tag")
			return scanToken{kind: scanEOF}
		}
		attrStart := s.pos
		for s.pos < len(s.data) && isXMLNameByte(s.data[s.pos]) {
			s.pos++
		}
		attrName := s.data[attrStart:s.pos]
		if attrName == "" {
			s.syntaxError("expected attribute name")
			return scanToken{kind: scanEOF}
		}
		for s.pos < len(s.data) && (s.data[s.pos] == ' ' || s.data[s.pos] == '\t' || s.data[s.pos] == '\n' || s.data[s.pos] == '\r') {
			s.pos++
		}
		if s.pos >= len(s.data) || s.data[s.pos] != '=' {
			s.syntaxError("expected '=' after attribute name")
			return scanToken{kind: scanEOF}
		}
		s.pos++
		for s.pos < len(s.data) && (s.data[s.pos] == ' ' || s.data[s.pos] == '\t' || s.data[s.pos] == '\n' || s.data[s.pos] == '\r') {
			s.pos++
		}
		if s.pos >= len(s.data) || (s.data[s.pos] != '"' && s.data[s.pos] != '\'') {
			s.syntaxError("expected quoted attribute value")
			return scanToken{kind: scanEOF}
		}
		quote := s.data[s.pos]
		s.pos++
		valueStart := s.pos
		idx := strings.IndexByte(s.data[s.pos:], quote)
		if idx < 0 {
			s.syntaxError("unterminated attribute value")
			return scanToken{kind: scanEOF}
		}
		if lt := strings.IndexByte(s.data[s.pos:s.pos+idx], '<'); lt >= 0 {
			s.syntaxError("'<' in attribute value")
			return scanToken{kind: scanEOF}
		}
		s.pos += idx
		rawValue := s.data[valueStart:s.pos]
		s.pos++
		// Namespace declarations apply to the element being parsed, so
		// collect them before resolving any names.
		if attrName == "xmlns" {
			s.ns = append(s.ns, nsBinding{prefix: "", uri: s.decodeAttrValue(rawValue)})
		} else if strings.HasPrefix(attrName, "xmlns:") {
			s.ns = append(s.ns, nsBinding{prefix: attrName[6:], uri: s.decodeAttrValue(rawValue)})
		} else {
			value := s.decodeAttrValue(rawValue)
			if !validXMLChars(value) {
				s.syntaxError("invalid character in attribute value")
				return scanToken{kind: scanEOF}
			}
			s.attrs = append(s.attrs, scanAttr{raw: attrName, value: value})
		}
	}
	prefix, local := splitQName(name)
	var space string
	if prefix != "" {
		space, _ = s.resolvePrefix(prefix)
	} else {
		space = s.defaultNS()
	}
	for i := range s.attrs {
		aprefix, alocal := splitQName(s.attrs[i].raw)
		aspace := ""
		if aprefix != "" {
			aspace, _ = s.resolvePrefix(aprefix)
		}
		s.attrs[i].space = aspace
		s.attrs[i].local = alocal
		s.attrs[i].raw = ""
	}
	// attrs is valid until the next call to next; callers consume it
	// synchronously.
	tok := scanToken{kind: scanStart, space: space, local: local, attrs: s.attrs}
	if selfClosing {
		s.ns = s.ns[:nsMark]
		tok.selfClosing = true
		return tok
	}
	s.stack = append(s.stack, openElement{space: space, local: local, name: name, nsMark: nsMark})
	return tok
}

func (s *xmlScanner) parseEndTag() scanToken {
	// s.pos is just past '</'
	for s.pos < len(s.data) && (s.data[s.pos] == ' ' || s.data[s.pos] == '\t') {
		s.pos++
	}
	nameStart := s.pos
	for s.pos < len(s.data) && isXMLNameByte(s.data[s.pos]) {
		s.pos++
	}
	name := s.data[nameStart:s.pos]
	for s.pos < len(s.data) && (s.data[s.pos] == ' ' || s.data[s.pos] == '\t' || s.data[s.pos] == '\n' || s.data[s.pos] == '\r') {
		s.pos++
	}
	if s.pos >= len(s.data) || s.data[s.pos] != '>' {
		s.syntaxError("expected '>' in end tag")
		return scanToken{kind: scanEOF}
	}
	s.pos++
	if len(s.stack) == 0 {
		s.syntaxError("unexpected end tag </" + name + ">")
		return scanToken{kind: scanEOF}
	}
	top := s.stack[len(s.stack)-1]
	if top.name != name {
		s.syntaxError("element </" + name + "> does not match <" + top.name + ">")
		return scanToken{kind: scanEOF}
	}
	s.stack = s.stack[:len(s.stack)-1]
	s.ns = s.ns[:top.nsMark]
	return scanToken{kind: scanEnd, space: top.space, local: top.local}
}

func (s *xmlScanner) parseText() scanToken {
	start := s.pos
	idx := strings.IndexByte(s.data[s.pos:], '<')
	if idx < 0 {
		s.pos = len(s.data)
	} else {
		s.pos += idx
	}
	raw := s.data[start:s.pos]
	text, _ := s.decodeEntities(raw, true)
	if !validXMLChars(text) {
		s.syntaxError("invalid character in character data")
		return scanToken{kind: scanEOF}
	}
	return scanToken{kind: scanText, text: text}
}

// next returns the next token. Self-closing elements surface as a start
// token followed by a synthesized end token.
func (s *xmlScanner) next() scanToken {
	if s.err != nil {
		return scanToken{kind: scanEOF}
	}
	if s.pos >= len(s.data) {
		if len(s.stack) > 0 {
			s.syntaxError("unclosed element <" + s.stack[len(s.stack)-1].name + ">")
		}
		return scanToken{kind: scanEOF}
	}
	if s.data[s.pos] == '<' {
		if s.pos+1 >= len(s.data) {
			s.syntaxError("unterminated tag")
			return scanToken{kind: scanEOF}
		}
		switch s.data[s.pos+1] {
		case '/':
			s.pos += 2
			return s.parseEndTag()
		case '?':
			s.pos = s.skipMarkup(s.pos+2, "?>")
			return s.next()
		case '!':
			if strings.HasPrefix(s.data[s.pos:], "<!--") {
				s.pos = s.skipMarkup(s.pos+4, "-->")
				return s.next()
			}
			if strings.HasPrefix(s.data[s.pos:], "<![CDATA[") {
				end := strings.Index(s.data[s.pos+9:], "]]>")
				if end < 0 {
					s.syntaxError("unterminated CDATA section")
					return scanToken{kind: scanEOF}
				}
				raw := s.data[s.pos+9 : s.pos+9+end]
				s.pos = s.pos + 9 + end + 3
				if !validXMLChars(raw) {
					s.syntaxError("invalid character in CDATA section")
					return scanToken{kind: scanEOF}
				}
				return scanToken{kind: scanText, text: raw}
			}
			// DOCTYPE and other declarations: skip to the closing '>',
			// ignoring '>' inside quoted literals and the internal subset.
			if !s.skipDeclaration() {
				s.syntaxError("unterminated declaration")
				return scanToken{kind: scanEOF}
			}
			return s.next()
		}
		s.pos++
		return s.parseStartTag()
	}
	return s.parseText()
}
