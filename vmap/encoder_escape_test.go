package vmap

import (
	"bytes"
	"encoding/xml"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// escapes are the characters that are replaced and what replaces them.
var escapes = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;",
	"\t", "&#x9;", "\n", "&#xA;", "\r", "&#xD;")

// checkEscaped escapes text into buffers with different room left and
// compares with escapes, and with encoding/xml if it keeps every character of
// the text.
func checkEscaped(t *testing.T, text string) {
	t.Helper()
	const prefix, guard = "prefix&", 0xA5
	want := prefix + escapes.Replace(text)

	for _, room := range []int{0, 1, 7, 8, 9, len(text), len(want) - len(prefix), len(want) + 20} {
		array := append([]byte(prefix), bytes.Repeat([]byte{guard}, room)...)
		got := appendEscaped(array[:len(prefix)], text)
		if string(got) != want {
			t.Errorf("escaped %q with room for %d = %q, want %q", text, room, got, want)
		}

		// A buffer with room for the result is not replaced by a larger one.
		if len(array) >= len(want) && &got[0] != &array[0] {
			t.Errorf("escaping %q with room for %d did not use the buffer", text, room)
		}

		// Only the result is written to an array of the caller: what comes
		// after it is left as it was.
		after := array[min(len(want), len(array)):]
		if !bytes.Equal(after, bytes.Repeat([]byte{guard}, len(after))) {
			t.Errorf("escaping %q with room for %d wrote past the end of the result", text, room)
		}
	}

	// encoding/xml also replaces a "'", which does not need it here.
	if fromXML, same := xmlEscaped(text); same && prefix+fromXML != want {
		t.Errorf("encoding/xml escapes %q as %q, want %q", text, fromXML, want[len(prefix):])
	}
}

// xmlEscaped returns text as encoding/xml escapes it, with each "'" kept, and
// whether it keeps every character. It does not for one XML does not allow.
func xmlEscaped(text string) (string, bool) {
	for _, r := range text {
		if r == utf8.RuneError || r == 0xFFFE || r == 0xFFFF || r < ' ' && !strings.ContainsRune("\t\n\r", r) {
			return "", false
		}
	}
	var buf bytes.Buffer
	if err := xml.EscapeText(&buf, []byte(text)); err != nil {
		return "", false
	}
	return strings.ReplaceAll(buf.String(), "&#39;", "'"), true
}

// TestEscapeEveryByteAtEveryPlace covers what matters for reading eight bytes
// at a time: each byte value at each place in a word, next to a character
// that is replaced and next to one that is not.
func TestEscapeEveryByteAtEveryPlace(t *testing.T) {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	for value := range 256 {
		for before := range 10 {
			for after := range 10 {
				for _, next := range []string{"", "&", "!", "\x7f", "\x80"} {
					checkEscaped(t, letters[:before]+string([]byte{byte(value)})+next+letters[:after])
				}
			}
		}
		if t.Failed() {
			t.Fatalf("stopped after the byte %#x", value)
		}
	}
}

func TestEscapeRandomText(t *testing.T) {
	parts := []string{"&", "<", ">", `"`, "'", "\t", "\n", "\r", " ", "!", "#", "%", "'", ";", "=", "?", "$",
		"a", "bcd", "https://example.com/", "&amp;", "ö", "€", "😀", "\x00", "\x01", "\x1f", "\x7f", "\xff"}
	rng := rand.New(rand.NewSource(5))
	for range 50_000 {
		var text strings.Builder
		for range rng.Intn(16) {
			text.WriteString(parts[rng.Intn(len(parts))])
		}
		if checkEscaped(t, text.String()); t.Failed() {
			t.Fatalf("stopped at the text %q", text.String())
		}
	}
}

func FuzzEscape(f *testing.F) {
	f.Add("https://example.com/t?a=1&b=2&c=<\"three\">\t\r\n")
	f.Add("åäö\x00\x1f\xff'")
	f.Fuzz(checkEscaped)
}

// TestEscapeDoesNotAllocate fails if a string is copied to be read.
func TestEscapeDoesNotAllocate(t *testing.T) {
	text := strings.Repeat("https://example.com/t?a=1&b=2", 10)
	buf := make([]byte, 0, 2*len(text))
	if n := testing.AllocsPerRun(100, func() { buf = appendEscaped(buf[:0], text) }); n != 0 {
		t.Errorf("escaping into a buffer with room for it made %v allocations", n)
	}
}
