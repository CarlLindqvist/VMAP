package vmap

import (
	"strings"
	"testing"
	"time"

	"github.com/matryer/is"
)

// cdataTexts are what stands in a CDATA section, and the text the scan
// decoder reads from it.
var cdataTexts = []struct{ content, want string }{
	{"x", "x"}, {" x", "x"}, {"x ", "x"}, {" x ", "x"}, {"\tx\t", "x"}, {"\nx\n", "x"}, {"\rx\r", "x"},
	{"\r\nx\r\n", "x"}, {"\n\t x \t\n", "x"}, {"   x", "x"}, {"x   ", "x"},
	{"\n    https://example.com/a?b=1&c=2\n  ", "https://example.com/a?b=1&c=2"},

	// White space inside the text is kept.
	{" a b ", "a b"}, {"a\nb", "a\nb"}, {" a \r\n b ", "a \r\n b"}, {"a\u00a0b", "a\u00a0b"},

	// Nothing is left of white space alone.
	{"", ""}, {" ", ""}, {"\n", ""}, {" \t\r\n ", ""}, {"\u00a0", ""}, {" \u2003 ", ""},

	// The other white space of bytes.TrimSpace.
	{"\vx\f", "x"}, {"\u00a0x\u00a0", "x"}, {"\u0085x\u2003", "x"}, {"\u3000x", "x"}, {"x\u2028", "x"},
	{" \u00a0 x \u00a0 ", "x"},

	// What is not white space is kept: other control characters, characters
	// without a width, and bytes that are not ASCII, whether they are UTF-8
	// or not.
	{"\u200bx\u200b", "\u200bx\u200b"}, {"\ufeffx", "\ufeffx"}, {" \u200b ", "\u200b"},
	{"\x00x\x00", "\x00x\x00"}, {"\x1fx", "\x1fx"}, {"x\x1f", "x\x1f"}, {"\x7fx\x7f", "\x7fx\x7f"},
	{"öxö", "öxö"}, {"€", "€"}, {"\xffx\xff", "\xffx\xff"}, {"\xc2x\xa0", "\xc2x\xa0"}, {"\xa0x", "\xa0x"},
	{" ö ", "ö"}, {"€ ", "€"}, {" \xff", "\xff"}, {"\xff ", "\xff"}, {" \x00 ", "\x00"}, {"!x~", "!x~"},
	{" !x~ ", "!x~"},

	// References are not decoded in CDATA.
	{" a&amp;b ", "a&amp;b"}, {" &#32; ", "&#32;"},

	// Markup is text in CDATA.
	{" <b> ", "<b>"}, {" ]] > ", "]] >"}, {" ] ", "]"}, {" <![CDATA[ ", "<![CDATA["},
}

// checkCDATA reads content from a CDATA section, with the scanner and with
// the decoder, and compares with want. content does not end the section.
func checkCDATA(t *testing.T, content, want string) {
	t.Helper()
	for _, before := range []string{"", " \r\n\t"} {
		doc := []byte("<a>" + before + "<![CDATA[" + content + "]]></a>")
		s := scan{data: doc, pos: len("<a>")}
		got, wasCDATA := s.text()
		if string(got) != want || !wasCDATA {
			t.Errorf("text of %q = %q, %v, want %q, true", doc, got, wasCDATA, want)
		}
		if after := string(doc[s.pos:]); after != "</a>" {
			t.Errorf("text of %q stops before %q, want before \"</a>\"", doc, after)
		}
		if len(got) > 0 && !within(byteStr(got), doc) {
			t.Errorf("text of %q is a copy", doc)
		}
	}

	doc := `<VAST version="4.0"><Ad id="1"><InLine><AdTitle><![CDATA[` + content + `]]></AdTitle>` +
		`<AdSystem>after</AdSystem></InLine></Ad></VAST>`
	vast, err := DecodeVastScan([]byte(doc))
	if err != nil || len(vast.Ad) != 1 || vast.Ad[0].InLine == nil {
		t.Fatalf("DecodeVastScan(%q) = %+v, %v", doc, vast, err)
	}
	if inline := vast.Ad[0].InLine; inline.AdTitle != want || inline.AdSystem != "after" {
		t.Errorf("DecodeVastScan(%q) has the title %q and the system %q, want %q and \"after\"",
			doc, inline.AdTitle, inline.AdSystem, want)
	}
}

func TestScanTrimsCDATA(t *testing.T) {
	is := is.New(t)
	trimmed := 0
	for _, c := range cdataTexts {
		checkCDATA(t, c.content, c.want)
		is.Equal(strings.TrimSpace(c.content), c.want)            // strings.TrimSpace
		is.True(!strings.Contains(c.content, string(cdataClose))) // content that ends the section early
		if c.content != c.want {
			trimmed++
		}
	}
	is.True(trimmed >= 20 && len(cdataTexts)-trimmed >= 10) // rows of both kinds
}

