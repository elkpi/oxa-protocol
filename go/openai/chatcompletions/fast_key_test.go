package chatcompletions

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestChatFastCursorKeyValueMatchesStringValue pins keyValue to stringValue:
// every string token decodes to the same Go string and leaves the cursor at
// the same position, whichever of the two reads it.
func TestChatFastCursorKeyValueMatchesStringValue(t *testing.T) {
	tokens := []string{`"id"`, `"object"`, `"model"`, `"created"`, `"choices"`, `"index"`, `"delta"`, `"role"`, `"content"`, `"reasoning_content"`, `"finish_reason"`, `""`, `"i"`, `"idd"`, `"idx"`, `"ID"`, `"Id"`, `"ide"`, `"models"`, `"choice"`, `"unknown"`, `"a\u0062"`, `"é"`, `"\ud83d\ude00"`, `"id\n"`, `"id\""`}
	for _, token := range tokens {
		for _, pad := range []string{"", " ", "\t\n"} {
			raw := []byte(pad + token + pad + `,`)
			want, wantOK := (&chatFastCursor{raw: raw}).stringValue()
			wantEnd := (&chatFastCursor{raw: raw})
			wantEnd.pos = 0
			_, _ = wantEnd.stringValue()
			c := chatFastCursor{raw: raw}
			got, ok := c.keyValue()
			if ok != wantOK || got != want || c.pos != wantEnd.pos {
				t.Errorf("keyValue(%q) = (%q, %v, pos %d), stringValue = (%q, %v, pos %d)", raw, got, ok, c.pos, want, wantOK, wantEnd.pos)
			}
			if !ok {
				continue
			}
			// A token is accepted only when the text after it is a separator.
			if next := c.raw[c.pos]; next != ',' && next != ' ' && next != '\t' && next != '\n' {
				t.Errorf("keyValue(%q) stopped before %q", raw, next)
			}
		}
	}
	for _, raw := range []string{`x`, ``, `"id`, `1`, `"id"`, `"a\x01b"`, `"a\qb"`, ` null`} {
		c := chatFastCursor{raw: []byte(raw)}
		_, ok := c.keyValue()
		ref := chatFastCursor{raw: []byte(raw)}
		_, refOK := ref.stringValue()
		if ok != refOK || c.pos != ref.pos {
			t.Errorf("keyValue(%q) = ok=%v pos=%d, want stringValue's ok=%v pos=%d", raw, ok, c.pos, refOK, ref.pos)
		}
	}
}

// TestChatFastCursorKnownKeysAllocateNothing is the reason keyValue exists:
// every member name the fast cursor compares against must come back without
// allocating. A name that misses its length group would silently fall through
// to the allocating copy, so each name is asserted on its own.
func TestChatFastCursorKnownKeysAllocateNothing(t *testing.T) {
	for _, key := range []string{"id", "object", "model", "created", "choices", "index", "delta", "role", "content", "reasoning_content", "finish_reason"} {
		raw := []byte(`"` + key + `"`)
		allocs := testing.AllocsPerRun(200, func() {
			c := chatFastCursor{raw: raw}
			if got, ok := c.keyValue(); !ok || got != key {
				t.Fatalf("keyValue = (%q, %v)", got, ok)
			}
		})
		if allocs != 0 {
			t.Errorf("keyValue(%q) allocated %v times per run, want 0", key, allocs)
		}
	}
}

// TestDecodeSimpleTextChunkRawEscapedKeysEqualJSON checks that escaped and
// non-ASCII member names keep their decoded meaning on the fast path.
func TestDecodeSimpleTextChunkRawEscapedKeysEqualJSON(t *testing.T) {
	for _, raw := range []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"cont\u0065nt":"a\u0062"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"r\u006fle":"assistant","content":"é"},"finish_reason":"stop"}]}`,
	} {
		got, ok, err := decodeSimpleTextChunkRaw([]byte(raw))
		if err != nil || !ok {
			t.Fatalf("decodeSimpleTextChunkRaw(%s) = ok=%v err=%v", raw, ok, err)
		}
		var want Chunk
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	// "i\u0064" decodes to the member "id", so the object repeats that member.
	for _, raw := range []string{
		`{"id":"c","i\u0064":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a","cont\u0065nt":"b"},"finish_reason":null}]}`,
	} {
		if _, _, err := decodeSimpleTextChunkRaw([]byte(raw)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
			t.Fatalf("decodeSimpleTextChunkRaw(%s) error = %v, want duplicate object key", raw, err)
		}
	}
	// A key that merely decodes to text outside the known members falls back.
	if _, ok, err := decodeSimpleTextChunkRaw([]byte(`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"cont\u0065ntX":"b"},"finish_reason":null}]}`)); ok || err != nil {
		t.Fatalf("unknown escaped key: ok=%v err=%v, want fallback", ok, err)
	}
}
