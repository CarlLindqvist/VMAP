package vmap

import (
	"bytes"
	"errors"
	"strconv"
	"unicode/utf8"
	"unsafe"
)

// byteStr converts b to a string without copying. The returned string
// shares memory with b; b must not be modified while the string is in use.
func byteStr(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

// Decoded text is collected in chunks that the returned strings point into.
// The first chunk is small and each new one is twice as large, up to the limit.
const (
	minTextChunk = 1 << 10
	maxTextChunk = 32 << 10
)

// nameEnd marks the bytes that end a tag name. prefixEnd marks ':' as well,
// which ends a namespace prefix.
var (
	nameEnd   = [256]bool{' ': true, '>': true, '/': true, '\t': true, '\n': true, '\r': true}
	prefixEnd = [256]bool{' ': true, '>': true, '/': true, '\t': true, '\n': true, '\r': true, ':': true}
)

// The delimiters of a CDATA section.
const cdataOpen = "<![CDATA["

var cdataClose = []byte("]]>")

// scan is a minimal byte scanner for VMAP/VAST XML.
type scan struct {
	data []byte
	pos  int

	// afterTag is the index right after the '>' of the start tag that next
	// returned last. It is 0 when there is no such tag: before the first
	// call to next, after an end tag, after a tag without '>', and once
	// endAttrs has moved past the attributes.
	afterTag int

	// decoded is the current chunk of decoded text. Returned strings point
	// into it, so it is only appended to within its capacity, and a full
	// chunk is replaced by a new one.
	decoded   []byte
	nextChunk int
}

// next finds the next XML tag. Returns the tag name as a slice of the
// input, whether it is an end tag, and whether it is self-closing.
// After return, pos is right after the tag name (before attrs and '>').
// For end tags, pos is advanced past '>'.
func (s *scan) next() (name []byte, isEnd, selfClose bool) {
	data := s.data
	s.afterTag = 0
	for {
		i := bytes.IndexByte(data[s.pos:], '<')
		if i < 0 {
			s.pos = len(data)
			return nil, false, false
		}
		p := s.pos + i + 1
		s.pos = p
		if p >= len(data) {
			return nil, false, false
		}

		c := data[p]
		if c == '?' || c == '!' {
			j := bytes.IndexByte(data[p:], '>')
			if j < 0 {
				s.pos = len(data)
				return nil, false, false
			}
			s.pos = p + j + 1
			continue
		}

		if c == '/' {
			isEnd = true
			p++
		}

		// The name runs to the first byte that ends it. A namespace prefix
		// (e.g. "vmap:" in "vmap:VMAP") is left out: the name starts after
		// the first ':'.
		start := p
		for p < len(data) && !prefixEnd[data[p]] {
			p++
		}
		if p < len(data) && data[p] == ':' {
			p++
			start = p
			for p < len(data) && !nameEnd[data[p]] {
				p++
			}
		}
		name = data[start:p]

		// Most tags end right after the name, which saves a search for '>'.
		gt := p
		if p >= len(data) || data[p] != '>' {
			j := bytes.IndexByte(data[p:], '>')
			if j < 0 {
				s.pos = p
				return name, isEnd, false
			}
			gt = p + j
		}

		if isEnd {
			s.pos = gt + 1
			return name, true, false
		}
		s.pos = p
		s.afterTag = gt + 1
		return name, false, gt > p && data[gt-1] == '/'
	}
}

// attr finds the value of the named attribute in the current tag,
// matching on the local name (after any namespace prefix).
// Must be called after next() and before endAttrs(). There is no value
// after an end tag or after endAttrs.
//
// A match is name="value" right after a space or, for a prefixed attribute
// such as xmlns:vmap, right after ':'. The first match after a space wins
// over any match after ':'.
func (s *scan) attr(name string) []byte {
	if s.afterTag == 0 {
		return nil
	}
	region := s.data[s.pos : s.afterTag-1]

	var prefixed []byte
	hasPrefixed := false
	// A match needs one byte before it, so the search starts at 1. Searching
	// for the first byte of the name skips indentation quickly.
	for from := 1; from < len(region); {
		i := bytes.IndexByte(region[from:], name[0])
		if i < 0 {
			break
		}
		at := from + i
		from = at + 1
		end := at + len(name)
		if end+2 > len(region) {
			break
		}
		if region[end] != '=' || region[end+1] != '"' || string(region[at:end]) != name {
			continue
		}
		before := region[at-1]
		if before != ' ' && (before != ':' || hasPrefixed) {
			continue
		}
		// Without a closing quote there is no value, and no later match
		// either, since a match contains a quote.
		closing := bytes.IndexByte(region[end+2:], '"')
		if closing < 0 {
			break
		}
		value := region[end+2 : end+2+closing]
		if before == ' ' {
			return value
		}
		prefixed, hasPrefixed = value, true
	}
	return prefixed
}

// endAttrs advances past the '>' of the current start tag. It does nothing
// after an end tag or when called again.
func (s *scan) endAttrs() {
	if s.afterTag > 0 {
		s.pos = s.afterTag
		s.afterTag = 0
	}
}

// text extracts text or CDATA content from the current position until the
// next '<'. Returns the raw bytes and whether it was CDATA.
func (s *scan) text() (content []byte, wasCDATA bool) {
	if s.pos >= len(s.data) {
		return nil, false
	}

	// Skip whitespace before checking for CDATA
	p := s.pos
	for p < len(s.data) && (s.data[p] == ' ' || s.data[p] == '\t' || s.data[p] == '\n' || s.data[p] == '\r') {
		p++
	}

	if p+len(cdataOpen) <= len(s.data) && string(s.data[p:p+len(cdataOpen)]) == cdataOpen {
		start := p + len(cdataOpen)
		end := bytes.Index(s.data[start:], cdataClose)
		if end < 0 {
			return nil, false
		}
		s.pos = start + end + len(cdataClose)
		return s.data[start : start+end], true
	}

	i := bytes.IndexByte(s.data[s.pos:], '<')
	if i < 0 {
		return nil, false
	}
	content = bytes.TrimSpace(s.data[s.pos : s.pos+i])
	s.pos += i
	if len(content) == 0 {
		return nil, false
	}
	return content, false
}

// textStr extracts text content and returns it as a decoded string.
func (s *scan) textStr() string {
	content, wasCDATA := s.text()
	if content == nil {
		return ""
	}
	if wasCDATA {
		return byteStr(content)
	}
	return s.decode(content)
}

// decode converts XML text bytes to a Go string, decoding entities the way
// xmlStringToString does. Zero-copy when no entities are present.
func (s *scan) decode(b []byte) string {
	amp := bytes.IndexByte(b, '&')
	if amp < 0 {
		return byteStr(b)
	}

	// Decoding never makes text longer, so len(b) bytes are always enough.
	if cap(s.decoded)-len(s.decoded) < len(b) {
		s.newChunk(len(b))
	}
	used := len(s.decoded)
	free := cap(s.decoded) - used
	dst := s.decoded[used:used]
	for amp >= 0 {
		dst = append(dst, b[:amp]...)
		b = b[amp+1:]

		// "&amp;" is by far the most common reference in URLs.
		if len(b) >= 4 && b[0] == 'a' && b[1] == 'm' && b[2] == 'p' && b[3] == ';' {
			dst = append(dst, '&')
			b = b[4:]
		} else {
			// The reference runs to the next ';', or to the end without one.
			ref := b
			if semi := indexSemicolon(b); semi >= 0 {
				ref, b = b[:semi], b[semi+1:]
			} else {
				b = nil
			}
			dst = utf8.AppendRune(dst, entity(ref))
		}
		amp = bytes.IndexByte(b, '&')
	}
	dst = append(dst, b...)

	// Reserve the bytes that were written, so that the next text goes after
	// them. Decoded text is never longer than its source, so it always fits
	// in the room made above. The check keeps the chunk intact even if that
	// rule were ever broken: the text would then be in an allocation of its
	// own.
	if len(dst) <= free {
		s.decoded = s.decoded[:used+len(dst)]
	}
	return byteStr(dst)
}

// indexSemicolon is bytes.IndexByte(b, ';') with a shortcut for the usual
// case of a short reference.
func indexSemicolon(b []byte) int {
	const short = 8
	for i := 0; i < len(b) && i < short; i++ {
		if b[i] == ';' {
			return i
		}
	}
	if len(b) <= short {
		return -1
	}
	if i := bytes.IndexByte(b[short:], ';'); i >= 0 {
		return short + i
	}
	return -1
}

// newChunk starts a text chunk with room for at least need bytes.
func (s *scan) newChunk(need int) {
	size := max(s.nextChunk, minTextChunk)
	s.nextChunk = min(2*size, maxTextChunk)

	// All text still to come is no longer than need plus the rest of the input.
	size = min(size, need+len(s.data)-s.pos)
	s.decoded = make([]byte, 0, max(size, need))
}

// entity returns the character for the reference between '&' and ';'.
func entity(ref []byte) rune {
	switch string(ref) {
	case "amp":
		return '&'
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "apos":
		return '\''
	case "quot":
		return '"'
	}
	if n := len(ref); n > 2 && n <= 8 && ref[0] == '#' && ref[1] == 'x' {
		// "#x" and up to six hexadecimal digits, which cannot overflow.
		var r rune
		for _, c := range ref[2:] {
			switch {
			case '0' <= c && c <= '9':
				r = r<<4 | rune(c-'0')
			case 'a' <= c && c <= 'f':
				r = r<<4 | rune(c-'a'+10)
			case 'A' <= c && c <= 'F':
				r = r<<4 | rune(c-'A'+10)
			default:
				return entitySlow(ref)
			}
		}
		return r
	}
	return entitySlow(ref)
}

// entitySlow handles every reference that entity has no shortcut for, with
// the rules of xmlStringToString: '#' and 'x' are dropped wherever they are.
func entitySlow(ref []byte) rune {
	code := make([]byte, 0, 16)
	for _, c := range ref {
		if c != '#' && c != 'x' {
			code = append(code, c)
		}
	}
	return decodeSpecialCharacterFromHexCode(code)
}

// --- Top-level decoders ---

// DecodeVmapScan decodes a VMAP document using direct byte scanning.
// String fields in the returned struct may reference the input slice;
// the input must not be modified while the result is in use.
//
// Strings that had entities reference buffers of decoded text instead, which
// several strings share and which are never written again. The fields of
// the result can be replaced freely. A string that is kept after the result
// is dropped keeps the whole input or its buffer alive (up to 32 KiB, or the
// size of the text if that is larger), so clone the ones that are kept for
// long.
func DecodeVmapScan(input []byte) (VMAP, error) {
	var vmap VMAP
	s := scan{data: input}
	found := false

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			continue
		}

		switch string(name) {
		case "VMAP":
			found = true
			if v := s.attr("version"); v != nil {
				vmap.Version = byteStr(v)
			}
			if v := s.attr("vmap"); v != nil {
				vmap.Vmap = byteStr(v)
				vmap.XMLName.Space = byteStr(v)
			}
			vmap.XMLName.Local = "VMAP"
			s.endAttrs()
		case "AdBreak":
			vmap.AdBreaks = append(vmap.AdBreaks, scanAdBreak(&s, selfClose))
		}
	}

	if !found {
		return vmap, errors.New("no VMAP token found in document")
	}
	return vmap, nil
}

