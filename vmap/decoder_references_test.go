package vmap

import (
	"bytes"
	"encoding/xml"
	"io"
	"math/rand"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/matryer/is"
)

// decodedTexts are texts with references, and what they decode to.
var decodedTexts = []struct{ text, want string }{
	// The five names.
	{"&amp;", "&"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&apos;", "'"}, {"&quot;", `"`},
	{"&lt;&gt;&quot;&apos;&amp;", `<>"'&`}, {"a&amp;b&amp;c", "a&b&c"}, {"&amp;&amp;", "&&"}, {"x&amp;", "x&"},
	{"&amp;x", "&x"}, {"https://example.com/t?a=1&amp;b=2&amp;c=%3B&amp;d=", "https://example.com/t?a=1&b=2&c=%3B&d="},

	// A number is decimal, or hexadecimal after an 'x'.
	{"&#38;", "&"}, {"&#x26;", "&"}, {"&#10;", "\n"}, {"&#xA;", "\n"}, {"&#xa;", "\n"}, {"&#246;", "ö"},
	{"&#xF6;", "ö"}, {"&#xf6;", "ö"}, {"&#8364;", "€"}, {"&#x20AC;", "€"}, {"&#x20ac;", "€"}, {"&#128512;", "😀"},
	{"&#x1F600;", "😀"}, {"&#100;", "d"}, {"&#x100;", "Ā"}, {"&#10;0", "\n0"},
	{"&#65;&#x42;&#67;", "ABC"}, {"1&#48;", "10"}, {"&#57;&#x39;", "99"}, {"&#xAbCdE;", "\U000ABCDE"},

	// Zeros in front do not count, however many there are.
	{"&#038;", "&"}, {"&#x026;", "&"}, {"&#0000000065;", "A"}, {"&#x00000041;", "A"},
	{"&#x000000000000000000000000000000041;", "A"}, {"&#000000000000000000000000000000065;", "A"},

	// The first and the last character of each length in UTF-8.
	{"&#x20;", " "}, {"&#x7F;", "\x7f"}, {"&#x80;", "\u0080"}, {"&#x7FF;", "߿"}, {"&#x800;", "ࠀ"},
	{"&#xFFFD;", "�"}, {"&#x10000;", "\U00010000"}, {"&#x10FFFF;", "\U0010ffff"}, {"&#1114111;", "\U0010ffff"},
	{"&#32;", " "}, {"&#127;", "\x7f"}, {"&#128;", "\u0080"}, {"&#2047;", "߿"}, {"&#2048;", "ࠀ"},
	{"&#65533;", "�"}, {"&#65536;", "\U00010000"}, {"&#xD7FF;", "퟿"}, {"&#xE000;", ""},

	// The three control characters that XML allows.
	{"&#9;", "\t"}, {"&#x9;", "\t"}, {"&#xD;", "\r"}, {"&#13;", "\r"},

	// The number of a surrogate gives U+FFFD, as it does in encoding/xml.
	{"&#xD800;", "�"}, {"&#xDFFF;", "�"}, {"&#55296;", "�"}, {"&#57343;", "�"},

	// What follows a '&' that is kept is decoded as usual, and nothing is
	// decoded twice.
	{"&&amp;", "&&"}, {"&unknown;&amp;", "&unknown;&"}, {"&#12&amp;", "&#12&"}, {"&#x&lt;", "&#x<"},
	{"&am&amp;", "&am&"}, {"a=1&b=2&amp;c=3", "a=1&b=2&c=3"}, {"&amp;amp;", "&amp;"}, {"&#38;#38;", "&#38;"},
	{"&#38;lt;", "&lt;"}, {"&amp;#x26;", "&#x26;"}, {"&#0;&#65;", "&#0;A"}, {"&#x110000;&#x41;", "&#x110000;A"},

	// Bytes that are not ASCII pass through.
	{"å&amp;ö", "å&ö"}, {"\xff&amp;\xfe", "\xff&\xfe"}, {"\x00&#65;\x00", "\x00A\x00"},
}

// keptTexts have nothing to decode: they are kept as written.
var keptTexts = []string{
	"", "plain", ";", "#", "a;b",

	// A '&' on its own, as in a URL that was not escaped.
	"&", "a&", "&a", "a&b", "&&", "& ;", "&;", "a=1&b=2", "a=1&b=2;c=3", "https://example.com/t?a=1&b=2&c=3",

	// Names that are not one of the five, in the case they are written in.
	"&unknown;", "&nbsp;", "&AMP;", "&Amp;", "&LT;", "&ampx;", "&xamp;", "&amp ;", "& amp;", "&a;", "&am;", "&l;",
	"&g;", "&ltt;", "&apo;", "&quo;", "&apost;", "&quote;", "&lt&gt", "&a.b;", "&ö;", "&\xff;", "&abcdefghi;",

	// One letter off, or another character where the ';' has to be.
	"&bmp;", "&anp;", "&amq;", "&amp:", "&mt;", "&lu;", "&lt:", "&ht;", "&gu;", "&gt:", "&bpos;", "&aqos;", "&apps;",
	"&apot;", "&apos:", "&ruot;", "&qvot;", "&qupt;", "&quou;", "&quot:",

	// A reference without its ';'.
	"&amp", "&lt", "&gt", "&apos", "&quot", "&#38", "&#x26", "&#", "&#x", "&#3", "&amp b", "&#38 ", "&ampamp;",

	// Not a number, or one that is not written the way it has to be.
	"&#;", "&#x;", "&#X41;", "&#x4x1;", "&#4x1;", "&#1F;", "&#a;", "&#xG;", "&#+41;", "&#-1;", "&# 38;", "&#38 ;",
	"&#x 26;", "&##38;", "&#3_8;", "&#x-26;", "&#0x26;", "&#x26.0;", "&x26;", "&38;",

	// The characters right before and after the digits, and the letters that
	// are digits only after an 'x'.
	"&#4/;", "&#4:;", "&#x4/;", "&#x4:;", "&#x4@;", "&#x4G;", "&#x4`;", "&#x4g;", "&#4a;", "&#4f;", "&#4A;", "&#4F;",

	// Numbers that are not a character XML allows: the other control
	// characters, the two at the end of the first plane, and the ones past
	// the last character.
	"&#0;", "&#x0;", "&#00;", "&#1;", "&#8;", "&#xB;", "&#xC;", "&#xE;", "&#x10;", "&#16;", "&#x1F;", "&#31;",
	"&#xFFFE;", "&#xFFFF;",
	"&#65534;", "&#65535;", "&#x110000;", "&#1114112;", "&#xFFFFFF;", "&#x7FFFFFFF;", "&#x80000000;",
	"&#xFFFFFFFF;", "&#x100000041;", "&#4294967361;", "&#99999999999999999999;", "&#xFFFFFFFFFFFFFFFFFFFF;",
	"&#18446744073709551681;", "&#x10000000000000041;",

	"\x00&#x0;\x00", "\xc3&\xb6",
}

// referencePattern matches what is written like a reference.
var referencePattern = regexp.MustCompile(`&(amp|lt|gt|apos|quot|#[0-9]+|#x[0-9a-fA-F]+);`)

var namedReferences = map[string]string{"&amp;": "&", "&lt;": "<", "&gt;": ">", "&apos;": "'", "&quot;": `"`}

// slowDecode is what the decoders have to give for a text. It states the
// rules of appendDecoded in another way.
func slowDecode(text string) string {
	return referencePattern.ReplaceAllStringFunc(text, func(ref string) string {
		if char, ok := namedReferences[ref]; ok {
			return char
		}
		number, base := ref[2:len(ref)-1], 10
		if number[0] == 'x' {
			number, base = number[1:], 16
		}
		n, err := strconv.ParseUint(number, base, 32)
		switch {
		case err != nil, n > unicode.MaxRune, n == 0xFFFE, n == 0xFFFF:
			return ref
		case n < 0x20 && n != '\t' && n != '\n' && n != '\r':
			return ref
		}
		return string(rune(n)) // U+FFFD for a surrogate
	})
}

// xmlText returns what encoding/xml reads as the text of an element when it
// is not strict, and whether it reads it at all. It does not for a character
// that XML does not allow, or for bytes that are not UTF-8.
func xmlText(text string) (string, bool) {
	// A '<' ends the text, and encoding/xml reads "\r" as "\n".
	if strings.ContainsAny(text, "<\r") {
		return "", false
	}
	d := xml.NewDecoder(strings.NewReader("<a>" + text + "</a>"))
	d.Strict = false
	var got []byte
	for {
		token, err := d.Token()
		if err == io.EOF {
			return string(got), true
		}
		if err != nil {
			return "", false
		}
		if data, ok := token.(xml.CharData); ok {
			got = append(got, data...)
		}
	}
}

// checkDecoded decodes text in each of the three ways the decoders do it and
// compares with want, and with encoding/xml if that reads the text. It
// returns whether it does.
func checkDecoded(t *testing.T, text, want string) (xmlReads bool) {
	t.Helper()

	// Into the chunks of a scanner, and into a buffer for a value that is
	// not kept. Both leave the text as it was.
	src := []byte(text)
	s := scan{data: src}
	if got := s.decode(src); got != want {
		t.Errorf("decode(%q) = %q, want %q", text, got, want)
	}
	for _, size := range []int{0, 4, 64} {
		buf := make([]byte, 0, size)
		if got := decodeInto(buf, src); string(got) != want {
			t.Errorf("decodeInto(%q) with room for %d = %q, want %q", text, size, got, want)
		}
	}
	if string(src) != text {
		t.Errorf("decoding %q changed it to %q", text, src)
	}

	// Over the text itself, as the token decoder does it: without an
	// allocation, and without a write past the end of the text.
	const guard = 0xA5
	array := append([]byte(text), guard, guard, guard, guard)
	got := xmlStringToString(array[:len(text)])
	if string(got) != want {
		t.Errorf("xmlStringToString(%q) = %q, want %q", text, got, want)
	}
	if len(got) > 0 && &got[0] != &array[0] {
		t.Errorf("xmlStringToString(%q) is not written over the text", text)
	}
	if !bytes.Equal(array[len(text):], []byte{guard, guard, guard, guard}) {
		t.Errorf("xmlStringToString(%q) wrote past the end of the text", text)
	}

	if slow := slowDecode(text); slow != want {
		t.Errorf("slowDecode(%q) = %q, want %q", text, slow, want)
	}
	fromXML, xmlReads := xmlText(text)
	if xmlReads && fromXML != want {
		t.Errorf("encoding/xml reads %q as %q, want %q", text, fromXML, want)
	}
	return xmlReads
}

func TestDecodeReferences(t *testing.T) {
	is := is.New(t)
	for _, c := range decodedTexts {
		checkDecoded(t, c.text, c.want)
		is.True(c.text != c.want) // a text that is decoded
	}
	for _, text := range keptTexts {
		checkDecoded(t, text, text)
	}

	// encoding/xml reads these the same way.
	for _, text := range []string{"&#38;", "&#x26;", "&#xD800;", "&unknown;", "a&b", "&amp", "&#x110000;", "&#X41;"} {
		_, reads := xmlText(text)
		is.True(reads)
	}
	// It does not read these at all. Here they are kept as written.
	for _, text := range []string{"&#0;", "&#x1F;", "&#xFFFE;", "&#xFFFF;"} {
		_, reads := xmlText(text)
		is.True(!reads)
	}
}

// TestDecodeReferencesAtEveryDistance puts two references at every distance
// from each other and from the ends of the text that matters for reading
// eight bytes at a time.
func TestDecodeReferencesAtEveryDistance(t *testing.T) {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	for _, c := range []struct{ ref, want string }{{"&amp;", "&"}, {"&#x20AC;", "€"}, {"&", "&"}} {
		for before := range 18 {
			for between := range 42 {
				for after := range 18 {
					first, rest := letters[:before], letters[before:]
					second, third := rest[:between], letters[:after]
					checkDecoded(t, first+c.ref+second+c.ref+third, first+c.want+second+c.want+third)
				}
			}
		}
		if t.Failed() {
			t.Fatalf("stopped after the reference %q", c.ref)
		}
	}
}

// referenceParts are what randomReferenceText puts together: all that a
// reference is made of, and what is close to it.
var referenceParts = []string{
	"&", "&", "&", ";", ";", "#", "#x", "&#", "&#x", "&#X", "x", "X", "amp", "lt", "gt", "apos", "quot", "&amp;",
	"&lt;", "&gt;", "&apos;", "&quot;", "AMP", "nbsp", "0", "00", "1", "9", "26", "38", "a", "f", "A", "F", "g",
	"D800", "DFFF", "FFFE", "FFFF", "10FFFF", "110000", "55296", "65534", "1114111", "1114112", "4294967361", " ",
	"=", "/", "?", "+", "-", "_", ".", "ö", "€", "😀", "\n", "\t", "\x00", "\x1f", "\xff", "]]>", "a=1", "b",
}

func randomReferenceText(rng *rand.Rand) string {
	var text strings.Builder
	for range rng.Intn(12) {
		text.WriteString(referenceParts[rng.Intn(len(referenceParts))])
	}
	return text.String()
}

func TestDecodeReferencesInRandomText(t *testing.T) {
	const total = 300_000
	rng := rand.New(rand.NewSource(3))
	decoded, xmlRead, both := 0, 0, 0
	for range total {
		text := randomReferenceText(rng)
		want := slowDecode(text)
		xmlReads := checkDecoded(t, text, want)
		if t.Failed() {
			t.Fatalf("stopped at the text %q", text)
		}
		if want != text {
			decoded++
		}
		if xmlReads {
			xmlRead++
		}
		if want != text && xmlReads {
			both++
		}
	}
	// The comparison says little if few texts have a reference to decode, or
	// if encoding/xml reads few of those.
	t.Logf("of %d texts, %d had a reference to decode, encoding/xml read %d, and %d of those with a reference",
		total, decoded, xmlRead, both)
	if decoded < total/4 || xmlRead < total/2 || both < total/8 {
		t.Errorf("too few texts had a reference to decode or were read by encoding/xml")
	}
}

func FuzzDecodeReferences(f *testing.F) {
	for _, c := range decodedTexts {
		f.Add(c.text)
	}
	for _, text := range keptTexts {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		checkDecoded(t, text, slowDecode(text))
	})
}

