package vmap

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math/rand"
	"os"
	"slices"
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
		{`<a b="x/>">`, "a:start@2"},
		{`<a b=">"/>`, "a:empty@2"},
		{`<a b='/>'/>`, "a:empty@2"},
		{`<a b="1" />`, "a:empty@2"},
		{`<a b="1"/ >`, "a:start@2"},
		{`<a b/>`, "a:empty@2"},
		{`<a b="c>d"/>`, "a:empty@2"},

		// A tag that is not closed before the next one starts.
		{`<a <b>`, "a:start@2 b:start@5"},
		{`<a <b/>`, "a:empty@2 b:empty@5"},
		{`<a b="1" <c d="2"/>`, "a:empty@2 c:empty@11"},
		{`<a <b <c>`, "a:start@2 b:start@5 c:start@8"},

		// A quote that is not closed leaves the end of the tag at the first '>'.
		{`<a b="/>`, "a:empty@2"},
		{`<a b="c>`, "a:start@2"},
		{`<a b="/><c d="1">`, "a:empty@2 c:start@10"},
		{`<a b="c><d e="1">`, "a:start@2 d:start@10"},
		{`<a b="/>" c="`, "a:empty@2"},
		{`<a b="c>" d="`, "a:start@2"},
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

		// A '<' in the value of an attribute starts no tag.
		{`<a b="<c">`, "a:start@2"},
		{`<a b="<c" d='<e'><f>`, "a:start@2 f:start@19"},
		{`<a b="<c"/><f>`, "a:empty@2 f:start@13"},
		{`<a b = "<c" ><f>`, "a:start@2 f:start@15"},
		{`<a b="</c>">`, "a:start@2 c:end@10"}, // not with a '>' in the value as well
		// The next tag starts at a '<' between the attributes, or after an
		// attribute whose quote is never closed.
		{`<a b="<c" <d e="<f">`, "a:start@2 d:start@12"},
		{`<a b="<c" d="x><e>`, "a:start@2 e:start@17"},
		{`<a b="<c" d="x><e f="<g">`, "a:start@2 e:start@17"},

		// Processing instructions and declarations end at the first '>'.
		{`<?xml version="1.0"?><a>`, "a:start@23"},
		{`<?x y > z ?><a>`, "a:start@14"},
		{`<?x > <a> ?><b>`, "a:start@8 b:start@14"},
		{`<!DOCTYPE x><a>`, "a:start@14"},
		{`<!DOCTYPE x [<!ENTITY y "z">]><a>`, "a:start@32"},
		{`<![cdata[ > <a> ]]><b>`, "a:start@14 b:start@21"},
		{`<!-><a>`, "a:start@6"},

		// A comment ends at "-->", whatever is in it.
		{`<!-- c --><a>`, "a:start@12"},
		{`<!-- a > b --><c>`, "c:start@16"},
		{`<!-- <a> --><b>`, "b:start@14"},
		{`<!-- <a b="-->"><c>`, "c:start@18"},
		{`<!----><a>`, "a:start@9"},
		{`<!--><a>--><b>`, "b:start@13"},
		{`<!---><a>--><b>`, "b:start@14"},
		{`<!-- ]]> <a> --><b>`, "b:start@18"},
		{`<!-- <![CDATA[ --><a>`, "a:start@20"},
		{`<a><!-- </a> <b> --></a>`, "a:start@2 a:end@24"},

		// A CDATA section ends at "]]>", whatever is in it.
		{`<![CDATA[x]]><a>`, "a:start@15"},
		{`<![CDATA[<a>]]><b>`, "b:start@17"},
		{`<![CDATA[ a > b ]]><c>`, "c:start@21"},
		{`<![CDATA[ ]] > ]> <a> ]]><b>`, "b:start@27"},
		{`<![CDATA[]]><a>`, "a:start@14"},
		{`<![CDATA[<a>]]]><b>`, "b:start@18"},
		{`<![CDATA[ <!-- ]]><a>`, "a:start@20"},
		{`<![CDATA[ --> <a> ]]><b>`, "b:start@23"},
		{`<a><![CDATA[</a><b>]]></a>`, "a:start@2 a:end@26"},

		// A comment or a CDATA section that does not end takes the rest.
		{`<!-- <a>`, ""},
		{`<!-- <a> -- ><b>`, ""},
		{`<!-- <a> ]]><b>`, ""},
		{`<!--><a>`, ""},
		{`<![CDATA[ <a>`, ""},
		{`<![CDATA[ <a> ]] ><b>`, ""},
		{`<![CDATA[ <a> --><b>`, ""},

		// The end of the input.
		{``, ""},
		{`text`, ""},
		{`<`, ""},
		{`<?`, ""},
		{`<?xml`, ""},
		{`<!`, ""},
		{`<!x`, ""},
		{`<!-`, ""},
		{`<!--`, ""},
		{`<!-->`, ""},
		{`<![CDATA`, ""},
		{`<![CDATA[`, ""},
		{`<![CDATA[]]`, ""},
		{`<a><!`, "a:start@2"},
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

		// A prefixed name matches, but a name without a prefix comes first.
		{root, "vmap", "http://www.iab.net/vmap-1.0", true, 66},
		{root, "version", "1.0", true, 66},
		{`<a ns:id="1">`, "id", "1", true, 13},
		{`<a :id="1">`, "id", "1", true, 11},
		{`<a ns:id="1" id="2">`, "id", "2", true, 20},
		{`<a id="2" ns:id="1">`, "id", "2", true, 20},
		{`<M xsi:type="a" type="b">`, "type", "b", true, 25},
		{`<a ns:id="1" other:id="3">`, "id", "1", true, 26},
		{`<a a:b:id="1">`, "id", "1", true, 14},
		{`<a id="1" id="2">`, "id", "1", true, 17},

		// White space of any kind separates attributes and can surround '='.
		{"<a\tid=\"1\">", "id", "1", true, 10},
		{"<a\nid=\"1\">", "id", "1", true, 10},
		{"<a\r\n  id=\"1\"\r\n>", "id", "1", true, 15},
		{`<a id = "1">`, "id", "1", true, 12},
		{"<a id\t=\n\"1\">", "id", "1", true, 12},
		{"<a id\n=\t\"1\">", "id", "1", true, 12},
		{"<a id\r\n=\r\n\"1\">", "id", "1", true, 14},
		{`<a id="1"b="2">`, "b", "2", true, 15},

		// A value is in double or single quotes and can hold the other kind.
		{`<a id='1'>`, "id", "1", true, 10},
		{`<a id=''>`, "id", "", true, 9},
		{`<a id='1' b="2">`, "id", "1", true, 16},
		{`<a id='1' b="2">`, "b", "2", true, 16},
		{`<a id='say "hi"'>`, "id", `say "hi"`, true, 17},
		{`<a id="it's">`, "id", "it's", true, 13},
		{`<a x=' id="5"' id="6">`, "id", "6", true, 22},
		{`<a x=" id='5'" id='6'>`, "id", "6", true, 22},

		// What is not name="value" is skipped. There is no value without quotes.
		{`<a id=1>`, "id", "", false, 8},
		{`<a id=1 b="2">`, "id", "", false, 14},
		{`<a id=1 b="2">`, "b", "2", true, 14},
		{`<a id:"1">`, "id", "", false, 10},
		{`<a id>`, "id", "", false, 6},
		{`<a id b="2">`, "b", "2", true, 12},
		{`<a = "1" b="2">`, "b", "2", true, 15},
		{`<a "1" b="2">`, "b", "2", true, 13},
		{`<a / b="2">`, "b", "2", true, 11},
		{`<a "b="2">`, "b", "2", true, 10},
		{`<a 'b="2">`, "b", "2", true, 10},
		{`<a =>`, "id", "", false, 5},
		{`<a '>`, "id", "", false, 5},
		{`<a x=" id="5">`, "id", "", false, 14},

		// Values are not decoded.
		{`<a id="a&amp;b">`, "id", "a&amp;b", true, 16},

		// A value can hold '>', which does not end the tag.
		{`<a id="x>y">`, "id", "x>y", true, 12},
		{`<a id='>'>`, "id", ">", true, 10},
		{`<a id="x>y" b="2">`, "b", "2", true, 18},
		{`<a id="x>y>z" b=">>">`, "b", ">>", true, 21},
		{`<a id="x>y"/>`, "id", "x>y", true, 13},

		// A value before the first '>' can hold '<'.
		{`<a id="x<y">`, "id", "x<y", true, 12},

		// Reading stops at a '<' between the attributes. The tag still ends at
		// the first '>'.
		{`<a id="1" <b x="2">`, "id", "1", true, 19},
		{`<a id="1" <b x="2">`, "x", "", false, 19},
		{`<a id="1"<b c="2">`, "id", "1", true, 18},
		{`<a id="1"<b c="2">`, "c", "", false, 18},
		{`<a <b id="1">`, "id", "", false, 13},
		{`<a id<b="1">`, "b", "", false, 12},
		{`<a id<b c="1">`, "c", "", false, 14},
		{`<a id=<b c="1">`, "c", "", false, 15},
		{`<a x="<" id="1">`, "id", "1", true, 16},

		// The tag does not go past a '>' for a quote that is never closed, or
		// that has a '<' before it is closed.
		{`<a id="x<y>z" b="2">`, "b", "", false, 11},
		{`<a id=">`, "id", "", false, 8},
		{`<a id="1>`, "id", "", false, 9},
		{`<a b:id="x>`, "id", "", false, 11},
		{`<a b:id="x" id="1>`, "id", "x", true, 18},
		{`<a ns:id="" id="2>`, "id", "", true, 18},
		{`<a id="1><b id="2">`, "id", "", false, 9},
		{`<a b="0" id="1><c d="2">`, "b", "0", true, 15},
		{`<a b="0" id="1><c d="2">`, "id", "", false, 15},
		{`<a id="x>y`, "id", "", false, 9},
		{`<a id="x>y" b="1`, "id", "", false, 9},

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

