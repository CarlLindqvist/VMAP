package vmap

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/CarlLindqvist/xmltokenizer"
)

func DecodeVast(input []byte) (VAST, error) {
	var vast VAST
	found := false
	f := bytes.NewReader([]byte(input))

	tok := xmltokenizer.New(f, xmltokenizer.WithAttrBufferSize(5))

	for {
		token, err := tok.Token() // Token is only valid until next tok.Token() invocation (short-lived object).
		if err == io.EOF {
			break
		}
		if err != nil {
			return vast, err
		}
		switch string(token.Name.Local) {
		case "VAST":
			found = true
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = vast.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return vast, err
			}
		}
	}

	if !found {
		return vast, errors.New("no VAST token found in document")
	}
	return vast, nil
}

func DecodeVmap(input []byte) (VMAP, error) {
	var vmap VMAP
	found := false

	f := bytes.NewReader([]byte(input))

	tok := xmltokenizer.New(f, xmltokenizer.WithAttrBufferSize(5))

	for {
		token, err := tok.Token() // Token is only valid until next tok.Token() invocation (short-lived object).
		if err == io.EOF {
			break
		}
		if err != nil {
			return vmap, err
		}
		switch string(token.Name.Local) {
		case "VMAP":
			found = true
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "version":
					vmap.Version = string(xmlStringToString(attr.Value))
				case "vmap":
					vmap.Vmap = string(xmlStringToString(attr.Value))
					vmap.XMLName.Space = vmap.Vmap
				}
				vmap.XMLName.Local = "VMAP"
			}

		case "AdBreak":
			var adBreak AdBreak
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = adBreak.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return vmap, err
			}
			vmap.AdBreaks = append(vmap.AdBreaks, adBreak)
		}
	}

	if !found {
		return vmap, errors.New("no VMAP token found in document")
	}
	return vmap, nil
}

func (adBreak *AdBreak) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	adBreak.AdSource = &AdSource{
		VASTData: &VASTData{},
	}
	var err error
	for i := range se.Attrs {
		attr := &se.Attrs[i]
		switch string(attr.Name.Local) {
		case "breakId":
			adBreak.Id = string(xmlStringToString(attr.Value))
		case "breakType":
			adBreak.BreakType = string(xmlStringToString(attr.Value))
		case "timeOffset":
			err = adBreak.TimeOffset.UnmarshalText(xmlStringToString(attr.Value))
			if err != nil {
				return err
			}
		}
	}

	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}
		switch string(token.Name.Local) {
		case "VAST":
			var vast VAST
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = vast.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return err
			}
			adBreak.AdSource.VASTData.VAST = &vast
		case "Tracking":
			if adBreak.TrackingEvents == nil {
				adBreak.TrackingEvents = []TrackingEvent{}
			}
			var t TrackingEvent
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "event":
					t.Event = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				t.Text = string(token.Data)
			} else {
				t.Text = string(xmlStringToString(token.Data))
			}
			adBreak.TrackingEvents = append(adBreak.TrackingEvents, t)
		}
	}
}

func (vast *VAST) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	for i := range se.Attrs {
		attr := &se.Attrs[i]
		switch string(attr.Name.Local) {
		case "version":
			vast.Version = string(xmlStringToString(attr.Value))
		}
	}

	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}
		switch string(token.Name.Local) {
		case "Ad":
			var ad Ad
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = ad.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return err
			}
			vast.Ad = append(vast.Ad, ad)
		}
	}
}

func (ad *Ad) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	for i := range se.Attrs {
		attr := &se.Attrs[i]
		switch string(attr.Name.Local) {
		case "sequence":
			seq, err := strconv.Atoi(string(xmlStringToString(attr.Value)))
			if err != nil {
				return err
			}
			ad.Sequence = seq
		case "id":
			ad.Id = string(xmlStringToString(attr.Value))
		}
	}

	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}
		switch string(token.Name.Local) {
		case "InLine":
			var inline InLine
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = inline.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return err
			}
			ad.InLine = &inline
		}
	}
}

func (inline *InLine) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}
		switch string(token.Name.Local) {
		case "Creative":
			var c Creative
			se := xmltokenizer.GetToken().Copy(token)
			err = c.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return err
			}
			inline.Creatives = append(inline.Creatives, c)
		case "Impression":
			var imp Impression
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "id":
					imp.Id = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				imp.Text = string(token.Data)
			} else {
				imp.Text = string(xmlStringToString(token.Data))
			}
			inline.Impression = append(inline.Impression, imp)
		case "AdSystem":
			if token.WasCDATA {
				inline.AdSystem = string(token.Data)
			} else {
				inline.AdSystem = string(xmlStringToString(token.Data))
			}
		case "AdTitle":
			if token.WasCDATA {
				inline.AdTitle = string(token.Data)
			} else {
				inline.AdTitle = string(xmlStringToString(token.Data))
			}
		case "Extension":
			var e Extension
			// Reuse Token object in the sync.Pool since we only use it temporarily.
			se := xmltokenizer.GetToken().Copy(token)
			err = e.UnmarshalToken(tok, se)
			xmltokenizer.PutToken(se) // Put back to sync.Pool.
			if err != nil {
				return err
			}
			inline.Extensions = append(inline.Extensions, e)
		case "Error":
			var er Error
			er.Value = string(token.Data)
			if token.WasCDATA {
				er.Value = string(token.Data)
			} else {
				er.Value = string(xmlStringToString(token.Data))
			}
			inline.Error = &er
		}
	}
}

