package vmap

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/matryer/is"
)

// entityVast returns the FreeWheel sample, where URLs are entity-encoded
// rather than wrapped in CDATA.
func entityVast(tb testing.TB) []byte {
	tb.Helper()
	doc, err := os.ReadFile("sample-vmap/testVast2.xml")
	if err != nil {
		tb.Fatal(err)
	}
	return doc
}

// entityVmap wraps the FreeWheel sample in the given number of ad breaks.
func entityVmap(tb testing.TB, breaks int) []byte {
	tb.Helper()
	vast := entityVast(tb)
	vast = vast[bytes.Index(vast, []byte("<VAST")):]

	var doc bytes.Buffer
	doc.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	doc.WriteString(`<vmap:VMAP version="1.0" xmlns:vmap="http://www.iab.net/vmap-1.0">` + "\n")
	for i := range breaks {
		fmt.Fprintf(&doc, `<vmap:AdBreak breakId="midroll-%d" breakType="linear" timeOffset="00:%02d:00.000">`, i, 10+i)
		fmt.Fprintf(&doc, `<vmap:AdSource id="%d"><vmap:VASTAdData>`+"\n", i)
		doc.Write(vast)
		doc.WriteString("</vmap:VASTAdData></vmap:AdSource><vmap:TrackingEvents>\n")
		for _, event := range []string{"breakStart", "breakEnd"} {
			fmt.Fprintf(&doc, `<vmap:Tracking event="%s">https://example.com/t?a=1&amp;b=2&amp;e=%s</vmap:Tracking>`,
				event, event)
		}
		doc.WriteString("</vmap:TrackingEvents></vmap:AdBreak>\n")
	}
	doc.WriteString("</vmap:VMAP>\n")
	return doc.Bytes()
}

// referenceDecode is the entity decoding the scan decoder has to match: the
// one the token decoder uses.
func referenceDecode(text string) string {
	return string(xmlStringToString([]byte(text)))
}

// scanDecode decodes one text with a scanner of its own.
func scanDecode(text string) string {
	s := scan{data: []byte(text)}
	return s.decode(s.data)
}

var entityTexts = []string{
	"", "plain", "&amp;", "&lt;&gt;&quot;&apos;", "a&amp;b&amp;c", "&amp;&amp;", "x&amp;", "&amp;x",
	"https://example.com/t?a=1&amp;b=2&amp;c=%3B&amp;d=",
	// Hexadecimal references of every length, in both cases.
	"&#xA;", "&#xF6;", "&#xf6;", "&#x20AC;", "&#x1F600;", "&#x10FFFF;", "&#x110000;", "&#xFFFFFF;", "&#x0;",
	"&#x00000041;", "&#x100000041;", "&#xD800;", "&#xDFFF;", "&#xFFFD;", "&#x7F;", "&#x80;", "&#x7FF;", "&#x800;",
	// References that are read as hexadecimal although they are decimal.
	"&#10;", "&#38;", "&#246;", "&#0;",
	// '#' and 'x' are dropped wherever they are.
	"&xamp;", "&#amp;", "&a#mp;", "&ampx;", "&x#lt;", "&#;", "&x;", "&#x;", "&##xx41;", "&#x4x1;", "&#X41;",
	// Signs, overflow and other text between '&' and ';'.
	"&+41;", "&-41;", "&-0;", "&-1;", "&7FFFFFFF;", "&80000000;", "&FFFFFFFF;", "&FFFFFFFFF;", "&100000000zz;",
	"&12345678zz;", "&FFFFFFFFFFFFFFFFF;", "&4_1;", "&zz;", "&;", "& ;", "&unknown;", "&AMP;", "&amp",
	// No ';' at all, or far away.
	"&", "a&", "a&b", "a&b=2", "a=1&b=2;c=3", "&amp", "&#xF6", "&12345678", "&123456789;", "&1234567;x",
	"&12345678;x", "&abcdefgh;", "&abcdefghi;", "a&bcdefghijklmnopqrstuvwxyz;d",
	// Bytes that are not ASCII pass through.
	"å&amp;ö", "\xff&amp;\xfe", "&\xff;", "\x00&#x0;\x00",
}

