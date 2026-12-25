package gemini

import (
	"strings"
	"testing"
)

// TestGeminiFastCursorKeyValueMatchesStringValue pins keyValue to
// stringValue: every string token decodes to the same Go string and leaves
// the cursor at the same position, whichever of the two reads it.
func TestGeminiFastCursorKeyValueMatchesStringValue(t *testing.T) {
	tokens := []string{`"responseId"`, `"modelVersion"`, `"candidates"`, `"index"`, `"content"`, `"finishReason"`, `"role"`, `"parts"`, `"text"`, `""`, `"tex"`, `"texts"`, `"Text"`, `"roles"`, `"indexes"`, `"candidate"`, `"unknown"`, `"a\u0062"`, `"é"`, `"\ud83d\ude00"`, `"text\n"`, `"pa\u0072ts"`}
	for _, token := range tokens {
		for _, pad := range []string{"", " ", "\t\n"} {
			raw := []byte(pad + token + pad + `,`)
			want, wantOK := (&geminiFastCursor{raw: raw}).stringValue()
			ref := geminiFastCursor{raw: raw}
			_, _ = ref.stringValue()
			c := geminiFastCursor{raw: raw}
			got, ok := c.keyValue()
			if ok != wantOK || got != want || c.pos != ref.pos {
				t.Errorf("keyValue(%q) = (%q, %v, pos %d), stringValue = (%q, %v, pos %d)", raw, got, ok, c.pos, want, wantOK, ref.pos)
			}
		}
	}
	for _, raw := range []string{`x`, ``, `"text`, `1`, ` null`} {
		c := geminiFastCursor{raw: []byte(raw)}
		_, ok := c.keyValue()
		ref := geminiFastCursor{raw: []byte(raw)}
		_, refOK := ref.stringValue()
		if ok != refOK || c.pos != ref.pos {
			t.Errorf("keyValue(%q) = ok=%v pos=%d, want stringValue's ok=%v pos=%d", raw, ok, c.pos, refOK, ref.pos)
		}
	}
}

// TestGeminiFastCursorKnownKeysAllocateNothing is the reason keyValue
// exists: known member names must not allocate.
func TestGeminiFastCursorKnownKeysAllocateNothing(t *testing.T) {
	for _, key := range []string{"responseId", "modelVersion", "candidates", "index", "content", "finishReason", "role", "parts", "text"} {
		raw := []byte(`"` + key + `"`)
		allocs := testing.AllocsPerRun(200, func() {
			c := geminiFastCursor{raw: raw}
			if got, ok := c.keyValue(); !ok || got != key {
				t.Fatalf("keyValue = (%q, %v)", got, ok)
			}
		})
		if allocs != 0 {
			t.Errorf("keyValue(%q) allocated %v times per run, want 0", key, allocs)
		}
	}
}

// TestDecodeSimpleGeminiResponseEscapedKeys checks that escaped member names
// keep their decoded meaning on the fast path.
func TestDecodeSimpleGeminiResponseEscapedKeys(t *testing.T) {
	got, ok, err := decodeSimpleGeminiResponse([]byte(`{"responseId":"r","candidates":[{"index":0,"content":{"role":"model","parts":[{"te\u0078t":"a\u0062"}]}}]}`))
	if err != nil || !ok {
		t.Fatalf("decodeSimpleGeminiResponse: ok=%v err=%v", ok, err)
	}
	if got.ResponseID != "r" || len(got.Candidates) != 1 || got.Candidates[0].Content == nil || got.Candidates[0].Content.Role != "model" {
		t.Fatalf("escaped key response = %#v", got)
	}
	parts := got.Candidates[0].Content.Parts
	if len(parts) != 1 || parts[0].Text == nil || *parts[0].Text != "ab" {
		t.Fatalf("escaped key parts = %#v", parts)
	}
	// "rol\u0065" decodes to the member "role", so the object repeats it.
	if _, _, err := decodeSimpleGeminiResponse([]byte(`{"candidates":[{"content":{"role":"model","rol\u0065":"user","parts":[]}}]}`)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("escaped duplicate key error = %v", err)
	}
	// A key that merely decodes to text outside the known members falls back.
	if _, ok, err := decodeSimpleGeminiResponse([]byte(`{"candidates":[{"content":{"role":"model","rol\u0065x":"user","parts":[]}}]}`)); ok || err != nil {
		t.Fatalf("unknown escaped key: ok=%v err=%v, want fallback", ok, err)
	}
}
