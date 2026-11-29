package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestPDFURLMapsToSchemaValidDocument(t *testing.T) {
	req, _, err := DecodeRequestJSON([]byte(`{"model":"m","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	block, ok := req.Messages[0].Content[0].(ir.DocumentBlock)
	if !ok || block.URL != "https://example.com/a.pdf" || block.MediaType != "" {
		t.Fatalf("unexpected document: %#v", req.Messages[0].Content[0])
	}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(wire) {
		t.Fatalf("invalid wire JSON: %s", wire)
	}
	var doc map[string]any
	if err := json.Unmarshal(wire, &doc); err != nil {
		t.Fatal(err)
	}
}

func TestStreamUnownedSignature(t *testing.T) {
	d := NewStreamDecoder()
	events, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if _, ok := event.(ir.ContentBlockStart); ok {
			t.Fatal("created a block for unowned signature")
		}
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Field != "thoughtSignature" {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamReportsSeparatePreviewCalls(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"f","partialArgs":[]}}]}}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"b","name":"g","partialArgs":[]}}]},"finishReason":"STOP"}]}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.Losses()) != 2 {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamSuppressesUnsupportedCallContinuation(t *testing.T) {
	d := NewStreamDecoder()
	first := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","partialArgs":[],"willContinue":true}}]}}]}`
	second := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]}`
	if _, err := d.FeedJSON([]byte(first)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(second))
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if start, ok := ev.(ir.ContentBlockStart); ok {
			if _, ok := start.Block.(ir.ToolUseBlock); ok {
				t.Fatal("unsupported tool call was replayed")
			}
		}
		if delta, ok := ev.(ir.MessageDelta); ok && delta.StopReason != ir.StopEndTurn {
			t.Fatalf("stop = %v", delta.StopReason)
		}
	}
	if got := len(d.Losses()); got != 1 {
		t.Fatalf("loss count = %d", got)
	}
}

func TestStreamSynthesizesUniqueIDsAcrossChunks(t *testing.T) {
	d := NewStreamDecoder()
	first := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"a","args":{}}}]}}]}`
	second := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"b","args":{}}}]},"finishReason":"STOP"}]}`
	if _, err := d.FeedJSON([]byte(first)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(second))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, ev := range events {
		if s, ok := ev.(ir.ContentBlockStart); ok {
			if call, ok := s.Block.(ir.ToolUseBlock); ok {
				if ids[call.ID] {
					t.Fatalf("duplicate id %q", call.ID)
				}
				ids[call.ID] = true
			}
		}
	}
	if len(ids) != 2 {
		data, _ := json.Marshal(ids)
		t.Fatalf("ids = %s", data)
	}
}
