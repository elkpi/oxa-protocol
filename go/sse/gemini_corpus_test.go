package sse

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"testing/iotest"
)

// TestGeminiCorpusOpaqueFraming checks only byte framing. It deliberately does
// not interpret provider JSON or teach the SSE adapter about Gemini.
func TestGeminiCorpusOpaqueFraming(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/gemini-sse-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Frames []string `json:"frames"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Frames) != 3 {
		t.Fatalf("got %d fixture frames, want 3", len(fixture.Frames))
	}
	var wire bytes.Buffer
	for _, data := range fixture.Frames {
		if err := Encode(&wire, Frame{Data: []byte(data)}); err != nil {
			t.Fatal(err)
		}
	}
	decoder := NewDecoder(iotest.OneByteReader(&wire))
	for i, want := range fixture.Frames {
		frame, ok, err := decoder.Next()
		if err != nil || !ok || string(frame.Data) != want {
			t.Fatalf("frame %d: got %q, ok=%v, err=%v", i, frame.Data, ok, err)
		}
	}
	if _, ok, err := decoder.Next(); err != nil || ok {
		t.Fatalf("expected EOF, ok=%v, err=%v", ok, err)
	}
}
