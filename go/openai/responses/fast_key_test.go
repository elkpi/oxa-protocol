package responses

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestResponseFastCursorKeyValueMatchesStringValue pins keyValue to
// stringValue: every string token decodes to the same Go string and leaves
// the cursor at the same position, whichever of the two reads it.
func TestResponseFastCursorKeyValueMatchesStringValue(t *testing.T) {
	tokens := []string{`"type"`, `"item_id"`, `"output_index"`, `"content_index"`, `"delta"`, `"text"`, `"sequence_number"`, `""`, `"typ"`, `"typex"`, `"Type"`, `"texts"`, `"delta2"`, `"unknown"`, `"a\u0062"`, `"é"`, `"\ud83d\ude00"`, `"text\n"`, `"te\x74"`}
	for _, token := range tokens {
		for _, pad := range []string{"", " ", "\t\n"} {
			raw := []byte(pad + token + pad + `,`)
			want, wantOK := (&responseFastCursor{raw: raw}).stringValue()
			ref := responseFastCursor{raw: raw}
			_, _ = ref.stringValue()
			c := responseFastCursor{raw: raw}
			got, ok := c.keyValue()
			if ok != wantOK || got != want || c.pos != ref.pos {
				t.Errorf("keyValue(%q) = (%q, %v, pos %d), stringValue = (%q, %v, pos %d)", raw, got, ok, c.pos, want, wantOK, ref.pos)
			}
		}
	}
	for _, raw := range []string{`x`, ``, `"type`, `1`, ` null`} {
		c := responseFastCursor{raw: []byte(raw)}
		_, ok := c.keyValue()
		ref := responseFastCursor{raw: []byte(raw)}
		_, refOK := ref.stringValue()
		if ok != refOK || c.pos != ref.pos {
			t.Errorf("keyValue(%q) = ok=%v pos=%d, want stringValue's ok=%v pos=%d", raw, ok, c.pos, refOK, ref.pos)
		}
	}
}

// TestResponseFastCursorKnownKeysAllocateNothing is the reason keyValue
// exists: every member name the fast cursor compares against must come back
// without allocating. A name that misses its length group would silently fall
// through to the allocating copy, so each name is asserted on its own.
func TestResponseFastCursorKnownKeysAllocateNothing(t *testing.T) {
	for _, key := range []string{"type", "item_id", "output_index", "content_index", "delta", "text", "sequence_number"} {
		raw := []byte(`"` + key + `"`)
		allocs := testing.AllocsPerRun(200, func() {
			c := responseFastCursor{raw: raw}
			if got, ok := c.keyValue(); !ok || got != key {
				t.Fatalf("keyValue = (%q, %v)", got, ok)
			}
		})
		if allocs != 0 {
			t.Errorf("keyValue(%q) allocated %v times per run, want 0", key, allocs)
		}
	}
}

// TestDecodeSimpleTextStreamEventRawEscapedKeysEqualJSON checks that escaped
// member names keep their decoded meaning on the fast path.
func TestDecodeSimpleTextStreamEventRawEscapedKeysEqualJSON(t *testing.T) {
	for _, raw := range []string{
		`{"type":"response.output_text.delta","del\u0074a":"a\u0062"}`,
		`{"type":"response.output_text.done","item_id":"m1","output_index":0,"content_index":0,"te\u0078t":"hi"}`,
	} {
		got, ok, err := decodeSimpleTextStreamEventRaw([]byte(raw))
		if err != nil || !ok {
			t.Fatalf("decodeSimpleTextStreamEventRaw(%s) = ok=%v err=%v", raw, ok, err)
		}
		var want StreamEvent
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	// "delt\u0061" decodes to the member "delta", so the object repeats it.
	if _, _, err := decodeSimpleTextStreamEventRaw([]byte(`{"type":"response.output_text.delta","delta":"a","delt\u0061":"b"}`)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("escaped duplicate key error = %v", err)
	}
	// A key that merely decodes to text outside the known members falls back.
	if _, ok, err := decodeSimpleTextStreamEventRaw([]byte(`{"type":"response.output_text.delta","delta":"a","delt\u0061x":"b"}`)); ok || err != nil {
		t.Fatalf("unknown escaped key: ok=%v err=%v, want fallback", ok, err)
	}
}