func TestScanNextAfterEndAttrs(t *testing.T) {
	// Past the attributes, the next tag is the one after the '>', also when
	// reading the attributes stopped before it.
	for _, c := range []struct{ doc, want string }{
		{`<a b="1"><c>`, "c"},
		{`<a b="1"/><c>`, "c"},
		{`<a b="1" <c d="2"><e>`, "e"},
		{`<a b="1" <c d="2"/><e>`, "e"},
		{`<a b="1" c="2><d e="3"><f>`, "d"},
	} {
		s := scan{data: []byte(c.doc)}
		s.next()
		if b := s.attr("b"); string(b) != "1" {
			t.Errorf("b of %q = %q", c.doc, b)
		}
		s.endAttrs()
		if name, _, _ := s.next(); string(name) != c.want {
			t.Errorf("the tag after the attributes of %q is %q, want %q", c.doc, name, c.want)
		}
	}
}

func TestScanAttrOfMediaFile(t *testing.T) {
	// VAST 4 defines 14 attributes for a MediaFile, more than for any other
	// element. They are kept without an allocation.
	is := is.New(t)
	s := scan{data: []byte(`<MediaFile id="1" delivery="progressive" type="video/mp4" bitrate="5000" ` +
		`minBitrate="4000" maxBitrate="6000" width="1920" height="1080" scalable="true" ` +
		`maintainAspectRatio="true" codec="h264" apiFramework="VPAID" fileSize="1000" mediaType="2D"/>`)}
	s.next()
	is.Equal(s.nAttrs, 14)
	is.Equal(cap(s.attrMore), 0)
	is.Equal(string(s.attr("id")), "1")
	is.Equal(string(s.attr("mediaType")), "2D")
}