func (c *Creative) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	for i := range se.Attrs {
		attr := &se.Attrs[i]
		switch string(attr.Name.Local) {
		case "id":
			c.Id = string(xmlStringToString(attr.Value))
		case "adId":
			c.AdId = string(xmlStringToString(attr.Value))
		case "sequence":
			//TODO
		}
	}

	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}

		switch string(token.Name.Local) {
		case "UniversalAdId":
			var uaid UniversalAdId
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "idRegistry":
					uaid.IdRegistry = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				uaid.Id = string(token.Data)
			} else {
				uaid.Id = string(xmlStringToString(token.Data))
			}
			c.UniversalAdId = &uaid
		case "Tracking":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var t TrackingEvent
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "event":
					t.Event = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				t.Text = string(token.Data)
			} else {
				t.Text = string(xmlStringToString(token.Data))
			}
			c.Linear.TrackingEvents = append(c.Linear.TrackingEvents, t)
		case "ClickThrough":
			c.Linear.ClickThrough = &ClickThrough{}
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "id":
					c.Linear.ClickThrough.Id = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				c.Linear.ClickThrough.Text = string(token.Data)
			} else {
				c.Linear.ClickThrough.Text = string(xmlStringToString(token.Data))
			}
		case "ClickTracking":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var ct ClickTracking
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "id":
					ct.Id = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				ct.Text = string(token.Data)
			} else {
				ct.Text = string(xmlStringToString(token.Data))
			}
			c.Linear.ClickTracking = append(c.Linear.ClickTracking, ct)
		case "Duration":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			if token.WasCDATA {
				err = c.Linear.Duration.UnmarshalText(token.Data)
			} else {
				err = c.Linear.Duration.UnmarshalText(xmlStringToString(token.Data))
			}

			if err != nil {
				return err
			}
		case "MediaFile":
			if c.Linear == nil {
				c.Linear = &Linear{}
			}
			var m MediaFile
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "bitrate":
					m.Bitrate, err = strconv.Atoi(string(xmlStringToString(attr.Value)))
					if err != nil {
						return err
					}
				case "height":
					m.Height, err = strconv.Atoi(string(xmlStringToString(attr.Value)))
					if err != nil {
						return err
					}
				case "width":
					m.Width, err = strconv.Atoi(string(xmlStringToString(attr.Value)))
					if err != nil {
						return err
					}
				case "delivery":
					m.Delivery = string(xmlStringToString(attr.Value))
				case "type":
					m.MediaType = string(xmlStringToString(attr.Value))
				case "codec":
					m.Codec = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				m.Text = string(token.Data)
			} else {
				m.Text = string(xmlStringToString(token.Data))
			}
			c.Linear.MediaFiles = append(c.Linear.MediaFiles, m)
		}
	}
}

func (ext *Extension) UnmarshalToken(tok *xmltokenizer.Tokenizer, se *xmltokenizer.Token) error {
	for i := range se.Attrs {
		attr := &se.Attrs[i]
		switch string(attr.Name.Local) {
		case "type":
			ext.ExtensionType = string(xmlStringToString(attr.Value))
		}
	}

	// A self-closing tag has no content: what follows it is not its own.
	if se.SelfClosing {
		return nil
	}

	for {
		token, err := tok.Token()
		if err != nil {
			return err
		}
		if token.IsEndElementOf(se) { // Reach desired EndElement
			return nil
		}
		if token.IsEndElement { // Ignore child's EndElements
			continue
		}

		switch string(token.Name.Local) {
		case "CreativeParameter":
			var par CreativeParameter
			for i := range token.Attrs {
				attr := &token.Attrs[i]
				switch string(attr.Name.Local) {
				case "creativeId":
					par.CreativeId = string(xmlStringToString(attr.Value))
				case "name":
					par.Name = string(xmlStringToString(attr.Value))
				case "type":
					par.CreativeParameterType = string(xmlStringToString(attr.Value))
				}
			}
			if token.WasCDATA {
				par.Value = string(token.Data)
			} else {
				par.Value = string(xmlStringToString(token.Data))
			}
			ext.CreativeParameters = append(ext.CreativeParameters, par)
		}
	}
}

// xmlStringToString decodes the references in input and returns the decoded
// text. It writes the text over input: decoded text is never longer than its
// source. See appendDecoded for the rules.
func xmlStringToString(input []byte) []byte {
	amp := bytes.IndexByte(input, '&')
	if amp < 0 {
		return input
	}
	return appendDecoded(input[:amp], input[amp:])
}