// DecodeVastScan decodes a VAST document using direct byte scanning.
// The returned strings reference the input and shared buffers in the same
// way as those of DecodeVmapScan.
func DecodeVastScan(input []byte) (VAST, error) {
	var vast VAST
	s := scan{data: input}
	found := false

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			continue
		}
		if string(name) == "VAST" {
			// A self-closing root does not replace one that is decoded.
			if selfClose && found {
				break
			}
			found = true
			vast = scanVast(&s, selfClose)
		}
	}

	if !found {
		return vast, errors.New("no VAST token found in document")
	}
	return vast, nil
}

// --- Per-element scanners ---
//
// Each one is called for a start tag. empty is set for a self-closing tag,
// which has attributes but no content: the elements after it are not its own.

func scanAdBreak(s *scan, empty bool) AdBreak {
	var ab AdBreak
	ab.AdSource = &AdSource{VASTData: &VASTData{}}

	if v := s.attr("breakId"); v != nil {
		ab.Id = byteStr(v)
	}
	if v := s.attr("breakType"); v != nil {
		ab.BreakType = byteStr(v)
	}
	if v := s.attr("timeOffset"); v != nil {
		_ = ab.TimeOffset.UnmarshalText(v)
	}
	s.endAttrs()
	if empty {
		return ab
	}

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "AdBreak" {
				break
			}
			continue
		}
		switch string(name) {
		case "VAST":
			vast := scanVast(s, selfClose)
			ab.AdSource.VASTData.VAST = &vast
		case "Tracking":
			if ab.TrackingEvents == nil {
				ab.TrackingEvents = []TrackingEvent{}
			}
			var t TrackingEvent
			if v := s.attr("event"); v != nil {
				t.Event = byteStr(v)
			}
			s.endAttrs()
			t.Text = s.textStr()
			ab.TrackingEvents = append(ab.TrackingEvents, t)
		}
	}
	return ab
}

