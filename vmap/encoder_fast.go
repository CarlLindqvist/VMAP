package vmap

import (
	"encoding/binary"
	"math/bits"
	"slices"
	"strconv"
)

// MarshalVmap marshals a VMAP to XML, producing output identical to encoding/xml.Marshal.
func MarshalVmap(v *VMAP) ([]byte, error) {
	buf := make([]byte, 0, 256*1024)
	buf = appendVMAP(buf, v)
	return buf, nil
}

// MarshalVmapAppend appends the XML encoding of a VMAP to buf and returns the extended buffer.
// This allows callers to manage buffer lifecycle (e.g. via sync.Pool) for reduced allocations.
func MarshalVmapAppend(buf []byte, v *VMAP) ([]byte, error) {
	return appendVMAP(buf, v), nil
}

// MarshalVast marshals a VAST to XML, producing output identical to encoding/xml.Marshal.
func MarshalVast(v *VAST) ([]byte, error) {
	buf := make([]byte, 0, 128*1024)
	buf = appendVAST(buf, v)
	return buf, nil
}

// MarshalVastAppend appends the XML encoding of a VAST to buf and returns the extended buffer.
// This allows callers to manage buffer lifecycle (e.g. via sync.Pool) for reduced allocations.
func MarshalVastAppend(buf []byte, v *VAST) ([]byte, error) {
	return appendVAST(buf, v), nil
}

// --- escape helpers ---

// escText escapes text content, matching encoding/xml.EscapeText.
func escText(buf []byte, s string) []byte {
	return appendEscaped(buf, s)
}

// escAttr escapes attribute values, matching encoding/xml attribute escaping.
func escAttr(buf []byte, s string) []byte {
	return appendEscaped(buf, s)
}

// appendEscaped appends s to buf, with each character that needs it replaced
// by a reference.
//
// The characters to replace in a URL are close together, so finding and
// copying what is between them eight bytes at a time beats looking at each
// byte and a call for each copy.
func appendEscaped(buf []byte, s string) []byte {
	text := []byte(s) // not a copy, as text is only read
	for len(text) >= 8 {
		if cap(buf)-len(buf) < 8 {
			buf = slices.Grow(buf, len(text))
		}

		// The whole word is written, and then what is after the first
		// character to replace is written over. That is never less than what
		// is left of the word, as no replacement is shorter than its
		// character, so nothing is written past the end of the result.
		word := binary.LittleEndian.Uint64(text)
		end := len(buf)
		binary.LittleEndian.PutUint64(buf[end:end+8], word)
		found := findEscapable(word)
		if found == 0 {
			buf, text = buf[:end+8], text[8:]
			continue
		}
		n := bits.TrailingZeros64(found) / 8
		buf = appendEscapedByte(buf[:end+n], text[n])
		text = text[n+1:]
	}
	for _, c := range text {
		if c > '>' || escapable>>c&1 == 0 {
			buf = append(buf, c)
			continue
		}
		buf = appendEscapedByte(buf, c)
	}
	return buf
}

// escapable has the bit set for each character that appendEscapedByte
// replaces.
const escapable = uint64(1<<'"' | 1<<'&' | 1<<'<' | 1<<'>' | 1<<'\t' | 1<<'\n' | 1<<'\r')

// findEscapable returns a word whose lowest set bit is the highest bit of the
// first byte of word that appendEscapedByte may replace, or 0 if there is
// none. Those are '"', '&', '<', '>' and everything below a space. Bits above
// that one can be set for other bytes.
func findEscapable(word uint64) uint64 {
	const ones, highBits = 0x0101010101010101, 0x8080808080808080

	// '"' and '&' differ in one bit, and so do '<' and '>'. With that bit set
	// in every byte, one comparison finds both.
	quoteOrAmp := (word | ones*('"'^'&')) ^ ones*('"'|'&')
	lessOrGreater := (word | ones*('<'^'>')) ^ ones*('<'|'>')
	return ((quoteOrAmp-ones)&^quoteOrAmp |
		(lessOrGreater-ones)&^lessOrGreater |
		(word-ones*' ')&^word) & highBits
}