func TestScanDecodeMatchesReference(t *testing.T) {
	is := is.New(t)
	for _, text := range entityTexts {
		is.Equal(scanDecode(text), referenceDecode(text)) // decoded text
	}

	// Random text over the bytes that matter to the decoder.
	const alphabet = "&&&;;#xX+-_ 0123456789abcdefABCDEFamplgtquos=/?%\xc3\xb6"
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		text := make([]byte, rng.Intn(40))
		for i := range text {
			text[i] = alphabet[rng.Intn(len(alphabet))]
		}
		if got, want := scanDecode(string(text)), referenceDecode(string(text)); got != want {
			t.Fatalf("decode(%q) = %q, want %q", text, got, want)
		}
	}
}

func FuzzScanDecodeMatchesReference(f *testing.F) {
	for _, text := range entityTexts {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if got, want := scanDecode(text), referenceDecode(text); got != want {
			t.Fatalf("decode(%q) = %q, want %q", text, got, want)
		}
	})
}

// trackingVast returns a VAST document with one tracking event per text, and
// the text as it stands in the document.
func trackingVast(texts []string) []byte {
	var doc strings.Builder
	doc.WriteString(`<VAST version="4.0"><Ad id="1"><InLine><Creatives><Creative id="2"><Linear><TrackingEvents>`)
	for i, text := range texts {
		fmt.Fprintf(&doc, `<Tracking event="e%d">%s</Tracking>`, i, text)
	}
	doc.WriteString(`</TrackingEvents></Linear></Creative></Creatives></InLine></Ad></VAST>`)
	return []byte(doc.String())
}

func TestScanDecodedTextsKeepTheirContent(t *testing.T) {
	is := is.New(t)

	// Texts of many sizes, so that they fill several chunks of decoded text
	// and some are larger than a whole chunk.
	rng := rand.New(rand.NewSource(2))
	sizes := []int{0, 1, 7, minTextChunk - 1, minTextChunk, minTextChunk + 1, maxTextChunk, maxTextChunk + 1, 100_000}
	for range 400 {
		sizes = append(sizes, rng.Intn(3000))
	}
	texts := make([]string, len(sizes))
	for i, size := range sizes {
		var text strings.Builder
		fmt.Fprintf(&text, "https://example.com/%d?", i)
		for text.Len() < size {
			switch rng.Intn(4) {
			case 0:
				text.WriteString("&amp;")
			case 1:
				text.WriteString("&#xF6;")
			default:
				fmt.Fprintf(&text, "k%d=%d", rng.Intn(100), rng.Int63())
			}
		}
		if i%5 == 0 {
			text.WriteString("&lt;end&gt;")
		}
		texts[i] = text.String()
	}

	doc := trackingVast(texts)
	input := bytes.Clone(doc)
	vast, err := DecodeVastScan(input)
	is.NoErr(err)
	is.True(bytes.Equal(input, doc)) // the input is left as it was

	events := vast.Ad[0].InLine.Creatives[0].Linear.TrackingEvents
	is.Equal(len(events), len(texts))
	for i, event := range events {
		is.Equal(event.Event, "e"+strconv.Itoa(i))
		if event.Text != referenceDecode(texts[i]) {
			t.Fatalf("text %d of %d bytes differs from the reference", i, len(texts[i]))
		}
	}
}

// within reports whether text points into data.
func within(text string, data []byte) bool {
	if len(text) == 0 || len(data) == 0 {
		return false
	}
	start := uintptr(unsafe.Pointer(unsafe.StringData(text)))
	first := uintptr(unsafe.Pointer(unsafe.SliceData(data)))
	return start >= first && start < first+uintptr(len(data))
}

