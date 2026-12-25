package ir_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestJSONStringValue(t *testing.T) {
	for _, tc := range []struct {
		token string
		want  string
	}{
		{`""`, ""},
		{`"abc"`, "abc"},
		{`"a\nb"`, "a\nb"},
		{`"a\\b\/"`, "a\\b/"},
		{`"a\tb\rc\bd\fe"`, "a\tb\rc\bd\fe"},
		{`"é"`, "é"},
		{`"\u00e9"`, "é"},
		{`"\ud83d\ude00"`, "😀"},
		{`"\ud83d"`, "\uFFFD"},
		{`"\ude00\ud83d"`, "\uFFFD\uFFFD"},
		{`"\ud83dx"`, "\uFFFDx"},
		{`"\ud83dA"`, "\uFFFDA"},
		{`"\u0000"`, "\x00"},
		{"\"\xff\"", "\uFFFD"},
	} {
		got, ok := ir.JSONStringValue([]byte(tc.token))
		if !ok || got != tc.want {
			t.Errorf("JSONStringValue(%q) = (%q, %v), want (%q, true)", tc.token, got, ok, tc.want)
		}
	}
	for _, token := range []string{
		``, `"a`, `"a\"`, `"a"b"`, `a"`, `"a\u12"`, `"a\u12g4"`, `"a\x41"`, `"a\'"`, `"a\ "`,
		"\"a\x01b\"", "\"a\nb\"", "\"a\tb\"", "1", "true", "null", `"a" `,
	} {
		if got, ok := ir.JSONStringValue([]byte(token)); ok {
			t.Errorf("JSONStringValue(%q) = (%q, true), want rejection", token, got)
		}
	}
}

func TestJSONStringValueBoundaryPositions(t *testing.T) {
	for pad := 0; pad < 24; pad++ {
		prefix := strings.Repeat("a", pad)
		for _, tc := range []struct{ suffix, want string }{
			{`\n`, "\n"},
			{`\"`, `"`},
			{`\\`, `\`},
			{`\u00e9`, "é"},
			{"é", "é"},
			{"😀", "😀"},
		} {
			token := `"` + prefix + tc.suffix + `x"`
			if got, ok := ir.JSONStringValue([]byte(token)); !ok || got != prefix+tc.want+"x" {
				t.Errorf("JSONStringValue(%q) = (%q, %v), want (%q, true)", token, got, ok, prefix+tc.want+"x")
			}
		}
		for _, suffix := range []string{`\q`, "\x01"} {
			token := `"` + prefix + suffix + `"`
			if got, ok := ir.JSONStringValue([]byte(token)); ok {
				t.Errorf("JSONStringValue(%q) = (%q, true), want rejection", token, got)
			}
		}
	}
}

// FuzzJSONStringValue 把手写解码器钉在 encoding/json 的结果上：凡是
// json.Unmarshal 能解码的字符串，这里必须给出同一个值；其余一律拒绝。
func FuzzJSONStringValue(f *testing.F) {
	for _, seed := range []string{
		`""`, `"abc"`, "\"a\nb\"", `"é"`, `"\u00e9"`, `"\ud83d\ude00"`, `"\ud800"`, `"\/"`, `"\u0000"`,
		"\"\xff\"", "\"a\xe2\x82\"", "\"a\x01b\"", `"\u12"`, `"a\"`, `"\ud83d\ud83d\ude00"`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, token []byte) {
		if len(token) > 0 && (isJSONSpace(token[0]) || isJSONSpace(token[len(token)-1])) {
			return // 调用方只传入首尾恰好是引号的词法单元。
		}
		var want string
		err := json.Unmarshal(token, &want)
		got, ok := ir.JSONStringValue(token)
		if err != nil {
			if ok {
				t.Fatalf("accepted %q that encoding/json rejects: %v", token, err)
			}
			return
		}
		if !ok || got != want {
			t.Fatalf("JSONStringValue(%q) = (%q, %v), want %q", token, got, ok, want)
		}
		if strings.ContainsRune(want, 0xFFFD) != strings.ContainsRune(got, 0xFFFD) {
			t.Fatalf("replacement characters differ for %q", token)
		}
	})
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func BenchmarkJSONStringValue(b *testing.B) {
	for _, tc := range []struct{ name, token string }{
		{"ascii", `"0123456789abcdef0123456789abcdef"`},
		{"utf8", `"你好世界你好世界你好世界ab"`},
		{"escaped", `"a\nb\tc\"d\\ea\nb\tc\"d\\ea\nb\t"`},
		{"unicode_escape", `"\u4f60\u597d\u4e16\u754c\u4e16ab"`},
	} {
		token := []byte(tc.token)
		b.Run(tc.name+"/encoding_json", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				var s string
				if err := json.Unmarshal(token, &s); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/ir", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if s, ok := ir.JSONStringValue(token); !ok {
					b.Fatal("rejected")
				} else {
					_ = s
				}
			}
		})
	}
}