// TestDecodeManyReferencesThatAreNot holds the time for text with many '&'
// that do not start a reference: each '&' is looked at once, and nothing is
// searched for further away than the reference could reach.
//
// Each text is large and has a '&' every 64 bytes, so that a search from each
// '&' to the end of the text, for its ';', stands out.
func TestDecodeManyReferencesThatAreNot(t *testing.T) {
	const (
		size  = 16 << 20 // bytes in one text
		every = 64       // bytes from one '&' to the next
		limit = 5 * time.Second
	)
	for _, start := range []string{"&", "&#", "&#1", "&#x1", "&a", "&am", "&amp", "&l", "&quot", "&#0000000000000000"} {
		unit := start + strings.Repeat("-", every-len(start))
		text := []byte(strings.Repeat(unit, size/every))
		began := time.Now()
		s := scan{data: text}
		if got := s.decode(text); got != string(text) {
			t.Fatalf("a text with %q every %d bytes is not kept as written", start, every)
		}
		if took := time.Since(began); took > limit {
			t.Fatalf("a text with %q every %d bytes took %v", start, every, took)
		}
	}
}

// referenceVmap has a reference in every attribute and every text that the
// decoders read. "&amp;lt;" is there to show that nothing is decoded twice.
const referenceVmap = `<vmap:VMAP xmlns:vmap="ns?a=1&amp;b=2" version="1&#46;0">` +
	`<vmap:AdBreak breakId="b&amp;lt;1" breakType="lin&#101;ar" timeOffset="00:00:1&#48;">` +
	`<vmap:AdSource><vmap:VASTAdData>` + referenceVast + `</vmap:VASTAdData></vmap:AdSource>` +
	`<vmap:TrackingEvents><vmap:Tracking event="break&#83;tart">t?a=1&b=2&amp;c=3</vmap:Tracking>` +
	`</vmap:TrackingEvents></vmap:AdBreak></vmap:VMAP>`