func TestScanCopiesOnlyTextWithEntities(t *testing.T) {
	is := is.New(t)
	doc := trackingVast([]string{"https://example.com/plain", "https://example.com/?a=1&amp;b=2", "<![CDATA[a&b]]>"})
	vast, err := DecodeVastScan(doc)
	is.NoErr(err)

	events := vast.Ad[0].InLine.Creatives[0].Linear.TrackingEvents
	is.Equal(events[0].Text, "https://example.com/plain")
	is.True(within(events[0].Text, doc)) // text without entities points into the input
	is.Equal(events[1].Text, "https://example.com/?a=1&b=2")
	is.True(!within(events[1].Text, doc)) // decoded text is a copy
	is.Equal(events[2].Text, "a&b")
	is.True(within(events[2].Text, doc)) // CDATA points into the input
}

func TestScanSharesChunksOfDecodedText(t *testing.T) {
	allocations := func(doc []byte) float64 {
		return testing.AllocsPerRun(20, func() {
			if _, err := DecodeVastScan(doc); err != nil {
				t.Fatal(err)
			}
		})
	}

	// The sample has 57 texts with entities and takes 73 allocations. With
	// chunks that stay at 1 KiB it would take 106, and with a buffer for each
	// text 125.
	doc := entityVast(t)
	if refs := bytes.Count(doc, []byte("&amp;")); refs < 500 {
		t.Fatalf("the sample has %d references, too few to tell", refs)
	}
	if allocs := allocations(doc); allocs > 85 {
		t.Errorf("decoding the sample takes %.0f allocations, want at most 85", allocs)
	}

	// A text that is larger than any chunk gets a chunk of its own size:
	// 20 allocations for the texts and 10 for the rest of the result.
	large := make([]string, 20)
	for i := range large {
		large[i] = strings.Repeat("&amp;0123456789", maxTextChunk/10)
	}
	if allocs := allocations(trackingVast(large)); allocs > 40 {
		t.Errorf("decoding 20 large texts takes %.0f allocations, want at most 40", allocs)
	}
}

func TestScanMatchesTokenDecoder(t *testing.T) {
	is := is.New(t)

	doc := entityVast(t)
	scanned, err := DecodeVastScan(doc)
	is.NoErr(err)
	decoded, err := DecodeVast(doc)
	is.NoErr(err)
	is.Equal(len(scanned.Ad), 4)
	is.Equal(scanned, decoded) // VAST with entities

	doc = entityVmap(t, 3)
	scannedVmap, err := DecodeVmapScan(doc)
	is.NoErr(err)
	decodedVmap, err := DecodeVmap(doc)
	is.NoErr(err)
	is.Equal(len(scannedVmap.AdBreaks), 3)
	is.Equal(scannedVmap, decodedVmap) // VMAP with entities
}