// appendEscapedByte appends c, or the reference that replaces it, to buf.
func appendEscapedByte(buf []byte, c byte) []byte {
	switch c {
	case '&':
		return append(buf, "&amp;"...)
	case '<':
		return append(buf, "&lt;"...)
	case '>':
		return append(buf, "&gt;"...)
	case '"':
		return append(buf, "&#34;"...)
	case '\t':
		return append(buf, "&#x9;"...)
	case '\n':
		return append(buf, "&#xA;"...)
	case '\r':
		return append(buf, "&#xD;"...)
	}
	return append(buf, c)
}

// --- duration / time offset helpers (allocation-free) ---

func append2dig(buf []byte, n int) []byte {
	return append(buf, byte('0'+n/10), byte('0'+n%10))
}

func append3dig(buf []byte, n int) []byte {
	return append(buf, byte('0'+n/100), byte('0'+(n/10)%10), byte('0'+n%10))
}

func appendDuration(buf []byte, d Duration) []byte {
	dur := d.Duration
	if dur == 0 {
		return append(buf, "00:00:00"...)
	}
	h := int(dur.Hours())
	m := int(dur.Minutes()) % 60
	s := int(dur.Seconds()) % 60
	ms := int(dur.Milliseconds()) % 1000
	buf = append2dig(buf, h)
	buf = append(buf, ':')
	buf = append2dig(buf, m)
	buf = append(buf, ':')
	buf = append2dig(buf, s)
	if ms > 0 {
		buf = append(buf, '.')
		buf = append3dig(buf, ms)
	}
	return buf
}

func appendTimeOffset(buf []byte, to TimeOffset) []byte {
	if to.Duration != nil {
		return appendDuration(buf, *to.Duration)
	}
	if to.Position != 0 {
		buf = append(buf, '#')
		return strconv.AppendInt(buf, int64(to.Position), 10)
	}
	if to.Percent != 0 {
		buf = strconv.AppendFloat(buf, float64(to.Percent*100), 'f', 6, 32)
		return append(buf, '%')
	}
	return buf
}

// --- struct encoders ---
// Field and attribute order matches encoding/xml.Marshal exactly.

func appendVMAP(buf []byte, v *VMAP) []byte {
	// XMLName tag is xml:"VMAP" (name only) — xml.Marshal does not output xmlns
	buf = append(buf, `<VMAP vmap="`...)
	buf = escAttr(buf, v.Vmap)
	buf = append(buf, `" version="`...)
	buf = escAttr(buf, v.Version)
	buf = append(buf, '"', '>')

	// chardata (Text field, before child elements, matching xml.Marshal field order)
	buf = escText(buf, v.Text)

	for i := range v.AdBreaks {
		buf = appendAdBreak(buf, &v.AdBreaks[i])
	}
	buf = append(buf, "</VMAP>"...)
	return buf
}

func appendAdBreak(buf []byte, ab *AdBreak) []byte {
	// attrs: breakId, breakType, timeOffset
	buf = append(buf, `<AdBreak breakId="`...)
	buf = escAttr(buf, ab.Id)
	buf = append(buf, `" breakType="`...)
	buf = escAttr(buf, ab.BreakType)
	buf = append(buf, `" timeOffset="`...)
	buf = appendTimeOffset(buf, ab.TimeOffset)
	buf = append(buf, '"', '>')

	// child elements in field order: AdSource, TrackingEvents
	if ab.AdSource != nil {
		buf = appendAdSource(buf, ab.AdSource)
	}
	// Wrapper always emitted for nested path xml:"TrackingEvents>Tracking"
	buf = append(buf, "<TrackingEvents>"...)
	for i := range ab.TrackingEvents {
		buf = appendTracking(buf, &ab.TrackingEvents[i])
	}
	buf = append(buf, "</TrackingEvents>"...)
	buf = append(buf, "</AdBreak>"...)
	return buf
}

func appendAdSource(buf []byte, as *AdSource) []byte {
	buf = append(buf, "<AdSource>"...)
	if as.VASTData != nil {
		buf = append(buf, "<VASTAdData>"...)
		if as.VASTData.VAST != nil {
			buf = appendVAST(buf, as.VASTData.VAST)
		}
		buf = append(buf, "</VASTAdData>"...)
	}
	buf = append(buf, "</AdSource>"...)
	return buf
}