const referenceVast = `<VAST version="4&#x2E;0"><Ad id="a&amp;1" sequence="&#50;"><InLine>` +
	`<AdSystem>sys &#38; tem</AdSystem><AdTitle><![CDATA[t&amp;t]]></AdTitle><Error>e&unknown;&#0;</Error>` +
	`<Impression id="i&quot;1">u?a=1&amp;b=2&#38;c=3</Impression><Creatives><Creative id="c&apos;1" adId="d&lt;1">` +
	`<UniversalAdId idRegistry="r&#x26;1">u&amp;lt;</UniversalAdId><Linear><Duration>00:00:1&#48;.500</Duration>` +
	`<TrackingEvents><Tracking event="st&#97;rt">s&amp;</Tracking></TrackingEvents><VideoClicks>` +
	`<ClickThrough id="ct&#49;">c&gt;</ClickThrough><ClickTracking id="k&#x31;">k&quot;</ClickTracking>` +
	`</VideoClicks><MediaFiles><MediaFile bitrate="1&#48;" width="2&#x30;" height="&#51;0" delivery="d&amp;1" ` +
	`type="video&#47;mp4" codec="c&#x41;">m&apos;</MediaFile></MediaFiles></Linear></Creative></Creatives>` +
	`<Extensions><Extension type="Free&#87;heel"><CreativeParameters><CreativeParameter creativeId="&#49;2" ` +
	`name="n&amp;1" type="Lin&#x65;ar">v&amp;</CreativeParameter></CreativeParameters></Extension></Extensions>` +
	`</InLine></Ad></VAST>`