func TestScanAttrManyAttributes(t *testing.T) {
	is := is.New(t)
	var tag strings.Builder
	tag.WriteString("<a")
	const count = 3 * len(scan{}.attrBuf)
	for i := range count {
		fmt.Fprintf(&tag, " n%d='v%d'", i, i)
	}
	tag.WriteString("/>")

	s := scan{data: []byte(tag.String())}
	_, _, selfClose := s.next()
	is.True(selfClose)
	for i := range count {
		is.Equal(string(s.attr("n"+strconv.Itoa(i))), "v"+strconv.Itoa(i))
	}
	is.True(s.attr("n"+strconv.Itoa(count)) == nil)
	s.endAttrs()
	is.Equal(s.pos, tag.Len())

	// The next tag starts without the attributes of this one.
	s = scan{data: []byte(tag.String() + `<b n1="other">`)}
	s.next()
	s.next()
	is.Equal(string(s.attr("n1")), "other")
	is.True(s.attr("n0") == nil)
	is.True(s.attr("n"+strconv.Itoa(count-1)) == nil)
}

func TestScanAttrOfTagsThatAreNotClosed(t *testing.T) {
	// Every one of these start tags has its '>' at the end of the document.
	// Reading the attributes of a tag stops where the next tag starts.
	// Reading on to the '>' would take seconds for a large document.
	const tags = 300
	for _, c := range []struct {
		tag   string
		attrs int
		b     string
	}{
		{`<a b="c" `, 1, "c"},
		{`<a b`, 0, ""}, // the next tag starts right after a name
	} {
		s := scan{data: append(bytes.Repeat([]byte(c.tag), tags), '>')}
		for i := range tags {
			name, isEnd, selfClose := s.next()
			b := s.attr("b")
			if string(name) != "a" || isEnd || selfClose || string(b) != c.b {
				t.Fatalf("tag %q at %d: end tag %v, self-closing %v, b = %q", name, s.pos, isEnd, selfClose, b)
			}
			if got := s.nAttrs + len(s.attrMore); got != c.attrs {
				t.Fatalf("tag %d of %q has %d attributes, want %d", i, c.tag, got, c.attrs)
			}
			// The last tag is read to the '>'.
			readTo := (i + 1) * len(c.tag)
			if i == tags-1 {
				readTo = len(s.data)
			}
			if s.readTo != readTo {
				t.Fatalf("tag %d of %q was read to %d, want %d", i, c.tag, s.readTo, readTo)
			}
		}
		if name, _, _ := s.next(); name != nil {
			t.Fatalf("a tag %q after the last one", name)
		}
	}
}

func TestScanAttrValuesThatHoldTags(t *testing.T) {
	// Each value holds what looks like a start tag. Taking it for one would
	// read the rest of the outer tag again for each value.
	const values = 100
	doc := "<a " + strings.Repeat(`x="<a " `, values) + "><b>"
	for _, readAttrs := range []bool{false, true} {
		s := scan{data: []byte(doc)}
		name, _, _ := s.next()
		if got := s.nAttrs + len(s.attrMore); string(name) != "a" || got != values {
			t.Fatalf("tag %q has %d attributes, want a with %d", name, got, values)
		}
		if readAttrs {
			if x := s.attr("x"); string(x) != "<a " {
				t.Fatalf("x = %q", x)
			}
			s.endAttrs()
		}
		// The next tag is the one after the '>', whether the caller went
		// past the attributes or not.
		if name, _, _ = s.next(); string(name) != "b" || s.pos != len(doc)-1 {
			t.Fatalf("the next tag is %q at %d, want b at %d", name, s.pos, len(doc)-1)
		}
		if got := s.nAttrs + len(s.attrMore); got != 0 {
			t.Fatalf("b has %d attributes", got)
		}
	}
}