// appendDecoded appends text to dst, with each reference in it replaced by
// the character it stands for:
//
//   - &amp; &lt; &gt; &apos; and &quot; give & < > ' and "
//   - &#38; and &#x26; give the character with that number, which is decimal
//     or, after an 'x', hexadecimal
//
// Everything else is kept as written: a name that is not one of those five,
// a '&' on its own, a reference without its ';', and a number that is not a
// character XML allows, such as &#0;.
//
// That is what encoding/xml gives for text it accepts when it is not strict.
// It gives U+FFFD for the number of a surrogate, such as &#xD800;, and so
// does this.
//
// dst can be the start of the array that holds text: what is written never
// gets ahead of what is read, as no reference is shorter than its character.
func appendDecoded(dst, text []byte) []byte {
next:
	for len(text) > 0 {
		// The references in a URL are close together, so the first 32 bytes
		// after one are searched and copied eight at a time. The calls below
		// take longer to start, and pay off when the next one is further away.
		for range 4 {
			if len(text) < 8 || cap(dst)-len(dst) < 8 {
				break
			}
			word := binary.LittleEndian.Uint64(text)
			end := len(dst)
			room := dst[end : end+8]
			amps := bytesEqual(word, '&')
			if amps == 0 {
				binary.LittleEndian.PutUint64(room, word)
				dst, text = dst[:end+8], text[8:]
				continue
			}

			// Only the bytes before the '&' are written. The others are put
			// back as they were: they can be text that is not read yet.
			n := bits.TrailingZeros64(amps) / 8
			after := ^uint64(0) << (8 * n)
			binary.LittleEndian.PutUint64(room, word&^after|binary.LittleEndian.Uint64(room)&after)
			dst, text = appendReference(dst[:end+n], text[n:])
			continue next
		}
		amp := bytes.IndexByte(text, '&')
		if amp < 0 {
			return append(dst, text...)
		}
		dst, text = appendReference(append(dst, text[:amp]...), text[amp:])
	}
	return dst
}

// bytesEqual returns a word whose lowest set bit is the highest bit of the
// first byte of word that is c, or 0 if none is. Bits above that one can be
// set for bytes that are not c.
func bytesEqual(word uint64, c byte) uint64 {
	const ones, highBits = 0x0101010101010101, 0x8080808080808080
	diff := word ^ ones*uint64(c)
	return (diff - ones) &^ diff & highBits
}

// appendReference appends the character of the reference that text starts
// with to dst, and returns dst and the text after the reference. text[0] is
// '&'.
func appendReference(dst, text []byte) (decoded, rest []byte) {
	// "&amp;" is by far the most common reference in URLs, so it is read
	// here, without a call.
	if len(text) >= 5 && string(text[1:5]) == "amp;" {
		return append(dst, '&'), text[5:]
	}
	r, n := reference(text)
	return utf8.AppendRune(dst, r), text[n:]
}

// reference reads the reference that b starts with, for every reference but
// "&amp;", which appendReference reads itself. b[0] is '&'. It returns the
// character and the length of the reference, or '&' and 1 if b does not
// start with a reference: the '&' is then text.
func reference(b []byte) (r rune, n int) {
	if len(b) < 4 {
		return '&', 1 // "&lt;" and "&#9;" are the shortest
	}
	if b[1] == '#' {
		return charReference(b)
	}
	switch {
	case string(b[1:4]) == "lt;":
		return '<', 4
	case string(b[1:4]) == "gt;":
		return '>', 4
	case len(b) >= 6 && string(b[1:6]) == "apos;":
		return '\'', 6
	case len(b) >= 6 && string(b[1:6]) == "quot;":
		return '"', 6
	}
	return '&', 1
}

// charReference is reference for b that starts with "&#" and has at least
// four bytes.
func charReference(b []byte) (r rune, n int) {
	i, base := 2, rune(10)
	if b[2] == 'x' {
		i, base = 3, 16
	}
	for ; i < len(b); i++ {
		var digit rune
		switch c := b[i]; {
		case '0' <= c && c <= '9':
			digit = rune(c - '0')
		case base == 16 && 'a' <= c && c <= 'f':
			digit = rune(c-'a') + 10
		case base == 16 && 'A' <= c && c <= 'F':
			digit = rune(c-'A') + 10
		case c == ';' && refersToChar(r):
			// Without a digit r is 0, which is not a character.
			return r, i + 1
		default:
			return '&', 1
		}
		// Stopping here keeps the number from overflowing, whatever the
		// number of digits.
		if r = r*base + digit; r > unicode.MaxRune {
			break
		}
	}
	return '&', 1
}

// refersToChar reports whether a character reference can have the number r,
// which is at most unicode.MaxRune. That is the characters of XML and the
// surrogates. For a surrogate the character is U+FFFD, which is what writing
// one as UTF-8 gives.
func refersToChar(r rune) bool {
	return r >= 0x20 && r != 0xFFFE && r != 0xFFFF || r == '\t' || r == '\n' || r == '\r'
}
