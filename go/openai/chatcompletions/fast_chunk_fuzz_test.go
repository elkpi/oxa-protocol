package chatcompletions

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// FuzzDecodeSimpleTextChunkRaw pins the Chat fast chunk cursor to encoding/json:
// whenever it claims a chunk, that chunk must be exactly what encoding/json
// decodes; whenever it returns a duplicate-key error, the document must be
// valid JSON whose repeated member caused it.
func FuzzDecodeSimpleTextChunkRaw(f *testing.F) {
	for _, seed := range []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":-5,"model":"m","choices":[{"index":1,"delta":{"content":"hi","reasoning_content":null},"finish_reason":"stop"}]}`,
		`{"id":"a\u0062","model":"\u00e9😀","created":9223372036854775807,"choices":[{"delta":{"content":"\ud83d"},"index":0}]}`,
		`{"id":"a","id":"b"}`,
		`{"id":"a","i\u0064":"b"}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a","cont\u0065nt":"b"},"finish_reason":null}]}`,
		`{"created":-0,"id":"x","model":"\xff","choices":[{"index":0,"delta":{"content":"\n\"\\\/"}}]}`,
		`{"id":"c","choices":[{}]}`,
		`{"id":"c","choices":[{"index":-9223372036854775808}]}`,
		`{"id":"c","choices":[{"index":9223372036854775808}]}`,
		`{"id":"c","choices":[{"index":-9223372036854775809}]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, ok, err := decodeSimpleTextChunkRaw(raw)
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
			return // fell back to the general path
		}
		var want Chunk
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatalf("accepted %q, which encoding/json rejects: %v", raw, err)
		}
		if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
			t.Fatalf("accepted %q, which has duplicate object keys: %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fast chunk != encoding/json for %s:\n got  %#v\n want %#v", raw, got, want)
		}
	})
}
