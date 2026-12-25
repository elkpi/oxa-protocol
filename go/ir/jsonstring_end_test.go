package ir_test

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// TestJSONStringEnd pins JSONStringEnd to the grammar encoding/json's
// scanner follows for one string token: it ends at the first quote that no
// backslash escapes, any backslash skips the byte after it, and an
// unterminated token is reported as not found.
func TestJSONStringEnd(t *testing.T) {
	const Q, B = "\"", "\\"
	cases := []struct {
		name string
		raw  string
		want int
		ok   bool
	}{
		{"empty", Q + Q, 2, true},
		{"plain", Q + "abc" + Q + " x", 5, true},
		{"escaped quote is content", Q + "a" + B + Q + "b" + Q, 6, true},
		{"escaped backslash then close", Q + "a" + B + B + Q, 5, true},
		{"escaped backslash does not escape the next quote", Q + "a" + B + B + Q + "b" + Q, 5, true},
		{"two escaped backslashes", Q + B + B + Q, 4, true},
		{"unicode escape", Q + B + "u00e9" + Q, 8, true},
		{"control byte is ordinary", Q + "a" + "\x01" + "b" + Q, 5, true},
		{"multi-byte rune is ordinary", Q + "é" + Q, 4, true},
		{"four-byte rune is ordinary", Q + "😀" + Q, 6, true},
		{"longer than one word", Q + "The quick brown fox jumps over the lazy dog!" + Q, 46, true},
		{"closed right after a word boundary", Q + "01234567" + Q, 10, true},
		{"close lands on the second byte of a word", Q + "0123456" + Q + "x", 9, true},
		{"unterminated lone quote", Q, 0, false},
		{"unterminated no close", Q + "abc", 0, false},
		{"unterminated trailing backslash", Q + "abc" + B, 0, false},
		{"unterminated escaped quote at end", Q + "abc" + B + Q, 0, false},
		{"not a string", "abc" + Q, 0, false},
		{"empty input", "", 0, false},
	}
	for _, tc := range cases {
		for _, pad := range []string{"", " ", "x", ",\n"} {
			raw := []byte(tc.raw + pad)
			got, ok := ir.JSONStringEnd(raw, 0)
			if ok != tc.ok || got != tc.want {
				t.Errorf("%s: JSONStringEnd(%q) = (%d, %v), want (%d, %v)", tc.name, tc.raw+pad, got, ok, tc.want, tc.ok)
			}
		}
	}
}

// FuzzJSONStringEnd checks JSONStringEnd against a direct transcription of
// the byte loop the fast cursors used before.
func FuzzJSONStringEnd(f *testing.F) {
	for _, seed := range []string{`""`, `"a"`, `"a\"`, `"a\\"`, `"a\\"x`, `"\u0041"`, "\"\xff\"", `"`} {
		f.Add([]byte(seed), int32(0))
	}
	f.Fuzz(func(t *testing.T, data []byte, pos int32) {
		if pos < 0 || int(pos) > len(data) || int(pos) > 1<<30 {
			return
		}
		start := int(pos)
		want, wantOK := 0, false
		if start < len(data) && data[start] == '"' {
			for index := start + 1; index < len(data); index++ {
				switch data[index] {
				case '\\':
					index++
					if index >= len(data) {
						want, wantOK = 0, false
						start = len(data) + 1 // unterminated
						index = len(data)
					}
				case '"':
					want, wantOK = index+1, true
					index = len(data)
				}
			}
			if start == len(data)+1 {
				want, wantOK = 0, false
			}
		}
		got, ok := ir.JSONStringEnd(data, start)
		if ok != wantOK || got != want {
			t.Fatalf("JSONStringEnd(%q, %d) = (%d, %v), want (%d, %v)", data, pos, got, ok, want, wantOK)
		}
	})
}

func BenchmarkJSONStringEnd(b *testing.B) {
	for _, tc := range []struct{ name, raw string }{
		{"short", `"text"`},
		{"long", `"` + string(make([]byte, 0)) + "The quick brown fox jumps over the lazy dog. 0123456789 abcdefghijklmnopqrstuvwxyz ABCDEFGHIJKLMNOPQRSTUVWXYZ !" + `"`},
		{"escaped", `"` + `a\nb\tc\"d\\e f g h i j k l m n o p q r s t u v w x y z A B C D E F G H I J K L M N O P Q R S T U V W X Y Z 0 1 2 3 4 5 6 7 8 9 ` + `"`},
	} {
		data := []byte(tc.raw)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				end, ok := ir.JSONStringEnd(data, 0)
				if !ok || end != len(data) {
					b.Fatal("scan failed")
				}
			}
		})
	}
}

// TestJSONStringEndFindsHitAtEveryOffset places a quote and a backslash on
// every byte offset of strings up to several words long. A word-at-a-time
// scan can miss a byte at the top of a word, where its carry leaves the word.
func TestJSONStringEndFindsHitAtEveryOffset(t *testing.T) {
	const Q, B = "\"", "\\"
	for _, tc := range []struct {
		name string
		hit  string
		want func(offset, body int) (int, bool)
	}{
		{"quote", Q, func(offset, body int) (int, bool) { return offset + 2, true }},
		// A lone backslash escapes the byte after it. That is a plain byte
		// unless the backslash is last, in which case it escapes the closing
		// quote and nothing closes the token.
		{"backslash", B, func(offset, body int) (int, bool) {
			if offset == body-1 {
				return 0, false
			}
			return body + 2, true
		}},
	} {
		for body := 1; body <= 72; body++ {
			for offset := 1; offset < body; offset++ {
				text := make([]byte, body)
				for i := range text {
					text[i] = 'a'
				}
				text[offset] = tc.hit[0]
				raw := append([]byte("\""), text...)
				raw = append(raw, '"', 'x')
				want, ok := tc.want(offset, body)
				if got, gotOK := ir.JSONStringEnd(raw, 0); gotOK != ok || got != want {
					t.Fatalf("%s at offset %d of %d: JSONStringEnd = (%d, %v), want (%d, %v)", tc.name, offset, body, got, gotOK, want, ok)
				}
			}
		}
	}
}
