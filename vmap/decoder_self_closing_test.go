package vmap

import (
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/matryer/is"
)

// selfClosingTag matches a self-closing tag: its name and its attributes.
var selfClosingTag = regexp.MustCompile(`<([\w:]+)((?:\s+[\w:]+="[^"]*")*)\s*/>`)

// withEndTags writes every self-closing tag of doc as a start tag and an end
// tag, which is the same element.
func withEndTags(doc string) string {
	return selfClosingTag.ReplaceAllString(doc, `<$1$2></$1>`)
}

var vastDecoders = []struct {
	name   string
	decode func([]byte) (VAST, error)
}{
	{"DecodeVast", DecodeVast},
	{"DecodeVastScan", DecodeVastScan},
}

var vmapDecoders = []struct {
	name   string
	decode func([]byte) (VMAP, error)
}{
	{"DecodeVmap", DecodeVmap},
	{"DecodeVmapScan", DecodeVmapScan},
}

// Where an element follows the self-closing one, it must not become its
// content.
var selfClosingVasts = []struct {
	name, doc string
	want      VAST
}{
	{
		"VAST",
		`<VAST version="4.1"/>`,
		VAST{Version: "4.1"},
	},
	{
		"VAST with a space",
		`<VAST version="4.1" />`,
		VAST{Version: "4.1"},
	},
	{
		"VAST before another element",
		`<VAST version="4.1"/><Ad id="1"><InLine><AdTitle>t</AdTitle></InLine></Ad>`,
		VAST{Version: "4.1"},
	},
	{
		"VAST before another VAST",
		`<VAST version="4.1"/><VAST version="3.0"><Ad id="2"/></VAST>`,
		VAST{Version: "3.0", Ad: []Ad{{Id: "2"}}},
	},
	{
		"white space before the slash",
		"<VAST\n/><VAST version=\"4.0\"\r\n><Ad id=\"1\"\n/><Ad id=\"2\"\t/><Ad id=\"3\"\r\n\t/></VAST>",
		VAST{Version: "4.0", Ad: []Ad{{Id: "1"}, {Id: "2"}, {Id: "3"}}},
	},
	{
		"Ad",
		`<VAST version="4.0"><Ad id="1" sequence="2"/><Ad id="2"><InLine><AdTitle>t</AdTitle></InLine></Ad></VAST>`,
		VAST{Version: "4.0", Ad: []Ad{
			{Id: "1", Sequence: 2},
			{Id: "2", InLine: &InLine{AdTitle: "t"}},
		}},
	},
	{
		"InLine",
		`<VAST><Ad id="1"><InLine/></Ad><Ad id="2"><InLine><AdTitle>t</AdTitle></InLine></Ad></VAST>`,
		VAST{Ad: []Ad{
			{Id: "1", InLine: &InLine{}},
			{Id: "2", InLine: &InLine{AdTitle: "t"}},
		}},
	},
	{
		"Creative",
		`<VAST><Ad id="1"><InLine><Creatives><Creative id="1" adId="a"/><Creative id="2">` +
			`<UniversalAdId idRegistry="r">u</UniversalAdId></Creative></Creatives></InLine></Ad></VAST>`,
		VAST{Ad: []Ad{{Id: "1", InLine: &InLine{Creatives: []Creative{
			{Id: "1", AdId: "a"},
			{Id: "2", UniversalAdId: &UniversalAdId{IdRegistry: "r", Id: "u"}},
		}}}}},
	},
	{
		"Extension",
		`<VAST><Ad id="1"><InLine><Extensions><Extension type="a"/><Extension type="b"><CreativeParameters>` +
			`<CreativeParameter creativeId="1" name="n" type="t">v</CreativeParameter></CreativeParameters>` +
			`</Extension></Extensions></InLine></Ad></VAST>`,
		VAST{Ad: []Ad{{Id: "1", InLine: &InLine{Extensions: []Extension{
			{ExtensionType: "a"},
			{ExtensionType: "b", CreativeParameters: []CreativeParameter{
				{CreativeId: "1", Name: "n", CreativeParameterType: "t", Value: "v"},
			}},
		}}}}},
	},
	{
		"last in its parent",
		`<VAST><Ad id="1"><InLine><Creatives><Creative id="1"/></Creatives><Extensions><Extension type="a"/>` +
			`</Extensions><AdTitle>t</AdTitle></InLine></Ad><Ad id="2"/></VAST>`,
		VAST{Ad: []Ad{
			{Id: "1", InLine: &InLine{
				AdTitle:    "t",
				Creatives:  []Creative{{Id: "1"}},
				Extensions: []Extension{{ExtensionType: "a"}},
			}},
			{Id: "2"},
		}},
	},
	{
		"elements with text",
		`<VAST><Ad id="1"><InLine><AdSystem/><AdTitle/><Impression id="1"/><Impression id="2">u</Impression>` +
			`<Creatives><Creative id="1"><UniversalAdId idRegistry="r"/><Linear><TrackingEvents>` +
			`<Tracking event="start"/><Tracking event="end">e</Tracking></TrackingEvents><VideoClicks>` +
			`<ClickThrough id="c"/><ClickTracking id="k"/><ClickTracking id="l">m</ClickTracking></VideoClicks>` +
			`<MediaFiles><MediaFile bitrate="1" type="video/mp4"/><MediaFile bitrate="2">f</MediaFile>` +
			`</MediaFiles></Linear></Creative></Creatives><Extensions><Extension type="b"><CreativeParameters>` +
			`<CreativeParameter creativeId="1" name="n" type="t"/><CreativeParameter creativeId="2">v` +
			`</CreativeParameter></CreativeParameters></Extension></Extensions></InLine></Ad></VAST>`,
		VAST{Ad: []Ad{{Id: "1", InLine: &InLine{
			Impression: []Impression{{Id: "1"}, {Id: "2", Text: "u"}},
			Creatives: []Creative{{
				Id:            "1",
				UniversalAdId: &UniversalAdId{IdRegistry: "r"},
				Linear: &Linear{
					TrackingEvents: []TrackingEvent{{Event: "start"}, {Event: "end", Text: "e"}},
					ClickThrough:   &ClickThrough{Id: "c"},
					ClickTracking:  []ClickTracking{{Id: "k"}, {Id: "l", Text: "m"}},
					MediaFiles:     []MediaFile{{Bitrate: 1, MediaType: "video/mp4"}, {Bitrate: 2, Text: "f"}},
				},
			}},
			Extensions: []Extension{{ExtensionType: "b", CreativeParameters: []CreativeParameter{
				{CreativeId: "1", Name: "n", CreativeParameterType: "t"},
				{CreativeId: "2", Value: "v"},
			}}},
		}}}},
	},
}