func TestScanNext(t *testing.T) {
	// Each tag is "name:kind@pos", where pos is the position after the call.
	cases := []struct{ doc, want string }{
		{`<a>`, "a:start@2"},
		{`</a>`, "a:end@4"},
		{`<a/>`, "a:empty@2"},
		{`<a />`, "a:empty@2"},
		{`<a b="1"/>`, "a:empty@2"},
		{`<a b="/">`, "a:start@2"},
		{`<a/b>`, "a:start@2"},
		{`<a>text</a><b/>`, "a:start@2 a:end@11 b:empty@13"},
		{`<a><b></b></a>`, "a:start@2 b:start@5 b:end@10 a:end@14"},
		{`x<a>y</a>z`, "a:start@3 a:end@9"},

		// The name ends at a space, '>', '/', tab, line feed or carriage return.
		{"<a\tb=\"1\">", "a:start@2"},
		{"<a\nb=\"1\">", "a:start@2"},
		{"<a\rb=\"1\">", "a:start@2"},
		{"<a b>", "a:start@2"},
		{"<a\vb>", "a\vb:start@4"},
		{"<a\x00b>", "a\x00b:start@4"},
		{`<>`, ":start@1"},
		{`</>`, ":end@3"},
		{`< a>`, ":start@1"},

		// A namespace prefix ends at the first ':'.
		{`<ns:a>`, "a:start@5"},
		{"<ns:a\tb>", "a:start@5"},
		{"<ns:a\nb>", "a:start@5"},
		{"<ns:a\rb>", "a:start@5"},
		{`</ns:a>`, "a:end@7"},
		{`<a:b/>`, "b:empty@4"},
		{`<a:b:c>`, "b:c:start@6"},
		{`<:a>`, "a:start@3"},
		{`<ns:>`, ":start@4"},

		// Declarations, comments and processing instructions end at the first '>'.
		{`<?xml version="1.0"?><a>`, "a:start@23"},
		{`<!-- c --><a>`, "a:start@12"},
		{`<!-- a > b --><c>`, "c:start@16"},
		{`<!DOCTYPE x><a>`, "a:start@14"},
		{`<![CDATA[x]]><a>`, "a:start@15"},

		// The end of the input.
		{``, ""},
		{`text`, ""},
		{`<`, ""},
		{`<?xml`, ""},
		{`<!--`, ""},
		{`<a`, "a:start@2"},
		{`</a`, "a:end@3"},
		{`<a b="c"`, "a:start@2"},
	}
	for _, c := range cases {
		s := scan{data: []byte(c.doc)}
		var tags []string
		for {
			name, isEnd, selfClose := s.next()
			if name == nil {
				break
			}
			kind := "start"
			switch {
			case isEnd:
				kind = "end"
			case selfClose:
				kind = "empty"
			}
			tags = append(tags, fmt.Sprintf("%s:%s@%d", name, kind, s.pos))
		}
		if got := strings.Join(tags, " "); got != c.want {
			t.Errorf("tags of %q = %q, want %q", c.doc, got, c.want)
		}
		if s.pos != len(c.doc) {
			t.Errorf("after %q the position is %d, want %d", c.doc, s.pos, len(c.doc))
		}
	}
}

