package chatcompletions

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestAppendJSONQuotedMatchesMarshal(t *testing.T) {
	for _, s := range []string{
		"", "abc", "a\"b", `a\b`, "a\nb\tc\r", "\x00\x01\x1f", "é😀", "a<b>c&d",
		"</script>", "\u2028\u2029", "\xff\xfe", "plain-0123456789", `{"i":0,"text":"abcde"}`,
	} {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := appendJSONQuoted(nil, s); !bytes.Equal(got, want) {
			t.Errorf("appendJSONQuoted(%q) = %q, json.Marshal = %q", s, got, want)
		}
	}
}

func FuzzAppendJSONQuotedMatchesMarshal(f *testing.F) {
	for _, s := range []string{"", "abc", "a\"b", `a\b`, "a\nb", "é", "<>&", "\u2028"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := appendJSONQuoted(nil, s); !bytes.Equal(got, want) {
			t.Fatalf("appendJSONQuoted(%q) = %q, json.Marshal = %q", s, got, want)
		}
	})
}