func decodedReferenceVast() VAST {
	return VAST{
		Version: "4.0",
		Ad: []Ad{{
			Id:       "a&1",
			Sequence: 2,
			InLine: &InLine{
				AdSystem:   "sys & tem",
				AdTitle:    "t&amp;t", // CDATA is not decoded
				Impression: []Impression{{Id: `i"1`, Text: "u?a=1&b=2&c=3"}},
				Creatives: []Creative{{
					Id:            "c'1",
					AdId:          "d<1",
					UniversalAdId: &UniversalAdId{IdRegistry: "r&1", Id: "u&lt;"},
					Linear: &Linear{
						Duration:       Duration{10*time.Second + 500*time.Millisecond},
						TrackingEvents: []TrackingEvent{{Event: "start", Text: "s&"}},
						MediaFiles: []MediaFile{{
							Text: "m'", Bitrate: 10, Width: 20, Height: 30, Delivery: "d&1", MediaType: "video/mp4",
							Codec: "cA",
						}},
						ClickThrough:  &ClickThrough{Id: "ct1", Text: "c>"},
						ClickTracking: []ClickTracking{{Id: "k1", Text: `k"`}},
					},
				}},
				Extensions: []Extension{{
					ExtensionType: "FreeWheel",
					CreativeParameters: []CreativeParameter{{
						CreativeId: "12", Name: "n&1", Value: "v&", CreativeParameterType: "Linear",
					}},
				}},
				Error: &Error{Value: "e&unknown;&#0;"},
			},
		}},
	}
}