func TestDecodeSelfClosingVastElements(t *testing.T) {
	for _, c := range selfClosingVasts {
		for _, d := range vastDecoders {
			t.Run(c.name+"/"+d.name, func(t *testing.T) {
				is := is.New(t)
				vast, err := d.decode([]byte(c.doc))
				is.NoErr(err)
				is.Equal(vast, c.want)

				// The same elements with end tags give the same result.
				is.True(!strings.Contains(withEndTags(c.doc), "/>"))
				vast, err = d.decode([]byte(withEndTags(c.doc)))
				is.NoErr(err)
				is.Equal(vast, c.want)
			})
		}
	}
}

func TestDecodeSelfClosingVmapElements(t *testing.T) {
	const doc = `<vmap:VMAP xmlns:vmap="http://www.iab.net/videosuite/vmap" version="1.0">` +
		`<vmap:AdBreak breakId="1" breakType="linear" timeOffset="start"/>` +
		`<vmap:AdBreak breakId="2" breakType="linear" timeOffset="end"><vmap:AdSource><vmap:VASTAdData>` +
		`<VAST version="4.1"/></vmap:VASTAdData></vmap:AdSource><vmap:TrackingEvents>` +
		`<vmap:Tracking event="breakStart"/><vmap:Tracking event="breakEnd">u</vmap:Tracking>` +
		`</vmap:TrackingEvents></vmap:AdBreak>` +
		`<vmap:AdBreak breakId="3" breakType="display" timeOffset="start"/></vmap:VMAP>`

	for _, d := range vmapDecoders {
		t.Run(d.name, func(t *testing.T) {
			is := is.New(t)
			for _, spelling := range []string{doc, withEndTags(doc)} {
				vmap, err := d.decode([]byte(spelling))
				is.NoErr(err)
				is.Equal(vmap.Version, "1.0")
				is.Equal(len(vmap.AdBreaks), 3)

				first := vmap.AdBreaks[0]
				is.Equal(first.Id, "1")
				is.Equal(first.BreakType, "linear")
				is.Equal(first.TimeOffset.Position, OffsetStart)
				is.Equal(first.AdSource, &AdSource{VASTData: &VASTData{}}) // no VAST
				is.Equal(len(first.TrackingEvents), 0)

				second := vmap.AdBreaks[1]
				is.Equal(second.Id, "2")
				is.Equal(second.TimeOffset.Position, OffsetEnd)
				is.Equal(second.AdSource.VASTData.VAST, &VAST{Version: "4.1"})
				is.Equal(second.TrackingEvents, []TrackingEvent{{Event: "breakStart"}, {Event: "breakEnd", Text: "u"}})

				third := vmap.AdBreaks[2]
				is.Equal(third.Id, "3")
				is.Equal(third.BreakType, "display")
				is.Equal(len(third.TrackingEvents), 0)
			}
			is.True(!strings.Contains(withEndTags(doc), "/>"))
		})
	}
}