func TestScanAttrKeepsTheFirstAttributes(t *testing.T) {
	is := is.New(t)
	var tag strings.Builder
	tag.WriteString("<a")
	const count = maxAttrs + 50
	for i := range count {
		fmt.Fprintf(&tag, ` n%d="v%d"`, i, i)
	}
	tag.WriteString(` last=">"/>`)

	s := scan{data: []byte(tag.String() + "<b>")}
	_, _, selfClose := s.next()
	is.True(selfClose) // the tag is read to its end
	is.Equal(s.nAttrs+len(s.attrMore), maxAttrs)
	is.Equal(cap(s.attrMore) < 2*maxAttrs, true)
	for i := range maxAttrs {
		is.Equal(string(s.attr("n"+strconv.Itoa(i))), "v"+strconv.Itoa(i))
	}
	is.True(s.attr("n"+strconv.Itoa(maxAttrs)) == nil)
	is.True(s.attr("last") == nil)
	name, _, _ := s.next()
	is.Equal(string(name), "b")
}

func TestScanAttrIndentation(t *testing.T) {
	// The runs of spaces are longer and shorter than the eight that are
	// skipped at a time, and the last tag ends the input, so that there are
	// fewer than eight bytes left to look at.
	for before := range 41 {
		for after := range 20 {
			tag := "<a\n" + strings.Repeat(" ", before) + `id="1"` + strings.Repeat(" ", after)
			for _, end := range []string{">", "/>", "b='2'>", "\t>"} {
				doc := tag + end
				s := scan{data: []byte(doc)}
				_, _, selfClose := s.next()
				id := s.attr("id")
				s.endAttrs()
				if string(id) != "1" || selfClose != (end == "/>") || s.pos != len(doc) {
					t.Fatalf("%q: id %q, self-closing %v, position %d of %d", doc, id, selfClose, s.pos, len(doc))
				}
			}

			// Without a '>' there is no tag to read attributes from.
			s := scan{data: []byte(tag)}
			s.next()
			if id := s.attr("id"); id != nil || s.pos != 2 {
				t.Fatalf("%q: id %q, position %d", tag, id, s.pos)
			}
		}
	}
}

// xmlStartTag reads the start tag that doc begins with the way encoding/xml
// does. It returns the name of the tag, its attributes in order, its length
// and whether it is self-closing. Names are as written, with any prefix. ok
// is false when encoding/xml does not accept the tag.
func xmlStartTag(doc string) (name string, attrs [][2]string, length int, selfClosing, ok bool) {
	written := func(name xml.Name) string {
		if name.Space != "" {
			return name.Space + ":" + name.Local
		}
		return name.Local
	}
	d := xml.NewDecoder(strings.NewReader(doc))
	tok, err := d.RawToken()
	if err != nil {
		return "", nil, 0, false, false
	}
	start, isStart := tok.(xml.StartElement)
	if !isStart {
		return "", nil, 0, false, false
	}
	length = int(d.InputOffset())
	for _, a := range start.Attr {
		attrs = append(attrs, [2]string{written(a.Name), a.Value})
	}
	// For a self-closing tag the end comes next without reading any further.
	if tok, err = d.RawToken(); err == nil {
		_, isEnd := tok.(xml.EndElement)
		selfClosing = isEnd && int(d.InputOffset()) == length
	}
	return written(start.Name), attrs, length, selfClosing, true
}