func decodedReferenceVmap() VMAP {
	vast := decodedReferenceVast()
	return VMAP{
		XMLName: xml.Name{Space: "ns?a=1&b=2", Local: "VMAP"},
		Vmap:    "ns?a=1&b=2",
		Version: "1.0",
		AdBreaks: []AdBreak{{
			AdSource:       &AdSource{VASTData: &VASTData{VAST: &vast}},
			TrackingEvents: []TrackingEvent{{Event: "breakStart", Text: "t?a=1&b=2&c=3"}},
			Id:             "b&lt;1",
			BreakType:      "linear",
			TimeOffset:     TimeOffset{Duration: &Duration{10 * time.Second}},
		}},
	}
}

func TestDecodeReferencesInEveryField(t *testing.T) {
	is := is.New(t)

	doc := []byte(referenceVast)
	scanned, err := DecodeVastScan(doc)
	is.NoErr(err)
	is.Equal(scanned, decodedReferenceVast()) // VAST from the scan decoder
	decoded, err := DecodeVast(doc)
	is.NoErr(err)
	is.Equal(decoded, decodedReferenceVast()) // VAST from the token decoder
	is.Equal(string(doc), referenceVast)      // the input is left as it was

	doc = []byte(referenceVmap)
	scannedVmap, err := DecodeVmapScan(doc)
	is.NoErr(err)
	is.Equal(scannedVmap, decodedReferenceVmap()) // VMAP from the scan decoder
	decodedVmap, err := DecodeVmap(doc)
	is.NoErr(err)
	is.Equal(decodedVmap, decodedReferenceVmap()) // VMAP from the token decoder
	is.Equal(string(doc), referenceVmap)          // the input is left as it was
}

