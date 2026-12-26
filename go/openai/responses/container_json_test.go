package responses

import (
	"bytes"
	"encoding/json"
	"testing"
)

// TestAppendJSONSafeStringMatchesMarshal pins the hand-rolled fast path for
// JSON strings to encoding/json's exact output, including its HTML escaping.
func TestAppendJSONSafeStringMatchesMarshal(t *testing.T) {
	for _, s := range []string{
		"", "abc", "a\"b", "a\\b", "a\nb\tc\r", "\x00\x1f", "é😀", "a<b>c&d",
		"</script>", "\u2028\u2029", "\xff\xfe", "plain-ascii-0123456789",
	} {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := appendJSONSafeString(nil, s); !bytes.Equal(got, want) {
			t.Errorf("appendJSONSafeString(%q) = %q, json.Marshal = %q", s, got, want)
		}
	}
}

func FuzzAppendJSONSafeString(f *testing.F) {
	for _, s := range []string{"", "abc", "a\"b", "a\\b", "a\nb", "é", "<>&", "\u2028"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := appendJSONSafeString(nil, s); !bytes.Equal(got, want) {
			t.Fatalf("appendJSONSafeString(%q) = %q, json.Marshal = %q", s, got, want)
		}
	})
}

func TestAppendContainerJSONMatchesMarshal(t *testing.T) {
	for _, def := range []ToolDef{
		{Type: "mcp"},
		{Type: "mcp", Name: "n"},
		{Type: "mcp", Name: "n", Description: "d", Tools: []json.RawMessage{json.RawMessage(`{"type":"function"}`), json.RawMessage(`{"a":1}`)}},
		{Type: "a<b>&\"c\\", Name: "é\n", Description: "x"},
		{Type: "mcp", Tools: []json.RawMessage{json.RawMessage(`{}`)}},
	} {
		want, err := json.Marshal(def)
		if err != nil {
			t.Fatal(err)
		}
		if got := appendContainerJSON(def); !bytes.Equal(got, want) {
			t.Errorf("appendContainerJSON(%#v) = %s, json.Marshal = %s", def, got, want)
		}
	}
}