// checkStartTag reads the start tag that doc begins with and compares the
// result with encoding/xml where that accepts the tag. It reports whether it
// did.
func checkStartTag(t *testing.T, doc string) bool {
	t.Helper()
	s := scan{data: []byte(doc)}
	name, isEnd, selfClose := s.next()

	// Whatever the input is, the attributes lie in order inside the tag.
	at := s.pos
	for i := 0; i < s.nAttrs+len(s.attrMore); i++ {
		var a attrSpan
		if i < s.nAttrs {
			a = s.attrBuf[i]
		} else {
			a = s.attrMore[i-s.nAttrs]
		}
		if a.name < at || a.nameEnd < a.name || a.val <= a.nameEnd || a.valEnd < a.val || a.valEnd >= s.afterTag-1 {
			t.Fatalf("attribute %d of %q is at %+v, outside %d to %d", i, doc, a, at, s.afterTag-1)
		}
		at = a.valEnd + 1
	}
	if s.afterTag > 0 && doc[s.afterTag-1] != '>' {
		t.Fatalf("the tag of %q ends at %d, which is not a '>'", doc, s.afterTag-1)
	}
	// Reading stops inside the tag, and next goes on from there or from the
	// end of the name.
	if s.readTo > s.afterTag || (s.readTo != 0 && s.readTo < s.pos) || (s.afterTag == 0 && s.readTo != 0) {
		t.Fatalf("the tag of %q was read to %d, outside %d to %d", doc, s.readTo, s.pos, s.afterTag)
	}

	wantName, attrs, length, wantSelfClose, ok := xmlStartTag(doc)
	if !ok {
		return false
	}
	wantName = wantName[strings.IndexByte(wantName, ':')+1:] // the scanner leaves out a prefix
	if string(name) != wantName || isEnd || selfClose != wantSelfClose || s.afterTag != length {
		t.Fatalf("tag of %q: name %q, end tag %v, self-closing %v, length %d; want %q, false, %v, %d",
			doc, name, isEnd, selfClose, s.afterTag, wantName, wantSelfClose, length)
	}
	// Where encoding/xml accepts the tag, all of it was read, so that next
	// goes on after it. A tag that ends right after its name is not read.
	if s.readTo != length && (s.readTo != 0 || length != s.pos+1) {
		t.Fatalf("the tag of %q was read to %d, want %d", doc, s.readTo, length)
	}
	attrs = attrs[:min(len(attrs), maxAttrs)]
	if got := s.nAttrs + len(s.attrMore); got != len(attrs) {
		t.Fatalf("%q has %d attributes, want %d: %q", doc, got, len(attrs), attrs)
	}

	// For each local name, the first attribute without a prefix is the one,
	// or else the first one with a prefix.
	want := map[string]string{}
	plain := map[string]bool{}
	for _, a := range attrs {
		local := a[0][strings.LastIndexByte(a[0], ':')+1:]
		_, seen := want[local]
		if isPlain := local == a[0]; !seen || (isPlain && !plain[local]) {
			want[local] = a[1]
			plain[local] = plain[local] || isPlain
		}
	}
	for local, value := range want {
		got := s.attr(local)
		if got == nil {
			t.Fatalf("%q has no attribute %q, want %q", doc, local, value)
		}
		// encoding/xml decodes references and normalises line ends, which the
		// scanner leaves to the caller.
		if bytes.IndexByte(got, '&') >= 0 {
			continue
		}
		normal := strings.ReplaceAll(strings.ReplaceAll(string(got), "\r\n", "\n"), "\r", "\n")
		if normal != value {
			t.Fatalf("attribute %q of %q = %q, want %q", local, doc, normal, value)
		}
	}
	if s.attr("absent") != nil {
		t.Fatalf("%q has an attribute named absent", doc)
	}
	return true
}

// startTagSeeds are tags that encoding/xml accepts and tags that it rejects.
var startTagSeeds = []string{
	`<e>`, `<e/>`, `<e a="1">`, `<e a='1'/>`, "<e\ta = '1'\n\tb=\"2\"\r\n>", `<e ns:a="1" a="2" x:b=''>`,
	`<e a="x>y" b='"'/>`, `<e a='/>' >`, `<e a="1"b="2">`, `<e a=1>`, `<e a>`, `<e a="1`, `<e a="1><f b="2">`,
	`<e :a="1" a:="2" _b-c.d="3">`, `<e a="1" a="2">`, `<e></e>`, `<e a="1"></e>`, "<e a=\"1\r\n2\r3\">",
	`<e a="&amp;">`, `<e / >`, `<e a = >`, "<e\n        a='1'\n                b='2'\n    >", `<e         >`,
	`<e a="1"        `, `<e        `,
}

func TestScanAttrsMatchEncodingXML(t *testing.T) {
	for _, doc := range startTagSeeds {
		checkStartTag(t, doc)
	}

	// Indentation is skipped eight spaces at a time, so the runs of spaces
	// are of lengths around that.
	spaces := []string{" ", " ", " ", "  ", "\t", "\n", "\r\n", "\n    ", "\t\t\t\t\t\t\t\t\t"}
	for _, n := range []int{7, 8, 9, 15, 16, 17, 32} {
		spaces = append(spaces, strings.Repeat(" ", n), "\n"+strings.Repeat(" ", n))
	}
	names := []string{"a", "b", "id", "ns:a", "x:id", "type", "_b-c.d", "xmlns:ns"}
	junk := []string{"/", `"`, "'", "<", "=", "a", "1", " ", ">"}
	values := []string{"", "1", "a b", "x>y", "/>", "=", "it's", `say "hi"`, "a\nb", ">", "'", `"`, "<"}
	rng := rand.New(rand.NewSource(3))
	pick := func(from []string) string { return from[rng.Intn(len(from))] }

	accepted := 0
	const total = 200_000
	for range total {
		var doc strings.Builder
		doc.WriteString("<e")
		for n := rng.Intn(6); n > 0; n-- {
			if rng.Intn(20) == 0 {
				doc.WriteString(pick(junk))
			}
			doc.WriteString(pick(spaces))
			doc.WriteString(pick(names))
			if rng.Intn(5) == 0 {
				doc.WriteString(pick(spaces))
			}
			doc.WriteString("=")
			if rng.Intn(5) == 0 {
				doc.WriteString(pick(spaces))
			}
			quote := pick([]string{`"`, `"`, "'"})
			doc.WriteString(quote + pick(values) + quote)
		}
		if rng.Intn(4) == 0 {
			doc.WriteString(pick(spaces))
		}
		doc.WriteString(pick([]string{">", ">", "/>", "> <f g='h'>", ""}))
		if checkStartTag(t, doc.String()) {
			accepted++
		}
	}
	// Both kinds of tags must be common for the comparison to say anything.
	if accepted < total/4 || accepted > total*3/4 {
		t.Errorf("encoding/xml accepted %d of %d tags, want between a quarter and three quarters", accepted, total)
	}
}

