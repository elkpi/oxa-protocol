package gemini

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func feedChunk(t *testing.T, d *StreamDecoder, raw string) []ir.Event {
	t.Helper()
	events, err := d.FeedJSON([]byte(raw))
	if err != nil {
		t.Fatalf("FeedJSON: %v", err)
	}
	return events
}

func TestStreamDecodeTextWithTrailingSignature(t *testing.T) {
	d := NewStreamDecoder()
	var events []ir.Event
	events = append(events, feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"Thinking...","thought":true}]}}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":1,"thoughtsTokenCount":2}}`)...)
	events = append(events, feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"Answer."}]}}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":3,"thoughtsTokenCount":2}}`)...)
	events = append(events, feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"","thoughtSignature":"SIG"}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":3,"thoughtsTokenCount":2}}`)...)
	if _, err := d.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	want := []string{
		"message_start", "content_block_start", "content_block_delta", "content_block_stop",
		"content_block_start", "content_block_delta", "content_block_delta", "content_block_stop",
		"message_delta", "message_done",
	}
	if len(events) != len(want) {
		t.Fatalf("events = %#v", events)
	}
	if _, ok := events[1].(ir.ContentBlockStart); !ok {
		t.Fatalf("event[1] = %#v", events[1])
	}
	start, ok := events[4].(ir.ContentBlockStart)
	if !ok {
		t.Fatalf("event[4] = %#v", events[4])
	}
	if _, ok := start.Block.(ir.TextBlock); !ok {
		t.Fatalf("text block = %#v", start.Block)
	}
	sig, ok := events[6].(ir.ContentBlockDelta)
	if !ok {
		t.Fatalf("event[6] = %#v", events[6])
	}
	if _, ok := sig.Delta.(ir.SignatureDelta); !ok {
		t.Fatalf("event[6] delta = %#v", sig.Delta)
	}
	delta, ok := events[8].(ir.MessageDelta)
	if !ok {
		t.Fatalf("event[8] = %#v", events[8])
	}
	if delta.StopReason != ir.StopEndTurn || delta.Usage.OutputTokens != 5 {
		t.Fatalf("delta = %+v", delta)
	}
}

func TestStreamDecodeToolCallSignature(t *testing.T) {
	d := NewStreamDecoder()
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"functionCall":{"name":"weather","args":{"city":"Paris"}},
		"thoughtSignature":"SIG_CALL"}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}`)
	if _, err := d.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	if len(events) != 6 {
		t.Fatalf("events = %#v", events)
	}
	start, ok := events[1].(ir.ContentBlockStart)
	if !ok {
		t.Fatalf("event[1] = %#v", events[1])
	}
	call, ok := start.Block.(ir.ToolUseBlock)
	if !ok || call.Signature != "SIG_CALL" || call.ID != "gemini_call_0_0" {
		t.Fatalf("call = %+v", start.Block)
	}
	frag, ok := events[2].(ir.ContentBlockDelta)
	if !ok {
		t.Fatalf("event[2] = %#v", events[2])
	}
	if _, ok := frag.Delta.(ir.InputJSONDelta); !ok {
		t.Fatalf("event[2] delta = %#v", frag.Delta)
	}
	delta, ok := events[4].(ir.MessageDelta)
	if !ok || delta.StopReason != ir.StopToolUse {
		t.Fatalf("event[4] = %#v", events[4])
	}
}

func TestStreamDecodeBlockedPrompt(t *testing.T) {
	d := NewStreamDecoder()
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m",
		"promptFeedback":{"blockReason":"SAFETY"}}`)
	if _, err := d.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %#v", events)
	}
	delta, ok := events[1].(ir.MessageDelta)
	if !ok || delta.StopReason != ir.StopRefusal {
		t.Fatalf("event[1] = %#v", events[1])
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Path != "promptFeedback.blockReason" {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamDecodeRequiresFinishReason(t *testing.T) {
	d := NewStreamDecoder()
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"hi"}]}}]}`)
	if _, err := d.Flush(); err == nil {
		t.Fatal("expected Flush to reject a stream without finishReason")
	}
}

func TestStreamDecodePartialArgsIsUnsupported(t *testing.T) {
	d := NewStreamDecoder()
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"functionCall":{"name":"f","partialArgs":[{"jsonPath":"$.a"}]}}]},
		"finishReason":"STOP"}]}`)
	if _, err := d.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Detail != "streamed function call arguments are not supported" {
		t.Fatalf("losses = %+v", d.Losses())
	}
	if len(events) != 3 {
		t.Fatalf("events = %#v", events)
	}
}

func TestStreamDecodeUsageTakesLastCumulative(t *testing.T) {
	d := NewStreamDecoder()
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"a"}]}}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":1}}`)
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,
		"content":{"role":"model","parts":[{"text":"b"}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"thoughtsTokenCount":1}}`)
	if _, err := d.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	var delta ir.MessageDelta
	for _, ev := range events {
		if v, ok := ev.(ir.MessageDelta); ok {
			delta = v
		}
	}
	if delta.Usage.OutputTokens != 3 {
		t.Fatalf("usage = %+v", delta.Usage)
	}
}

func TestStreamDecodeMalformedExtraCandidateDoesNotFailFirst(t *testing.T) {
	d := NewStreamDecoder()
	events, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"},{"content":{"role":"model","parts":[{"inlineData":{"mimeType":null}}]}}]}`))
	if err != nil {
		t.Fatalf("FeedJSON: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("no events emitted")
	}
	losses := d.Losses()
	if len(losses) != 1 || losses[0].Path != "candidates[1]" {
		t.Fatalf("losses = %+v", losses)
	}
}