// unmarshalLoosely is xml.Unmarshal with a decoder that is not strict, which
// keeps a name it does not know as written.
func unmarshalLoosely(doc string, v any) error {
	d := xml.NewDecoder(strings.NewReader(doc))
	d.Strict = false
	return d.Decode(v)
}

// TestDecodeReferencesLikeUnmarshal compares with encoding/xml on documents
// it reads: the ones above without the reference to a character that XML
// does not allow.
func TestDecodeReferencesLikeUnmarshal(t *testing.T) {
	is := is.New(t)
	is.True(strings.Contains(referenceVast, "&#0;"))
	vastDoc := strings.ReplaceAll(referenceVast, "&#0;", "")
	vmapDoc := strings.ReplaceAll(referenceVmap, "&#0;", "")

	var want VAST
	is.NoErr(unmarshalLoosely(vastDoc, &want))
	is.Equal(want.Ad[0].InLine.Error.Value, "e&unknown;")
	scanned, err := DecodeVastScan([]byte(vastDoc))
	is.NoErr(err)
	is.Equal(scanned, want) // VAST from the scan decoder
	decoded, err := DecodeVast([]byte(vastDoc))
	is.NoErr(err)
	is.Equal(decoded, want) // VAST from the token decoder

	var wantVmap VMAP
	is.NoErr(unmarshalLoosely(vmapDoc, &wantVmap))
	scannedVmap, err := DecodeVmapScan([]byte(vmapDoc))
	is.NoErr(err)
	is.Equal(scannedVmap, wantVmap) // VMAP from the scan decoder
	decodedVmap, err := DecodeVmap([]byte(vmapDoc))
	is.NoErr(err)
	is.Equal(decodedVmap, wantVmap) // VMAP from the token decoder
}

// setStrings sets every string in v to text and returns how many there are.
// The name of an element is not one of them.
func setStrings(v reflect.Value, text string) (count int) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			count = setStrings(v.Elem(), text)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(xml.Name{}) {
			return 0
		}
		for i := range v.NumField() {
			count += setStrings(v.Field(i), text)
		}
	case reflect.Slice:
		for i := range v.Len() {
			count += setStrings(v.Index(i), text)
		}
	case reflect.String:
		v.SetString(text)
		count = 1
	}
	return count
}