func FuzzScanAttrsMatchEncodingXML(f *testing.F) {
	for _, doc := range startTagSeeds {
		f.Add(strings.TrimPrefix(doc, "<e"))
	}
	f.Fuzz(func(t *testing.T, rest string) {
		checkStartTag(t, "<e"+rest)
	})
}

// tagSeen is a start or end tag of a document.
type tagSeen struct {
	kind string // "start", "empty" for a self-closing tag, or "end"
	name string // without a namespace prefix
	end  int    // the index after the tag
}

// xmlTags returns the tags of doc as encoding/xml reads them. inside says
// whether a comment or a CDATA section of doc has a '>' before its end.
//
// ok is false if encoding/xml does not accept doc. It is also false for a
// processing instruction or a declaration with a '<' or a '>' inside, which
// the scanner ends at the first '>'.
func xmlTags(doc string) (tags []tagSeen, inside, ok bool) {
	// The scanner leaves out what is before the first ':' of a name.
	local := func(name xml.Name) string {
		written := name.Local
		if name.Space != "" {
			written = name.Space + ":" + name.Local
		}
		_, after, found := strings.Cut(written, ":")
		if !found {
			return written
		}
		return after
	}
	d := xml.NewDecoder(strings.NewReader(doc))
	for {
		start := int(d.InputOffset())
		tok, err := d.RawToken()
		if err == io.EOF {
			return tags, inside, true
		}
		if err != nil {
			return nil, false, false
		}
		end := int(d.InputOffset())
		raw := doc[start:end]
		switch tok := tok.(type) {
		case xml.StartElement:
			tags = append(tags, tagSeen{"start", local(tok.Name), end})
		case xml.EndElement:
			// The end of a self-closing tag comes without reading any further.
			if start == end {
				tags[len(tags)-1].kind = "empty"
				continue
			}
			tags = append(tags, tagSeen{"end", local(tok.Name), end})
		case xml.ProcInst, xml.Directive:
			if strings.Count(raw, "<") != 1 || strings.Count(raw, ">") != 1 {
				return nil, false, false
			}
		case xml.Comment:
			inside = inside || strings.Count(raw, ">") > 1
		case xml.CharData:
			inside = inside || strings.HasPrefix(raw, cdataOpen) && strings.Count(raw, ">") > 1
		}
	}
}

// scanTags returns the tags of doc as the scanner reads them. endAttrs says
// whether it moves past the attributes of each start tag, as the decoder does
// for the elements it reads. Otherwise it goes on right after the name, as
// the decoder does for the elements it skips.
func scanTags(t *testing.T, doc string, endAttrs bool) []tagSeen {
	t.Helper()
	s := scan{data: []byte(doc)}
	var tags []tagSeen
	for {
		name, isEnd, selfClose := s.next()
		if name == nil {
			return tags
		}
		// A tag is at least two bytes.
		if len(tags) > len(doc) {
			t.Fatalf("%d tags in the %d bytes of %q", len(tags), len(doc), doc)
		}
		switch {
		case isEnd:
			tags = append(tags, tagSeen{"end", string(name), s.pos})
		case selfClose:
			tags = append(tags, tagSeen{"empty", string(name), s.afterTag})
		default:
			tags = append(tags, tagSeen{"start", string(name), s.afterTag})
		}
		if endAttrs {
			s.endAttrs()
		}
	}
}

// checkTags compares the tags that the scanner reads in doc with those of
// encoding/xml, if that accepts doc. It reports whether it does, and whether
// a comment or a CDATA section of doc has a '>' before its end.
func checkTags(t *testing.T, doc string) (accepted, inside bool) {
	t.Helper()
	want, inside, accepted := xmlTags(doc)
	for _, endAttrs := range []bool{true, false} {
		// The scanner reads every document to its end, accepted or not.
		got := scanTags(t, doc, endAttrs)
		if accepted && !slices.Equal(got, want) {
			t.Errorf("%q, moving past attributes %v:\n got %v\nwant %v", doc, endAttrs, got, want)
		}
	}
	return accepted, inside
}

var tagSeeds = []string{
	`<a><b c="d"/></a>`, `<ns:a></ns:a>`, `<a b="c>d" e='f'>text</a>`, `<?xml version="1.0"?><a/>`, `<!DOCTYPE a><a/>`,
	`<a><!-- c --></a>`, `<a><!-- <b> --></a>`, `<a><!-- > </a> <b c="--> --></a>`, `<!----><a/>`, `<!---><a/>-->`,
	`<a><![CDATA[x]]></a>`, `<a><![CDATA[<b>]]></a>`, `<a><![CDATA[ ]] > ]> </a> <!-- ]]></a>`, `<![CDATA[]]><a/>`,
	`<a><![CDATA[<b>]]]></a>`, `<a>]]</a>`, `<a>--></a>`, `<a><!-- <b>`, `<a><![CDATA[ <b> ]] >`, `<a><!-><b>`,
	`<a><?p <b> ?></a>`, `<!DOCTYPE a [<!ENTITY b "<c>">]><a/>`, `<:a></:a>`, `<a:></a:>`,
}