func appendVAST(buf []byte, v *VAST) []byte {
	// attrs: xsi, noNamespaceSchemaLocation, version
	buf = append(buf, `<VAST xsi="`...)
	buf = escAttr(buf, v.Xsi)
	buf = append(buf, `" noNamespaceSchemaLocation="`...)
	buf = escAttr(buf, v.NoNamespaceSchemaLocation)
	buf = append(buf, `" version="`...)
	buf = escAttr(buf, v.Version)
	buf = append(buf, '"', '>')

	// chardata
	buf = escText(buf, v.Text)

	for i := range v.Ad {
		buf = appendAd(buf, &v.Ad[i])
	}
	buf = append(buf, "</VAST>"...)
	return buf
}

func appendAd(buf []byte, ad *Ad) []byte {
	buf = append(buf, `<Ad id="`...)
	buf = escAttr(buf, ad.Id)
	buf = append(buf, `" sequence="`...)
	buf = strconv.AppendInt(buf, int64(ad.Sequence), 10)
	buf = append(buf, '"', '>')

	if ad.InLine != nil {
		buf = appendInLine(buf, ad.InLine)
	}
	buf = append(buf, "</Ad>"...)
	return buf
}

func appendInLine(buf []byte, il *InLine) []byte {
	buf = append(buf, "<InLine>"...)

	// field order: AdSystem, AdTitle, Impression, Creatives, Extensions, Error
	buf = append(buf, "<AdSystem>"...)
	buf = escText(buf, il.AdSystem)
	buf = append(buf, "</AdSystem>"...)

	buf = append(buf, "<AdTitle>"...)
	buf = escText(buf, il.AdTitle)
	buf = append(buf, "</AdTitle>"...)

	for i := range il.Impression {
		buf = appendImpression(buf, &il.Impression[i])
	}

	// Wrappers always emitted for nested paths
	buf = append(buf, "<Creatives>"...)
	for i := range il.Creatives {
		buf = appendCreative(buf, &il.Creatives[i])
	}
	buf = append(buf, "</Creatives>"...)

	buf = append(buf, "<Extensions>"...)
	for i := range il.Extensions {
		buf = appendExtension(buf, &il.Extensions[i])
	}
	buf = append(buf, "</Extensions>"...)

	if il.Error != nil {
		buf = append(buf, "<Error>"...)
		buf = escText(buf, il.Error.Value)
		buf = append(buf, "</Error>"...)
	}

	buf = append(buf, "</InLine>"...)
	return buf
}

func appendImpression(buf []byte, imp *Impression) []byte {
	buf = append(buf, `<Impression id="`...)
	buf = escAttr(buf, imp.Id)
	buf = append(buf, '"', '>')
	buf = escText(buf, imp.Text)
	buf = append(buf, "</Impression>"...)
	return buf
}

func appendCreative(buf []byte, c *Creative) []byte {
	buf = append(buf, `<Creative id="`...)
	buf = escAttr(buf, c.Id)
	buf = append(buf, `" adId="`...)
	buf = escAttr(buf, c.AdId)
	buf = append(buf, '"', '>')

	if c.UniversalAdId != nil {
		buf = append(buf, `<UniversalAdId idRegistry="`...)
		buf = escAttr(buf, c.UniversalAdId.IdRegistry)
		buf = append(buf, '"', '>')
		buf = escText(buf, c.UniversalAdId.Id)
		buf = append(buf, "</UniversalAdId>"...)
	}

	if c.Linear != nil {
		buf = appendLinear(buf, c.Linear)
	}

	buf = append(buf, "</Creative>"...)
	return buf
}

