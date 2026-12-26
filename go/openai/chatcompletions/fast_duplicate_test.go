package chatcompletions

import (
	"strings"
	"testing"
)

// TestFastPathDuplicateKeyErrorMatchesMain pins spec/02 §4 and main's
// precedence: a document with repeated member names is reported as a
// duplicate key only when its JSON is syntactically valid; a document that is
// both repeated and malformed is reported as malformed JSON by the general
// path, so the fast cursor must fall back instead of returning early.
func TestFastPathDuplicateKeyErrorMatchesMain(t *testing.T) {
	for _, raw := range []string{
		`{"id":"a","id":"b",}`,
		`{"id":"a","id":"b","x":"\q"}`,
		`{"id":"","id":`,
		`{"id":"a","id":"b"} trailing`,
	} {
		_, _, err := decodeSimpleTextChunkRaw([]byte(raw))
		if err != nil {
			t.Errorf("decodeSimpleTextChunkRaw(%s) = %v, want fallback (err nil)", raw, err)
		}
	}
	for _, raw := range []string{
		`{"id":"a","id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a","content":"b"},"finish_reason":null}]}`,
	} {
		d := NewStreamDecoder()
		_, err := d.FeedJSON([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "duplicate object key") {
			t.Errorf("StreamDecoder.FeedJSON(%s) error = %v, want duplicate object key", raw, err)
		}
	}
	// Public behaviour on a malformed document that also repeats a member.
	d := NewStreamDecoder()
	_, err := d.FeedJSON([]byte(`{"id":"a","id":"b",}`))
	if err == nil || strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("public FeedJSON on malformed+duplicate = %v, want malformed JSON", err)
	}
}
