package responses

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// FuzzDecodeSimpleTextStreamEventRaw pins the Responses fast stream cursor to
// encoding/json in the same way FuzzDecodeSimpleTextChunkRaw does.
func FuzzDecodeSimpleTextStreamEventRaw(f *testing.F) {
	for _, seed := range []string{
		`{"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":0,"delta":"hi","sequence_number":1}`,
		`{"type":"response.output_text.done","item_id":"m","output_index":0,"content_index":0,"text":"done"}`,
		`{"type":"response.output_text.delta","delta":"a","type":"response.output_text.delta"}`,
		`{"type":"response.output_text.delta","delta":"a","delt\u0061":"b"}`,
		`{"type":"response.output_text.done","text":"\u0000\uFFFD\ud800\udc00"}`,
		`{"type":"response.output_text.done","text":"a","delta":"b"}`,
		`{"type":"response.output_text.delta","text":"a"}`,
		`{"type":"response.output_text.done","delta":"a"}`,
		`{"type":"response.output_text.done"}`,
		`{"type":"response.output_text.delta"}`,
		`{"type":"response.output_text.delta","output_index":9223372036854775807}`,
		`{"type":"response.output_text.delta","output_index":-9223372036854775808}`,
		`{"type":"response.output_text.delta","sequence_number":1e2}`,
		`{"type":"response.output_text.delta","delta":"\xff\xfe"}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, ok, err := decodeSimpleTextStreamEventRaw(raw)
		if err != nil {
			if !strings.Contains(err.Error(), "duplicate object key") {
				t.Fatalf("unexpected error kind for %q: %v", raw, err)
			}
			if !json.Valid(raw) {
				t.Fatalf("reported duplicate key for invalid JSON %q; main reports malformed JSON here", raw)
			}
			return
		}
		if !ok {
			return
		}
		var want StreamEvent
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatalf("accepted %q, which encoding/json rejects: %v", raw, err)
		}
		if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
			t.Fatalf("accepted %q, which has duplicate object keys: %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fast event != encoding/json for %s:\n got  %#v\n want %#v", raw, got, want)
		}
	})
}