// TestDecodeWhatMarshalWrites reads back what the encoder of this package
// writes. It writes a '"' as "&#34;", which is decimal, and escapes the
// attribute values as well.
//
// Every string of the document is the same text. It has "&amp;" in it, which
// is written as "&amp;amp;", so a value that is decoded twice does not come
// back as it was.
func TestDecodeWhatMarshalWrites(t *testing.T) {
	is := is.New(t)
	const special = "a&b<c>d\"e'f\tg\nh\ri&amp;&#34;&#x22;j"
	vmap := decodedReferenceVmap()
	is.Equal(setStrings(reflect.ValueOf(&vmap), special), 36)
	vmap.XMLName.Space = special // the decoders take it from the xmlns:vmap attribute
	vast := vmap.AdBreaks[0].AdSource.VASTData.VAST
	// No decoder reads these four.
	vmap.Text, vast.Text, vast.Xsi, vast.NoNamespaceSchemaLocation = "", "", "", ""

	doc, err := MarshalVmap(&vmap)
	is.NoErr(err)
	const written = `breakId="a&amp;b&lt;c&gt;d&#34;e'f&#x9;g&#xA;h&#xD;i&amp;amp;&amp;#34;&amp;#x22;j"`
	is.True(bytes.Contains(doc, []byte(written)))
	scannedVmap, err := DecodeVmapScan(doc)
	is.NoErr(err)
	is.Equal(scannedVmap, vmap) // VMAP from the scan decoder
	decodedVmap, err := DecodeVmap(doc)
	is.NoErr(err)
	is.Equal(decodedVmap, vmap) // VMAP from the token decoder

	doc, err = MarshalVast(vast)
	is.NoErr(err)
	scanned, err := DecodeVastScan(doc)
	is.NoErr(err)
	is.Equal(scanned, *vast) // VAST from the scan decoder
	decoded, err := DecodeVast(doc)
	is.NoErr(err)
	is.Equal(decoded, *vast) // VAST from the token decoder
}

// TestDecodeNumbersOnce has a reference to a reference in each value that is
// parsed and not kept. Decoded once it is not a number. Decoded twice it
// would be one.
func TestDecodeNumbersOnce(t *testing.T) {
	is := is.New(t)
	vast := func(ad, mediaFile, duration string) []byte {
		return []byte(`<VAST><Ad ` + ad + `><InLine><Creatives><Creative><Linear><Duration>` + duration +
			`</Duration><MediaFiles><MediaFile ` + mediaFile + `>u</MediaFile></MediaFiles></Linear></Creative>` +
			`</Creatives></InLine></Ad></VAST>`)
	}
	for _, c := range []struct{ ad, mediaFile string }{
		{`sequence="&amp;#50;"`, ``},
		{``, `bitrate="&amp;#50;"`},
		{``, `width="&amp;#50;"`},
		{``, `height="&amp;#50;"`},
	} {
		doc := vast(c.ad, c.mediaFile, "00:00:10")
		scanned, err := DecodeVastScan(doc)
		is.NoErr(err)
		is.Equal(scanned.Ad[0].Sequence, 0)
		is.Equal(scanned.Ad[0].InLine.Creatives[0].Linear.MediaFiles, []MediaFile{{Text: "u"}})
		_, err = DecodeVast(doc)
		is.True(err != nil) // "&#50;" is not a number
	}

	// A duration counts the digits that are there, and "00:00:1&#48;" has
	// three for its seconds.
	doc := vast(``, ``, `00:00:1&amp;#48;`)
	scanned, err := DecodeVastScan(doc)
	is.NoErr(err)
	is.Equal(scanned.Ad[0].InLine.Creatives[0].Linear.Duration.Duration, 148*time.Second)
	decoded, err := DecodeVast(doc)
	is.NoErr(err)
	is.Equal(decoded.Ad[0].InLine.Creatives[0].Linear.Duration.Duration, 148*time.Second)

	for _, c := range []struct {
		value string
		want  TimeOffset // from the scan decoder, which keeps no error
		fails bool       // in the token decoder
	}{
		{`&amp;#35;3`, TimeOffset{Duration: &Duration{}}, true},
		{`5&amp;#48;%`, TimeOffset{}, true},
		{`st&amp;#97;rt`, TimeOffset{Duration: &Duration{}}, true},
		{`00:00:1&amp;#48;`, TimeOffset{Duration: &Duration{148 * time.Second}}, false},
	} {
		doc := []byte(`<vmap:VMAP xmlns:vmap="ns" version="1.0"><vmap:AdBreak breakId="b" timeOffset="` + c.value +
			`"></vmap:AdBreak></vmap:VMAP>`)
		scanned, err := DecodeVmapScan(doc)
		is.NoErr(err)
		is.Equal(scanned.AdBreaks[0].TimeOffset, c.want)
		decoded, err := DecodeVmap(doc)
		is.Equal(err != nil, c.fails)
		if !c.fails {
			is.Equal(decoded.AdBreaks[0].TimeOffset, c.want)
		}
	}
}

