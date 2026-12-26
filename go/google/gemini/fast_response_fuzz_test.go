package gemini

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// FuzzDecodeSimpleGeminiResponse pins the Gemini fast response cursor to
// encoding/json in the same way FuzzDecodeSimpleTextChunkRaw does.
func FuzzDecodeSimpleGeminiResponse(f *testing.F) {
	for _, seed := range []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`,
		`{"candidates":[{"index":-5,"content":{"parts":[]}}]}`,
		`{"responseId":"r","responseId":"r2","candidates":[]}`,
		`{"responseId":"r","r\u0065sponseId":"r2","candidates":[]}`,
		`{"candidates":[{"index":0,"index":1}]}`,
		`{"candidates":[{"content":{"role":"model","role":"user"}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"a","text":"b"}]}}]}`,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"\ud800"}]}}]}`,
		`{"candidates":[{"index":9223372036854775807}]}`,
		`{"candidates":[{"index":9223372036854775808}]}`,
		`{"candidates":[{"index":-9223372036854775808}]}`,
		`{"candidates":[,]}`,
		`{"candidates":[]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, ok, err := decodeSimpleGeminiResponse(raw)
		if err != nil {
			if !strings.Contains(err.Error(), "duplicate object key") {
				t.Fatalf("unexpected error kind for %q: %v", raw, err)
			}
			// Gemini (both main and this branch) checks repeated keys before
			// syntax validity, so main's RejectDuplicateObjectKeys must
			// report the very same key on the same document.
			ref := ir.RejectDuplicateObjectKeys(raw)
			if ref == nil || ref.Error() != err.Error() {
				t.Fatalf("duplicate error %v on %q, but main's first check reports %v", err, raw, ref)
			}
			return
		}
		if !ok {
			return
		}
		var want Response
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatalf("accepted %q, which encoding/json rejects: %v", raw, err)
		}
		if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
			t.Fatalf("accepted %q, which has duplicate object keys: %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fast response != encoding/json for %s:\n got  %#v\n want %#v", raw, got, want)
		}
	})
}