func TestScanTagsMatchEncodingXML(t *testing.T) {
	for _, doc := range tagSeeds {
		checkTags(t, doc)
	}

	tags := []string{
		"<a>", "</a>", "<b/>", `<ns:c d="e>f">`, "</ns:c>", "<Tracking event='start'>", "</Tracking>",
		`<g h="1" i='2' />`,
	}
	texts := []string{"x", " ", "\n", ">", "]]", "]>", "--", "-->", "&amp;"}
	// What is put inside comments and CDATA sections.
	contents := []string{
		"x", " ", "\n", "<a>", "</a>", "<b c='d'/>", "<", ">", "-", "->", "--", "-->", "]", "]]", "]>", "]]>", "<!--",
		"<![CDATA[", "<?", "?>", `"`, "'", "&", "!",
	}
	others := []string{`<?p q?>`, `<!DOCTYPE a>`, "<!--", "-->", "<![CDATA[", "]]>", "<", "<?", "<!", "&"}
	rng := rand.New(rand.NewSource(4))
	pick := func(from []string) string { return from[rng.Intn(len(from))] }

	accepted, inside := 0, 0
	const total = 200_000
	for range total {
		var doc strings.Builder
		for n := 1 + rng.Intn(8); n > 0; n-- {
			switch r := rng.Intn(20); {
			case r < 7:
				doc.WriteString(pick(tags))
			case r < 10:
				doc.WriteString(pick(texts))
			case r < 19:
				opening, closing := commentOpen, "-->"
				if r < 14 {
					opening, closing = cdataOpen, "]]>"
				}
				doc.WriteString(opening)
				for m := rng.Intn(4); m > 0; m-- {
					doc.WriteString(pick(contents))
				}
				doc.WriteString(closing)
			default:
				doc.WriteString(pick(others))
			}
		}
		ok, has := checkTags(t, doc.String())
		if ok {
			accepted++
		}
		if ok && has {
			inside++
		}
	}
	// The comparison says something only if encoding/xml accepts many of the
	// documents, and many of those have a '>' inside a comment or a CDATA
	// section.
	if accepted < total/2 || inside < total/4 {
		t.Errorf("encoding/xml accepted %d of %d documents, %d with a '>' inside a comment or a CDATA section",
			accepted, total, inside)
	}
}

func FuzzScanTagsMatchEncodingXML(f *testing.F) {
	for _, doc := range tagSeeds {
		f.Add(doc)
	}
	f.Add(compactVast)
	f.Fuzz(func(t *testing.T, doc string) {
		checkTags(t, doc)
	})
}

func TestScanNextOfTagsThatAreNotClosed(t *testing.T) {
	// The search for the '>' of each of these tags goes to the end of the
	// document. A million such searches take tens of seconds. Remembering
	// where the search ended takes milliseconds.
	const (
		tags  = 1_000_000
		limit = 5 * time.Second
	)
	for _, c := range []struct {
		tag, last string
		isEnd     bool
	}{
		{"<a ", "", false},  // no '>' at all
		{"<a ", ">", false}, // one '>', at the end of the document
		{"</a ", "", true},
	} {
		doc := append(bytes.Repeat([]byte(c.tag), tags), c.last...)
		deadline := time.Now().Add(limit)
		s := scan{data: doc}
		for i := range tags {
			name, isEnd, selfClose := s.next()
			if string(name) != "a" || isEnd != c.isEnd || selfClose {
				t.Fatalf("%q, tag %d: %q, end tag %v, self-closing %v", c.tag+c.last, i, name, isEnd, selfClose)
			}
			if i%1024 == 0 && time.Now().After(deadline) {
				t.Fatalf("%q: read %d of %d tags in %v", c.tag+c.last, i, tags, limit)
			}
		}
		if name, _, _ := s.next(); name != nil {
			t.Fatalf("%q: a tag %q after the last one", c.tag+c.last, name)
		}
	}
}