// TestDecodeDurationWithReferences is about the one text that is parsed
// and not kept.
func TestDecodeDurationWithReferences(t *testing.T) {
	is := is.New(t)
	long := strings.Repeat("&#32;", 30) // more than the scan decoder keeps on its stack
	durations := []struct {
		text string
		want time.Duration
	}{
		{"00:00:1&#48;", 10 * time.Second},
		{"00:00:1&#x30;", 10 * time.Second},
		{"00&#58;01&#x3A;00&#46;500", time.Minute + 500*time.Millisecond},
		{long + "00:00:10" + long, 10 * time.Second},
		// What is not a reference is kept, and its digits count.
		{"00:00:1&#0;", 10 * time.Second},
		{"00:00:1&#;3", 13 * time.Second},
		// CDATA is not decoded: the digits of the reference count.
		{"<![CDATA[00:00:1&#48;]]>", 148 * time.Second},
	}
	for _, c := range durations {
		doc := []byte(`<VAST><Ad><InLine><Creatives><Creative><Linear><Duration>` + c.text +
			`</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`)
		scanned, err := DecodeVastScan(doc)
		is.NoErr(err)
		is.Equal(scanned.Ad[0].InLine.Creatives[0].Linear.Duration.Duration, c.want) // duration from the scan decoder
		decoded, err := DecodeVast(doc)
		is.NoErr(err)
		is.Equal(decoded.Ad[0].InLine.Creatives[0].Linear.Duration.Duration, c.want) // duration from the token decoder
	}
}

func TestDecodeTimeOffsetWithReferences(t *testing.T) {
	is := is.New(t)
	long := strings.Repeat("&#x20;", 30) // more than the scan decoder keeps on its stack
	offsets := []struct {
		value string
		want  TimeOffset
	}{
		{"st&#97;rt", TimeOffset{Position: OffsetStart}},
		{"&#101;nd", TimeOffset{Position: OffsetEnd}},
		{"5&#48;&#37;", TimeOffset{Percent: 0.5}},
		{"&#35;&#x33;", TimeOffset{Position: 3}},
		{"00:01:0&#48;", TimeOffset{Duration: &Duration{time.Minute}}},
		{long + "00:00:10" + long, TimeOffset{Duration: &Duration{10 * time.Second}}},
	}
	for _, c := range offsets {
		doc := []byte(`<vmap:VMAP xmlns:vmap="ns" version="1.0"><vmap:AdBreak breakId="b" breakType="linear" ` +
			`timeOffset="` + c.value + `"></vmap:AdBreak></vmap:VMAP>`)
		scanned, err := DecodeVmapScan(doc)
		is.NoErr(err)
		is.Equal(scanned.AdBreaks[0].TimeOffset, c.want) // time offset from the scan decoder
		decoded, err := DecodeVmap(doc)
		is.NoErr(err)
		is.Equal(decoded.AdBreaks[0].TimeOffset, c.want) // time offset from the token decoder
	}
}