func appendLinear(buf []byte, l *Linear) []byte {
	buf = append(buf, "<Linear>"...)

	// Duration
	buf = append(buf, "<Duration>"...)
	buf = appendDuration(buf, l.Duration)
	buf = append(buf, "</Duration>"...)

	// Wrappers always emitted for nested paths
	buf = append(buf, "<TrackingEvents>"...)
	for i := range l.TrackingEvents {
		buf = appendTracking(buf, &l.TrackingEvents[i])
	}
	buf = append(buf, "</TrackingEvents>"...)

	buf = append(buf, "<MediaFiles>"...)
	for i := range l.MediaFiles {
		buf = appendMediaFile(buf, &l.MediaFiles[i])
	}
	buf = append(buf, "</MediaFiles>"...)

	// VideoClicks (shared wrapper for ClickThrough, ClickTracking, CustomClick)
	buf = append(buf, "<VideoClicks>"...)
	if l.ClickThrough != nil {
		buf = append(buf, `<ClickThrough id="`...)
		buf = escAttr(buf, l.ClickThrough.Id)
		buf = append(buf, '"', '>')
		buf = escText(buf, l.ClickThrough.Text)
		buf = append(buf, "</ClickThrough>"...)
	}
	for i := range l.ClickTracking {
		buf = append(buf, `<ClickTracking id="`...)
		buf = escAttr(buf, l.ClickTracking[i].Id)
		buf = append(buf, '"', '>')
		buf = escText(buf, l.ClickTracking[i].Text)
		buf = append(buf, "</ClickTracking>"...)
	}
	for i := range l.CustomClick {
		buf = append(buf, `<CustomClick id="`...)
		buf = escAttr(buf, l.CustomClick[i].Id)
		buf = append(buf, '"', '>')
		buf = escText(buf, l.CustomClick[i].Text)
		buf = append(buf, "</CustomClick>"...)
	}
	buf = append(buf, "</VideoClicks>"...)

	buf = append(buf, "</Linear>"...)
	return buf
}

func appendTracking(buf []byte, t *TrackingEvent) []byte {
	buf = append(buf, `<Tracking event="`...)
	buf = escAttr(buf, t.Event)
	buf = append(buf, '"', '>')
	buf = escText(buf, t.Text)
	buf = append(buf, "</Tracking>"...)
	return buf
}

func appendMediaFile(buf []byte, m *MediaFile) []byte {
	// attr order: bitrate, width, height, delivery, type, codec
	buf = append(buf, `<MediaFile bitrate="`...)
	buf = strconv.AppendInt(buf, int64(m.Bitrate), 10)
	buf = append(buf, `" width="`...)
	buf = strconv.AppendInt(buf, int64(m.Width), 10)
	buf = append(buf, `" height="`...)
	buf = strconv.AppendInt(buf, int64(m.Height), 10)
	buf = append(buf, `" delivery="`...)
	buf = escAttr(buf, m.Delivery)
	buf = append(buf, `" type="`...)
	buf = escAttr(buf, m.MediaType)
	buf = append(buf, `" codec="`...)
	buf = escAttr(buf, m.Codec)
	buf = append(buf, '"', '>')
	buf = escText(buf, m.Text)
	buf = append(buf, "</MediaFile>"...)
	return buf
}

func appendExtension(buf []byte, ext *Extension) []byte {
	buf = append(buf, `<Extension type="`...)
	buf = escAttr(buf, ext.ExtensionType)
	buf = append(buf, '"', '>')

	buf = append(buf, "<CreativeParameters>"...)
	for i := range ext.CreativeParameters {
		buf = appendCreativeParameter(buf, &ext.CreativeParameters[i])
	}
	buf = append(buf, "</CreativeParameters>"...)

	buf = append(buf, "</Extension>"...)
	return buf
}

func appendCreativeParameter(buf []byte, cp *CreativeParameter) []byte {
	// attr order: creativeId, name, type (Value is chardata)
	buf = append(buf, `<CreativeParameter creativeId="`...)
	buf = escAttr(buf, cp.CreativeId)
	buf = append(buf, `" name="`...)
	buf = escAttr(buf, cp.Name)
	buf = append(buf, `" type="`...)
	buf = escAttr(buf, cp.CreativeParameterType)
	buf = append(buf, '"', '>')
	buf = escText(buf, cp.Value)
	buf = append(buf, "</CreativeParameter>"...)
	return buf
}