func TestScanReadsSingleQuotedAttributesOfSamples(t *testing.T) {
	is := is.New(t)
	doc, err := os.ReadFile("sample-vmap/testVast.xml")
	is.NoErr(err)
	vast, err := DecodeVastScan(doc)
	is.NoErr(err)
	is.Equal(vast.Ad[0].InLine.Extensions, []Extension{{
		ExtensionType: "FreeWheel",
		CreativeParameters: []CreativeParameter{{
			CreativeId: "132285420", Name: "AdType", CreativeParameterType: "Linear", Value: "bumper",
		}},
	}})

	// Both decoders read the same attributes from the samples.
	decoded, err := DecodeVast(doc)
	is.NoErr(err)
	is.Equal(vast.Ad[0].InLine.Extensions, decoded.Ad[0].InLine.Extensions)

	doc, err = os.ReadFile("sample-vmap/testVmap.xml")
	is.NoErr(err)
	scanned, err := DecodeVmapScan(doc)
	is.NoErr(err)
	tokens, err := DecodeVmap(doc)
	is.NoErr(err)
	extensions := 0
	for i, adBreak := range scanned.AdBreaks {
		for j, ad := range adBreak.AdSource.VASTData.VAST.Ad {
			want := tokens.AdBreaks[i].AdSource.VASTData.VAST.Ad[j].InLine.Extensions
			is.Equal(ad.InLine.Extensions, want)
			extensions += len(want)
		}
	}
	is.True(extensions > 0) // the sample has extensions to compare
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

// markupVast has elements that the decoder reads inside comments and CDATA
// sections, where they are not elements.
const markupVast = `<?xml version="1.0"?>
<VAST version="4.0">
  <Ad id="a">
    <InLine>
      <!--
      <Impression>https://example.com/commented-out-1</Impression>
      <Impression>https://example.com/commented-out-2</Impression>
      -->
      <Impression>https://example.com/impression</Impression>
      <Creatives>
        <Creative id="c">
          <Linear>
            <Duration>00:00:10</Duration>
            <TrackingEvents>
              <!--
              <Tracking event="start">https://example.com/commented-out-1</Tracking>
              <Tracking event="firstQuartile">https://example.com/commented-out-2</Tracking>
              -->
              <Tracking event="complete">https://example.com/complete</Tracking>
            </TrackingEvents>
          </Linear>
          <CompanionAds>
            <Companion>
              <HTMLResource><![CDATA[<a href="https://example.com/"><Tracking event="start">in HTML</Tracking>
                <MediaFile>in HTML</MediaFile></a></Creative><Creative id="in HTML">]]></HTMLResource>
            </Companion>
          </CompanionAds>
        </Creative>
      </Creatives>
      <Extensions>
        <Extension type="x"><Note><![CDATA[<b></Extension><Extension type="in CDATA">]]></Note></Extension>
      </Extensions>
    </InLine>
  </Ad>
</VAST>`

// markupVmap is the same for VMAP.
const markupVmap = `<vmap:VMAP xmlns:vmap="http://www.iab.net/vmap-1.0" version="1.0">
  <!--
  <vmap:AdBreak breakId="commented out 1" timeOffset="start"></vmap:AdBreak>
  <vmap:AdBreak breakId="commented out 2" timeOffset="end"></vmap:AdBreak>
  -->
  <vmap:AdBreak breakId="b" breakType="linear" timeOffset="00:10:00">
    <vmap:AdSource><vmap:VASTData><VAST version="4.0"><Ad id="a"><InLine>
      <AdTitle><![CDATA[title]]></AdTitle>
    </InLine></Ad></VAST></vmap:VASTData></vmap:AdSource>
    <vmap:TrackingEvents>
      <!--
      <vmap:Tracking event="breakStart">https://example.com/commented-out-1</vmap:Tracking>
      <vmap:Tracking event="error">https://example.com/commented-out-2</vmap:Tracking>
      -->
      <vmap:Tracking event="breakEnd">https://example.com/end</vmap:Tracking>
    </vmap:TrackingEvents>
    <vmap:Extensions>
      <vmap:Extension type="x"><![CDATA[<b></vmap:AdBreak><vmap:AdBreak breakId="in CDATA">]]></vmap:Extension>
    </vmap:Extensions>
  </vmap:AdBreak>
</vmap:VMAP>`

func TestScanDecodeSkipsCommentsAndCDATA(t *testing.T) {
	is := is.New(t)

	vast, err := DecodeVastScan([]byte(markupVast))
	is.NoErr(err)
	is.Equal(len(vast.Ad), 1)
	inline := vast.Ad[0].InLine
	is.Equal(inline.Impression, []Impression{{Text: "https://example.com/impression"}})
	is.Equal(len(inline.Creatives), 1)
	linear := inline.Creatives[0].Linear
	is.Equal(linear.TrackingEvents, []TrackingEvent{{Event: "complete", Text: "https://example.com/complete"}})
	is.Equal(len(linear.MediaFiles), 0)
	is.Equal(len(inline.Extensions), 1)
	reference, err := DecodeVast([]byte(markupVast))
	is.NoErr(err)
	is.Equal(vast, reference) // the token decoder reads the same

	vmap, err := DecodeVmapScan([]byte(markupVmap))
	is.NoErr(err)
	is.Equal(len(vmap.AdBreaks), 1)
	is.Equal(vmap.AdBreaks[0].Id, "b")
	is.Equal(vmap.AdBreaks[0].TrackingEvents, []TrackingEvent{{Event: "breakEnd", Text: "https://example.com/end"}})
	is.Equal(vmap.AdBreaks[0].AdSource.VASTData.VAST.Ad[0].InLine.AdTitle, "title")
	referenceVmap, err := DecodeVmap([]byte(markupVmap))
	is.NoErr(err)
	is.Equal(vmap, referenceVmap)

	// A comment with a '>' in its text, and one that does not end.
	vast, err = DecodeVastScan([]byte(`<VAST version="4.0"><Ad id="a"><InLine><!-- a > b ` +
		`<Impression>commented out</Impression> --><Impression>u</Impression><!-- <AdTitle>t</AdTitle>` +
		`</InLine></Ad></VAST>`))
	is.NoErr(err)
	is.Equal(vast, VAST{Version: "4.0", Ad: []Ad{{Id: "a", InLine: &InLine{Impression: []Impression{{Text: "u"}}}}}})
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
	is.Equal(vast, VAST{}) // a self-closing VAST is empty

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
	is.Equal(*vmap.AdBreaks[0].AdSource.VASTData.VAST, VAST{}) // a self-closing VAST in a break is empty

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