func TestScanAttr(t *testing.T) {
	const mediaFile = `<M delivery="progressive" type="video/mp4" width="1920" height="1080" ` +
		`bitrate="5000" codec="h264">`
	const root = `<vmap:VMAP xmlns:vmap="http://www.iab.net/vmap-1.0" version="1.0">`
	cases := []struct {
		tag, name string
		want      string
		found     bool
		end       int // position after endAttrs
	}{
		{`<a id="1">`, "id", "1", true, 10},
		{`<a id="">`, "id", "", true, 9},
		{`<a  id="1">`, "id", "1", true, 11},
		{`<a id="1" >`, "id", "1", true, 11},
		{`<a id="1"/>`, "id", "1", true, 11},
		{`<a id="a b">`, "id", "a b", true, 12},
		{"<a\n    id=\"1\"\n>", "id", "1", true, 15},
		{mediaFile, "type", "video/mp4", true, 98},
		{mediaFile, "codec", "h264", true, 98},
		{mediaFile, "width", "1920", true, 98},
		{mediaFile, "missing", "", false, 98},
		{`<a>`, "id", "", false, 3},
		{`<a i="1">`, "id", "", false, 9},

		// Another name that ends or starts the same way is no match.
		{`<a xid="1">`, "id", "", false, 11},
		{`<a idx="1" id="2">`, "id", "2", true, 18},
		{`<a width="1" id="2">`, "id", "2", true, 20},

		// A prefixed name matches, but a name after a space comes first.
		{root, "vmap", "http://www.iab.net/vmap-1.0", true, 66},
		{root, "version", "1.0", true, 66},
		{`<a ns:id="1">`, "id", "1", true, 13},
		{`<a :id="1">`, "id", "1", true, 11},
		{`<a ns:id="1" id="2">`, "id", "2", true, 20},
		{`<a id="2" ns:id="1">`, "id", "2", true, 20},
		{`<M xsi:type="a" type="b">`, "type", "b", true, 25},
		{`<a ns:id="1" other:id="3">`, "id", "1", true, 26},
		{`<a id="1" id="2">`, "id", "1", true, 17},

		// Only name="value" right after a space or ':' is a match.
		{"<a\tid=\"1\">", "id", "", false, 10},
		{"<a\nid=\"1\">", "id", "", false, 10},
		{`<a id='1'>`, "id", "", false, 10},
		{`<a id = "1">`, "id", "", false, 12},
		{`<a id=1>`, "id", "", false, 8},
		{`<a id=1 b="2">`, "id", "", false, 14},
		{`<a id='1' b="2">`, "id", "", false, 16},
		{`<a id:"1">`, "id", "", false, 10},
		{`<a id>`, "id", "", false, 6},

		// Values are not decoded, and the match may be inside another value.
		{`<a id="a&amp;b">`, "id", "a&amp;b", true, 16},
		{`<a x=" id="5">`, "id", "5", true, 14},
		{`<a x=' id="5"' id="6">`, "id", "5", true, 22},

		// The tag ends at the first '>', also inside a value.
		{`<a id="x>y">`, "id", "", false, 9},
		{`<a id=">`, "id", "", false, 8},
		{`<a id="1>`, "id", "", false, 9},
		{`<a b:id="x>`, "id", "", false, 11},
		{`<a b:id="x" id="1>`, "id", "x", true, 18},
		{`<a ns:id="" id="2>`, "id", "", true, 18},

		// Without a '>' there are no attributes and the position stays.
		{`<a`, "id", "", false, 2},
		{`<a id="1"`, "id", "", false, 2},
	}
	for _, c := range cases {
		s := scan{data: []byte(c.tag)}
		s.next()
		value := s.attr(c.name)
		if string(value) != c.want || (value != nil) != c.found {
			t.Errorf("attr %q of %q = %q (found %v), want %q (found %v)",
				c.name, c.tag, value, value != nil, c.want, c.found)
		}
		if again := s.attr(c.name); string(again) != c.want || (again != nil) != c.found {
			t.Errorf("second attr %q of %q = %q, want %q", c.name, c.tag, again, c.want)
		}
		s.endAttrs()
		if s.pos != c.end {
			t.Errorf("after the attributes of %q the position is %d, want %d", c.tag, s.pos, c.end)
		}
	}
}

func TestScanAttrAfterAnotherTag(t *testing.T) {
	is := is.New(t)
	s := scan{data: []byte(`<a id="1"></a><b>`)}

	name, _, _ := s.next()
	is.Equal(string(name), "a")
	is.Equal(string(s.attr("id")), "1")

	// An end tag has no attributes, and the ones of <a> are gone.
	name, isEnd, _ := s.next()
	is.Equal(string(name), "a")
	is.True(isEnd)
	is.True(s.attr("id") == nil)
	pos := s.pos
	s.endAttrs()
	is.Equal(s.pos, pos)

	name, _, _ = s.next()
	is.Equal(string(name), "b")
	is.True(s.attr("id") == nil)
}

func TestScanAttrBeforeNext(t *testing.T) {
	is := is.New(t)
	s := scan{data: []byte(`<a id="1">`)}

	// No tag has been read yet, so there are no attributes to read or end.
	is.True(s.attr("id") == nil)
	s.endAttrs()
	is.Equal(s.pos, 0)

	s.next()
	is.Equal(string(s.attr("id")), "1")
}

func TestScanAttrAfterEndAttrs(t *testing.T) {
	is := is.New(t)
	s := scan{data: []byte(`<a id="1"><b id="2">`)}

	s.next()
	is.Equal(string(s.attr("id")), "1")
	s.endAttrs()
	is.Equal(s.pos, 10)

	// The attributes are behind the position now. The next tag is not read
	// until next is called.
	is.True(s.attr("id") == nil)
	s.endAttrs()
	is.Equal(s.pos, 10)

	name, _, _ := s.next()
	is.Equal(string(name), "b")
	is.Equal(string(s.attr("id")), "2")
}

