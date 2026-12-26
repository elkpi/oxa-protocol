package ir_test

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestJSONStringToken(t *testing.T) {
	const Q, B = "\"", "\\"
	cases := []struct {
		name  string
		raw   string
		pos   int
		end   int
		plain bool
		ok    bool
	}{
		{"empty plain", Q + Q, 0, len(Q + Q), true, true},
		{"short plain", Q + "id" + Q, 0, len(Q + "id" + Q), true, true},
		{"long plain", Q + "The quick brown fox jumps over the lazy dog!" + Q, 0, len(Q + "The quick brown fox jumps over the lazy dog!" + Q), true, true},
		{"plain at offset", "xx" + Q + "abc" + Q, 2, len("xx" + Q + "abc" + Q), true, true},
		{"escaped quote", Q + "a" + B + Q + "b" + Q, 0, len(Q + "a" + B + Q + "b" + Q), false, true},
		{"escaped backslash", Q + "a" + B + B + Q, 0, len(Q + "a" + B + B + Q), false, true},
		{"unicode escape", Q + B + "u00e9" + Q, 0, len(Q + B + "u00e9" + Q), false, true},
		{"control byte", Q + "a\x01b" + Q, 0, len(Q + "a\x01b" + Q), false, true},
		{"non-ascii", Q + "é" + Q, 0, len(Q + "é" + Q), false, true},
		{"emoji", Q + "😀" + Q, 0, len(Q + "😀" + Q), false, true},
		{"plain then escape at word boundary", Q + "0123456" + B + "n" + Q, 0, len(Q + "0123456" + B + "n" + Q), false, true},
		{"plain then escape inside word", Q + "012" + B + "n" + Q, 0, len(Q + "012" + B + "n" + Q), false, true},
		{"unterminated", Q + "abc", 0, 0, false, false},
		{"lone quote", Q, 0, 0, false, false},
		{"trailing backslash", Q + "abc" + B, 0, 0, false, false},
		{"not quote", "abc", 0, 0, false, false},
		{"past end", Q + Q, 2, 0, false, false},
		{"negative", Q + Q, -1, 0, false, false},
		{"empty input", "", 0, 0, false, false},
	}
	for _, tc := range cases {
		end, plain, ok := ir.JSONStringToken([]byte(tc.raw), tc.pos)
		if end != tc.end || plain != tc.plain || ok != tc.ok {
			t.Errorf("%s: JSONStringToken(%q, %d) = (%d, %v, %v), want (%d, %v, %v)",
				tc.name, tc.raw, tc.pos, end, plain, ok, tc.end, tc.plain, tc.ok)
		}
		// The token scan must agree with the plain end scanner on the end and ok.
		refEnd, refOK := ir.JSONStringEnd([]byte(tc.raw), tc.pos)
		if tc.ok != refOK || (tc.ok && tc.end != refEnd) {
			t.Errorf("%s: JSONStringToken disagrees with JSONStringEnd: (%d,%v) vs (%d,%v)", tc.name, end, ok, refEnd, refOK)
		}
	}
}

func FuzzJSONStringToken(f *testing.F) {
	for _, seed := range []string{`""`, `"a"`, `"abc"`, `"a\"b"`, `"é"`, `"a\x01b"`, `"abcdefgh"`, `"abcdefg"`, `"abcdefghi"`} {
		f.Add([]byte(seed), int32(0))
	}
	f.Fuzz(func(t *testing.T, data []byte, pos int32) {
		if pos < 0 || int(pos) > len(data) || int(pos) > 1<<30 {
			return
		}
		end, plain, ok := ir.JSONStringToken(data, int(pos))
		refEnd, refOK := ir.JSONStringEnd(data, int(pos))
		if ok != refOK || (ok && end != refEnd) {
			t.Fatalf("JSONStringToken(%q, %d) = (%d,%v) vs JSONStringEnd (%d,%v)", data, pos, end, ok, refEnd, refOK)
		}
		if !ok {
			return
		}
		body := data[int(pos)+1 : end-1]
		wantPlain := true
		for _, b := range body {
			if b < 0x20 || b >= 0x80 || b == '\\' {
				wantPlain = false
				break
			}
		}
		if plain != wantPlain {
			t.Fatalf("JSONStringToken(%q, %d) plain=%v, want %v", data, pos, plain, wantPlain)
		}
		if plain {
			if got, ok := ir.JSONStringValue(data[int(pos):end]); !ok || got != string(body) {
				t.Fatalf("plain token %q JSONStringValue = (%q, %v), want %q", data[int(pos):end], got, ok, body)
			}
		}
	})
}