// spacedVmap has every text the decoders read in a CDATA section, with white
// space around it.
const spacedVmap = `<vmap:VMAP xmlns:vmap="http://www.iab.net/videosuite/vmap" version="1.0">` +
	`<vmap:AdBreak breakId="b" breakType="linear" timeOffset="start">` +
	`<vmap:AdSource><vmap:VASTAdData>` + spacedVast + `</vmap:VASTAdData></vmap:AdSource>` +
	`<vmap:TrackingEvents><vmap:Tracking event="breakStart"><![CDATA[` + "\n  https://example.com/break  \n" +
	`]]></vmap:Tracking></vmap:TrackingEvents></vmap:AdBreak></vmap:VMAP>`

const spacedVast = `<VAST version="4.0"><Ad id="a"><InLine>` +
	`<AdSystem><![CDATA[ system ]]></AdSystem><AdTitle><![CDATA[` + "\ttitle of two words\t" + `]]></AdTitle>` +
	`<Error><![CDATA[` + "\r\nhttps://example.com/error\r\n" + `]]></Error>` +
	`<Impression id="i"><![CDATA[` + "\n      https://example.com/impression?a=1&b=2\n    " + `]]></Impression>` +
	`<Creatives><Creative id="c"><UniversalAdId idRegistry="r"><![CDATA[ universal ]]></UniversalAdId><Linear>` +
	`<Duration><![CDATA[ 00:00:10 ]]></Duration>` +
	`<TrackingEvents><Tracking event="start"><![CDATA[ https://example.com/start ]]></Tracking></TrackingEvents>` +
	`<VideoClicks><ClickThrough id="ct"><![CDATA[` + "\n https://example.com/through \n" + `]]></ClickThrough>` +
	`<ClickTracking id="k"><![CDATA[  https://example.com/click]]></ClickTracking></VideoClicks>` +
	`<MediaFiles><MediaFile delivery="streaming" type="application/x-mpegURL"><![CDATA[` +
	"\n          https://example.com/media.m3u8\n        " + `]]></MediaFile></MediaFiles></Linear></Creative>` +
	`</Creatives><Extensions><Extension type="FreeWheel"><CreativeParameters>` +
	`<CreativeParameter creativeId="1" name="AdType" type="Linear"><![CDATA[ Bumper ]]></CreativeParameter>` +
	`</CreativeParameters></Extension></Extensions></InLine></Ad></VAST>`

func trimmedSpacedVast() VAST {
	return VAST{
		Version: "4.0",
		Ad: []Ad{{
			Id: "a",
			InLine: &InLine{
				AdSystem:   "system",
				AdTitle:    "title of two words",
				Impression: []Impression{{Id: "i", Text: "https://example.com/impression?a=1&b=2"}},
				Creatives: []Creative{{
					Id:            "c",
					UniversalAdId: &UniversalAdId{IdRegistry: "r", Id: "universal"},
					Linear: &Linear{
						Duration:       Duration{10 * time.Second},
						TrackingEvents: []TrackingEvent{{Event: "start", Text: "https://example.com/start"}},
						MediaFiles: []MediaFile{{
							Text:      "https://example.com/media.m3u8",
							Delivery:  "streaming",
							MediaType: "application/x-mpegURL",
						}},
						ClickThrough:  &ClickThrough{Id: "ct", Text: "https://example.com/through"},
						ClickTracking: []ClickTracking{{Id: "k", Text: "https://example.com/click"}},
					},
				}},
				Extensions: []Extension{{
					ExtensionType: "FreeWheel",
					CreativeParameters: []CreativeParameter{{
						CreativeId: "1", Name: "AdType", Value: "Bumper", CreativeParameterType: "Linear",
					}},
				}},
				Error: &Error{Value: "https://example.com/error"},
			},
		}},
	}
}

// TestDecodeCDATAWithSpaceAroundInEveryField reads the same text from every
// CDATA section with both decoders: the text without the white space around
// it.
func TestDecodeCDATAWithSpaceAroundInEveryField(t *testing.T) {
	is := is.New(t)
	wantVast := trimmedSpacedVast()

	scannedVast, err := DecodeVastScan([]byte(spacedVast))
	is.NoErr(err)
	is.Equal(scannedVast, wantVast) // VAST from the scan decoder
	decodedVast, err := DecodeVast([]byte(spacedVast))
	is.NoErr(err)
	is.Equal(decodedVast, wantVast) // VAST from the token decoder

	scannedVmap, err := DecodeVmapScan([]byte(spacedVmap))
	is.NoErr(err)
	decodedVmap, err := DecodeVmap([]byte(spacedVmap))
	is.NoErr(err)
	is.Equal(scannedVmap, decodedVmap) // VMAP from both decoders
	is.Equal(len(scannedVmap.AdBreaks), 1)
	adBreak := scannedVmap.AdBreaks[0]
	is.Equal(adBreak.TrackingEvents, []TrackingEvent{{Event: "breakStart", Text: "https://example.com/break"}})
	is.Equal(*adBreak.AdSource.VASTData.VAST, wantVast) // VAST in the VMAP
}