func TestScanDurationWithEntities(t *testing.T) {
	is := is.New(t)
	long := strings.Repeat("&#x20;", 30) // more than the decoder keeps on its stack
	for _, text := range []string{"00:00:1&#x30;", "&#xA;00:00:10&#xA; ", long + "00:00:10" + long} {
		vast, err := DecodeVastScan([]byte(`<VAST><Ad><InLine><Creatives><Creative><Linear><Duration>` + text +
			`</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`))
		is.NoErr(err)
		is.Equal(vast.Ad[0].InLine.Creatives[0].Linear.Duration.Seconds(), 10.0) // duration
	}
}

// compactVast has every element and attribute the scan decoder reads.
const compactVast = `<?xml version="1.0"?><VAST version="4.0"><Ad id="a" sequence="2"><InLine>` +
	`<AdSystem>sys &amp; tem</AdSystem><AdTitle><![CDATA[ title ]]></AdTitle><Error> e&#xA; </Error>` +
	`<Impression id="i">u?a=1&amp;b=2</Impression><Creatives><Creative id="c" adId="d">` +
	`<UniversalAdId idRegistry="r">u&lt;</UniversalAdId><Linear><Duration>00:00:1&#x30;.500</Duration>` +
	`<TrackingEvents><Tracking event="start">s&amp;</Tracking></TrackingEvents><VideoClicks>` +
	`<ClickThrough id="ct">c&gt;</ClickThrough><ClickTracking id="k">k&quot;</ClickTracking></VideoClicks>` +
	`<MediaFiles><MediaFile bitrate="1" width="2" height="3" delivery="d" type="t" codec="c">m&apos;</MediaFile>` +
	`</MediaFiles></Linear></Creative></Creatives><Extensions><Extension type="FreeWheel"><CreativeParameters>` +
	`<CreativeParameter creativeId="1" name="n" type="Linear">v&amp;</CreativeParameter></CreativeParameters>` +
	`</Extension></Extensions></InLine></Ad></VAST>`

func TestScanDecodeEveryField(t *testing.T) {
	is := is.New(t)
	vast, err := DecodeVastScan([]byte(compactVast))
	is.NoErr(err)
	is.Equal(vast, VAST{
		Version: "4.0",
		Ad: []Ad{{
			Id:       "a",
			Sequence: 2,
			InLine: &InLine{
				AdSystem:   "sys & tem",
				AdTitle:    " title ",
				Impression: []Impression{{Id: "i", Text: "u?a=1&b=2"}},
				Creatives: []Creative{{
					Id:            "c",
					AdId:          "d",
					UniversalAdId: &UniversalAdId{IdRegistry: "r", Id: "u<"},
					Linear: &Linear{
						Duration:       Duration{10*time.Second + 500*time.Millisecond},
						TrackingEvents: []TrackingEvent{{Event: "start", Text: "s&"}},
						MediaFiles: []MediaFile{{
							Text: "m'", Bitrate: 1, Width: 2, Height: 3, Delivery: "d", MediaType: "t", Codec: "c",
						}},
						ClickThrough:  &ClickThrough{Id: "ct", Text: "c>"},
						ClickTracking: []ClickTracking{{Id: "k", Text: `k"`}},
					},
				}},
				Extensions: []Extension{{
					ExtensionType: "FreeWheel",
					CreativeParameters: []CreativeParameter{{
						CreativeId: "1", Name: "n", Value: "v&", CreativeParameterType: "Linear",
					}},
				}},
				Error: &Error{Value: "e\n"},
			},
		}},
	})
}

func TestScanDecodeIncompleteDocuments(t *testing.T) {
	// A document that is cut off anywhere decodes without a panic. Only a
	// missing root is an error.
	root := strings.Index(compactVast, "<VAST") + len("<VAST")
	for end := range len(compactVast) {
		_, err := DecodeVastScan([]byte(compactVast[:end]))
		if (err == nil) != (end >= root) {
			t.Fatalf("decoding the first %d bytes gives the error %v", end, err)
		}
	}

	vmapDoc := string(entityVmap(t, 1))
	root = strings.Index(vmapDoc, "<vmap:VMAP") + len("<vmap:VMAP")
	for end := 0; end < len(vmapDoc); end += 7 {
		_, err := DecodeVmapScan([]byte(vmapDoc[:end]))
		if (err == nil) != (end >= root) {
			t.Fatalf("decoding the first %d bytes gives the error %v", end, err)
		}
	}
}

