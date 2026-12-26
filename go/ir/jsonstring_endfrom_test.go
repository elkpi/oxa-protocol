package ir_test

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func refStringEndFrom(raw []byte, index int) (int, bool) {
	for i := index; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
		case '"':
			return i + 1, true
		}
	}
	return 0, false
}

func TestJSONStringEndFrom(t *testing.T) {
	const Q, B = "\"", "\\"
	cases := []struct {
		raw         string
		index, want int
		ok          bool
	}{
		{Q + Q, 1, 2, true},
		{Q + "abcdef" + Q, 1, 8, true},
		{Q + "abcdefghijklmnop" + Q, 1, 18, true},
		{Q + "abcdefghijklmnop" + Q, 7, 18, true},
		{Q + "abc" + B + Q + "def" + Q, 2, 10, true},
		{Q + "abc" + B + Q + "def" + Q, 4, 10, true}, // resume at the backslash
		// Resuming at the escaped quote itself cannot know about the backslash
		// before it, so that quote is taken as the closing one.
		{Q + "abc" + B + Q + "def" + Q, 5, 6, true},
		{Q + "abc" + B + B + Q, 4, 7, true}, // resume at the escaped backslash pair
		{Q + "abc", 1, 0, false},
		{Q + "abc" + B, 1, 0, false},
		{"", 0, 0, false},
		{Q + Q, 5, 0, false},
		{Q + Q, -1, 0, false},
		{Q + "abcdefgh" + Q, -1, 0, false},
	}
	for _, tc := range cases {
		got, ok := ir.JSONStringEndFrom([]byte(tc.raw), tc.index)
		if got != tc.want || ok != tc.ok {
			t.Errorf("JSONStringEndFrom(%q, %d) = (%d, %v), want (%d, %v)", tc.raw, tc.index, got, ok, tc.want, tc.ok)
		}
	}
}

func FuzzJSONStringEndFrom(f *testing.F) {
	for _, seed := range []string{`"abc"`, `"a\"b"`, `"a\\"`, `"abcdefghijklmnop"`, `"`} {
		f.Add([]byte(seed), int32(0))
	}
	f.Fuzz(func(t *testing.T, raw []byte, index int32) {
		got, ok := ir.JSONStringEndFrom(raw, int(index))
		if index < 0 || int(index) >= len(raw) {
			if got != 0 || ok {
				t.Fatalf("out of bounds index %d: got (%d, %v)", index, got, ok)
			}
			return
		}
		want, wantOK := refStringEndFrom(raw, int(index))
		if got != want || ok != wantOK {
			t.Fatalf("JSONStringEndFrom(%q, %d) = (%d, %v), want (%d, %v)", raw, index, got, ok, want, wantOK)
		}
	})
}