// A document that is cut off outside its elements is an error for DecodeVast
// and DecodeVmap, whichever way the elements before that are written. The scan
// decoders return what they read.
func TestDecodeCutOffDocuments(t *testing.T) {
	spellings := func(doc string) map[string]string {
		return map[string]string{"self-closing": doc, "end tags": withEndTags(doc)}
	}

	for _, c := range []struct{ name, doc string }{
		{"Ad", `<VAST version="4.0"><Ad id="1"/></VAST>`},
		{"InLine", `<VAST version="4.0"><Ad id="1"><InLine/></Ad></VAST>`},
		{"VAST", `<VAST version="4.0"/>`},
	} {
		for spelling, doc := range spellings(c.doc) {
			t.Run(c.name+"/"+spelling, func(t *testing.T) {
				is := is.New(t)
				want, err := DecodeVast([]byte(doc))
				is.NoErr(err)

				vast, err := DecodeVast([]byte(doc + `<!-- cut`))
				is.True(errors.Is(err, io.ErrUnexpectedEOF))
				is.Equal(vast, want)

				vast, err = DecodeVastScan([]byte(doc + `<!-- cut`))
				is.NoErr(err)
				is.Equal(vast, want)
			})
		}
	}

	const doc = `<vmap:VMAP xmlns:vmap="http://www.iab.net/videosuite/vmap" version="1.0">` +
		`<vmap:AdBreak breakId="1" breakType="linear" timeOffset="start"/></vmap:VMA`
	for spelling, doc := range spellings(doc) {
		for _, d := range vmapDecoders {
			t.Run("AdBreak/"+spelling+"/"+d.name, func(t *testing.T) {
				is := is.New(t)
				vmap, err := d.decode([]byte(doc))
				if d.name == "DecodeVmap" {
					is.True(errors.Is(err, io.ErrUnexpectedEOF))
				} else {
					is.NoErr(err)
				}
				is.Equal(vmap.Version, "1.0")
				is.Equal(len(vmap.AdBreaks), 1)
				is.Equal(vmap.AdBreaks[0].Id, "1")
			})
		}
	}
}