func TestScanDecodeRoots(t *testing.T) {
	is := is.New(t)

	vast, err := DecodeVastScan([]byte(`<VAST version="3.0"/>`))
	is.NoErr(err)
	is.Equal(vast, VAST{Version: "3.0"}) // a self-closing VAST has no ads

	// A self-closing root after a decoded one does not replace it, and
	// neither does one after that.
	const decoded = `<VAST version="3.0"><Ad id="2"></Ad></VAST>`
	for _, after := range []string{`<VAST/>`, `<VAST version="4.1"/>`, `<VAST/><VAST version="4.1"></VAST>`} {
		vast, err = DecodeVastScan([]byte(decoded + after))
		is.NoErr(err)
		is.Equal(vast, VAST{Version: "3.0", Ad: []Ad{{Id: "2"}}})
	}

	_, err = DecodeVastScan([]byte(`<Ad id="1"></Ad>`))
	is.True(err != nil) // no VAST element
	_, err = DecodeVastScan(nil)
	is.True(err != nil) // no input

	vmap, err := DecodeVmapScan([]byte(`<vmap:VMAP xmlns:vmap="ns" version="1.0"><vmap:AdBreak breakId="b" ` +
		`breakType="linear" timeOffset="start"><vmap:AdSource><vmap:VASTAdData><VAST version="3.0"/>` +
		`</vmap:VASTAdData></vmap:AdSource></vmap:AdBreak></vmap:VMAP>`))
	is.NoErr(err)
	is.Equal(vmap.Version, "1.0")
	is.Equal(vmap.Vmap, "ns")
	is.Equal(len(vmap.AdBreaks), 1)
	is.Equal(vmap.AdBreaks[0].Id, "b")
	is.Equal(vmap.AdBreaks[0].BreakType, "linear")
	is.Equal(vmap.AdBreaks[0].TimeOffset.Position, OffsetStart)
	is.Equal(*vmap.AdBreaks[0].AdSource.VASTData.VAST, VAST{Version: "3.0"}) // and none in a break either

	_, err = DecodeVmapScan([]byte(`<VAST version="3.0"/>`))
	is.True(err != nil) // no VMAP element
}

func TestScanDecodeConcurrently(t *testing.T) {
	doc := entityVmap(t, 2)
	want, err := DecodeVmapScan(doc)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			is := is.NewRelaxed(t) // FailNow must not be called from here
			for range 20 {
				got, err := DecodeVmapScan(doc)
				is.NoErr(err)
				is.Equal(got, want)
			}
		}()
	}
	wg.Wait()
}

func BenchmarkDecodeVastScan(b *testing.B) {
	small, err := os.ReadFile("sample-vmap/testVast.xml")
	if err != nil {
		b.Fatal(err)
	}
	docs := []struct {
		name string
		doc  []byte
	}{
		{"testVast", small},
		{"testVast2", entityVast(b)},
	}
	for _, d := range docs {
		b.Run(d.name, func(b *testing.B) {
			b.SetBytes(int64(len(d.doc)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := DecodeVastScan(d.doc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkDecodeVmapScan(b *testing.B) {
	// testVmap is the document of BenchmarkScanDecode.
	sample, err := os.ReadFile("sample-vmap/testVmap.xml")
	if err != nil {
		b.Fatal(err)
	}
	docs := []struct {
		name string
		doc  []byte
	}{
		{"testVmap", sample},
		{"testVast2x20", entityVmap(b, 20)},
	}
	for _, d := range docs {
		b.Run(d.name, func(b *testing.B) {
			b.SetBytes(int64(len(d.doc)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := DecodeVmapScan(d.doc); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
