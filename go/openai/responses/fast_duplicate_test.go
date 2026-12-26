package responses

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
		`{"type":"response.output_text.delta","type":"response.output_text.delta",}`,
		`{"type":"response.output_text.delta","type":"response.output_text.delta","x":"\q"}`,
		`{"type":"response.output_text.delta","type":`,
		`{"type":"response.output_text.delta","type":"response.output_text.delta"} trailing`,
	} {
		_, _, err := decodeSimpleTextStreamEventRaw([]byte(raw))
		if err != nil {
			t.Errorf("decodeSimpleTextStreamEventRaw(%s) = %v, want fallback (err nil)", raw, err)
		}
	}
	for _, raw := range []string{
		`{"type":"response.output_text.delta","type":"response.output_text.delta","delta":"a"}`,
		`{"type":"response.output_text.delta","delta":"a","delta":"b"}`,
	} {
		d := NewStreamDecoder()
		_, err := d.FeedJSON([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "duplicate object key") {
			t.Errorf("StreamDecoder.FeedJSON(%s) error = %v, want duplicate object key", raw, err)
		}
	}
	// Public behaviour on a malformed document that also repeats a member.
	d := NewStreamDecoder()
	_, err := d.FeedJSON([]byte(`{"type":"response.output_text.delta","type":"response.output_text.delta",}`))
	if err == nil || strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("public FeedJSON on malformed+duplicate = %v, want malformed JSON", err)
	}
}
