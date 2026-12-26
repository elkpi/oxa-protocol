package gemini

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// TestGeminiFastDuplicateMatchesMain pins main's error precedence for Gemini:
// RejectDuplicateObjectKeys runs first and reports the first repeated member
// name even when the document is also malformed, so the fast cursor's early
// duplicate-key error must agree with it.
func TestGeminiFastDuplicateMatchesMain(t *testing.T) {
	for _, raw := range []string{
		`{"responseId":"a","responseId":"b",}`,
		`{"responseId":"a","responseId":"b","x":"\q"}`,
		`{"responseId":"a","responseId":`,
		`{"candidates":[{"index":0,"index":1,}]}`,
		`{"responseId":"a","responseId":"b"} trailing`,
	} {
		ref := ir.RejectDuplicateObjectKeys([]byte(raw))
		_, _, err := decodeSimpleGeminiResponse([]byte(raw))
		if err != nil && (ref == nil || err.Error() != ref.Error()) {
			t.Errorf("decodeSimpleGeminiResponse(%s) error = %v, main's check gives %v", raw, err, ref)
		}
		d := NewStreamDecoder()
		_, serr := d.FeedJSON([]byte(raw))
		if (serr == nil) != (ref == nil) || (serr != nil && ref != nil && serr.Error() != ref.Error()) {
			t.Errorf("StreamDecoder.FeedJSON(%s) error = %v, main's RejectDuplicateObjectKeys gives %v", raw, serr, ref)
		}
	}
	// A valid document that repeats a member still names it.
	d := NewStreamDecoder()
	_, err := d.FeedJSON([]byte(`{"responseId":"a","responseId":"b","candidates":[]}`))
	if err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("valid duplicate FeedJSON error = %v, want duplicate object key", err)
	}
}