func scanVast(s *scan, empty bool) VAST {
	var vast VAST
	if v := s.attr("version"); v != nil {
		vast.Version = byteStr(v)
	}
	s.endAttrs()
	if empty {
		return vast
	}

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "VAST" {
				break
			}
			continue
		}
		if string(name) == "Ad" {
			vast.Ad = append(vast.Ad, scanAd(s, selfClose))
		}
	}
	return vast
}

func scanAd(s *scan, empty bool) Ad {
	var ad Ad
	if v := s.attr("id"); v != nil {
		ad.Id = byteStr(v)
	}
	if v := s.attr("sequence"); v != nil {
		ad.Sequence, _ = strconv.Atoi(byteStr(v))
	}
	s.endAttrs()
	if empty {
		return ad
	}

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "Ad" {
				break
			}
			continue
		}
		if string(name) == "InLine" {
			inline := scanInLine(s, selfClose)
			ad.InLine = &inline
		}
	}
	return ad
}

func scanInLine(s *scan, empty bool) InLine {
	var inline InLine
	s.endAttrs()
	if empty {
		return inline
	}

	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "InLine" {
				break
			}
			continue
		}
		switch string(name) {
		case "Creative":
			inline.Creatives = append(inline.Creatives, scanCreative(s, selfClose))
		case "Impression":
			var imp Impression
			if v := s.attr("id"); v != nil {
				imp.Id = byteStr(v)
			}
			s.endAttrs()
			imp.Text = s.textStr()
			inline.Impression = append(inline.Impression, imp)
		case "AdSystem":
			s.endAttrs()
			inline.AdSystem = s.textStr()
		case "AdTitle":
			s.endAttrs()
			inline.AdTitle = s.textStr()
		case "Extension":
			inline.Extensions = append(inline.Extensions, scanExtension(s, selfClose))
		case "Error":
			s.endAttrs()
			inline.Error = &Error{Value: s.textStr()}
		}
	}
	return inline
}

func scanCreative(s *scan, empty bool) Creative {
	var c Creative
	if v := s.attr("id"); v != nil {
		c.Id = byteStr(v)
	}
	if v := s.attr("adId"); v != nil {
		c.AdId = byteStr(v)
	}
	s.endAttrs()
	if empty {
		return c
	}

	for {
		name, isEnd, _ := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "Creative" {
				break
			}
			continue
		}
		switch string(name) {
		case "UniversalAdId":
			var uaid UniversalAdId
			if v := s.attr("idRegistry"); v != nil {
				uaid.IdRegistry = byteStr(v)
			}
			s.endAttrs()
			uaid.Id = s.textStr()
			c.UniversalAdId = &uaid
		case "Tracking":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var t TrackingEvent
			if v := s.attr("event"); v != nil {
				t.Event = byteStr(v)
			}
			s.endAttrs()
			t.Text = s.textStr()
			c.Linear.TrackingEvents = append(c.Linear.TrackingEvents, t)
		case "ClickThrough":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			c.Linear.ClickThrough = &ClickThrough{}
			if v := s.attr("id"); v != nil {
				c.Linear.ClickThrough.Id = byteStr(v)
			}
			s.endAttrs()
			c.Linear.ClickThrough.Text = s.textStr()
		case "ClickTracking":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var ct ClickTracking
			if v := s.attr("id"); v != nil {
				ct.Id = byteStr(v)
			}
			s.endAttrs()
			ct.Text = s.textStr()
			c.Linear.ClickTracking = append(c.Linear.ClickTracking, ct)
		case "Duration":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			s.endAttrs()
			content, wasCDATA := s.text()
			if content != nil {
				if wasCDATA || bytes.IndexByte(content, '&') < 0 {
					_ = c.Linear.Duration.UnmarshalText(content)
				} else {
					var buf [64]byte
					cp := append(buf[:0], content...)
					_ = c.Linear.Duration.UnmarshalText(xmlStringToString(cp))
				}
			}
		case "MediaFile":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var m MediaFile
			if v := s.attr("bitrate"); v != nil {
				m.Bitrate, _ = strconv.Atoi(byteStr(v))
			}
			if v := s.attr("height"); v != nil {
				m.Height, _ = strconv.Atoi(byteStr(v))
			}
			if v := s.attr("width"); v != nil {
				m.Width, _ = strconv.Atoi(byteStr(v))
			}
			if v := s.attr("delivery"); v != nil {
				m.Delivery = byteStr(v)
			}
			if v := s.attr("type"); v != nil {
				m.MediaType = byteStr(v)
			}
			if v := s.attr("codec"); v != nil {
				m.Codec = byteStr(v)
			}
			s.endAttrs()
			m.Text = s.textStr()
			c.Linear.MediaFiles = append(c.Linear.MediaFiles, m)
		}
	}
	return c
}

func scanExtension(s *scan, empty bool) Extension {
	var ext Extension
	if v := s.attr("type"); v != nil {
		ext.ExtensionType = byteStr(v)
	}
	s.endAttrs()
	if empty {
		return ext
	}

	for {
		name, isEnd, _ := s.next()
		if name == nil {
			break
		}
		if isEnd {
			if string(name) == "Extension" {
				break
			}
			continue
		}
		if string(name) == "CreativeParameter" {
			var par CreativeParameter
			if v := s.attr("creativeId"); v != nil {
				par.CreativeId = byteStr(v)
			}
			if v := s.attr("name"); v != nil {
				par.Name = byteStr(v)
			}
			if v := s.attr("type"); v != nil {
				par.CreativeParameterType = byteStr(v)
			}
			s.endAttrs()
			par.Value = s.textStr()
			ext.CreativeParameters = append(ext.CreativeParameters, par)
		}
	}
	return ext
}
