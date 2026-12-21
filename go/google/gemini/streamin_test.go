package gemini

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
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

func TestGeminiStreamUsagePreflightAndRefusalRetention(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"thoughtsTokenCount":-1}}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":9223372036854775807,"thoughtsTokenCount":1}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err == nil {
			t.Fatalf("invalid usage accepted: %s", raw)
		}
		if len(d.Losses()) != 0 {
			t.Fatalf("rejected chunk committed losses: %+v", d.Losses())
		}
	}
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"vendor":3}}`)
	if len(events) == 0 || events[0].(ir.MessageStart).ID != "r" {
		t.Fatalf("first retried chunk events = %#v", events)
	}
	refusal := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"}}`)
	var delta ir.MessageDelta
	for _, event := range refusal {
		if value, ok := event.(ir.MessageDelta); ok {
			delta = value
		}
	}
	if delta.StopReason != ir.StopRefusal || delta.Usage.InputTokens != 1 || delta.Usage.OutputTokens != 2 {
		t.Fatalf("refusal delta = %+v", delta)
	}
	seenVendor, seenBlock := false, false
	for _, loss := range d.Losses() {
		if loss.Path == "usageMetadata.vendor" && loss.Reason == ir.LossUnmappedField {
			seenVendor = true
		}
		if loss.Path == "promptFeedback.blockReason" && loss.Reason == ir.LossDegraded {
			seenBlock = true
		}
	}
	if !seenVendor || !seenBlock {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestGeminiStreamInvalidFirstChunkIsRetryable(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{}]}}]}`)); err == nil {
		t.Fatal("part without content accepted")
	}
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	if len(events) == 0 || events[0].(ir.MessageStart).ID != "r" {
		t.Fatalf("retried first chunk events = %#v", events)
	}
}

func TestGeminiUsageRawBounds(t *testing.T) {
	max := int64(9223372036854775807)
	one := int64(1)
	if _, _, err := decodeUsage(&UsageMetadata{CandidatesTokenCount: &max, ThoughtsTokenCount: &one}); err == nil {
		t.Fatal("usage sum overflow accepted")
	}
	if _, _, err := encodeUsage(ir.Usage{InputTokens: max, OutputTokens: 1}); err == nil {
		t.Fatal("usage total overflow accepted")
	}
}

func TestGeminiStreamRefusalInvalidUsageIsRetryable(t *testing.T) {
	d := NewStreamDecoder()
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2}}`)
	invalid := `{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}`
	if _, err := d.FeedJSON([]byte(invalid)); err == nil {
		t.Fatal("invalid refusal usage accepted")
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("invalid refusal committed losses: %+v", d.Losses())
	}
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"vendor":1}}`)
	var delta ir.MessageDelta
	for _, event := range events {
		if value, ok := event.(ir.MessageDelta); ok {
			delta = value
		}
	}
	if delta.StopReason != ir.StopRefusal || delta.Usage.InputTokens != 3 || delta.Usage.OutputTokens != 4 {
		t.Fatalf("retried refusal delta = %+v", delta)
	}
	if len(d.Losses()) != 2 {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestGeminiStreamTerminalChunkPartErrorIsRetryable(t *testing.T) {
	d := NewStreamDecoder()
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}]}`)
	invalid := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"vendor":1}}`
	if _, err := d.FeedJSON([]byte(invalid)); err == nil {
		t.Fatal("invalid terminal part accepted")
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("invalid terminal chunk committed losses: %+v", d.Losses())
	}
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3}}`)
	if len(d.Losses()) != 0 {
		t.Fatalf("retried terminal chunk losses = %+v", d.Losses())
	}
}

func TestGeminiStreamTerminalChunkRestoresBufferedCallState(t *testing.T) {
	d := NewStreamDecoder()
	feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}}]}}]}`)
	invalid := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}},{}]},"finishReason":"STOP"}]}`
	if _, err := d.FeedJSON([]byte(invalid)); err == nil {
		t.Fatal("invalid terminal part accepted")
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("invalid terminal chunk committed losses: %+v", d.Losses())
	}
	events := feedChunk(t, d, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}}]},"finishReason":"STOP"}]}`)
	var ids []string
	for _, event := range events {
		start, ok := event.(ir.ContentBlockStart)
		if !ok {
			continue
		}
		if tool, ok := start.Block.(ir.ToolUseBlock); ok {
			ids = append(ids, tool.ID)
		}
	}
	if len(ids) != 2 || ids[0] != "c1" || ids[1] != "c2" {
		t.Fatalf("tool block ids = %v", ids)
	}
}

func TestGeminiStreamClassifiesUnsupportedParts(t *testing.T) {
	server := NewStreamDecoder()
	feedChunk(t, server, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"toolCall":{}}]},"finishReason":"STOP"}]}`)
	if len(server.Losses()) != 1 ||
		server.Losses()[0].Path != "candidates[0].content.parts[0]" ||
		server.Losses()[0].Detail != "Gemini server tool history has no IR equivalent" {
		t.Fatalf("server losses = %+v", server.Losses())
	}
	media := NewStreamDecoder()
	feedChunk(t, media, `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"video/mp4","data":"QQ=="}}]},"finishReason":"STOP"}]}`)
	if len(media.Losses()) != 1 ||
		media.Losses()[0].Detail != "Gemini part has no supported IR representation" {
		t.Fatalf("media losses = %+v", media.Losses())
	}
	unknown := NewStreamDecoder()
	if _, err := unknown.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"vendor":1}]}}]}`)); err == nil {
		t.Fatal("unknown-only part accepted")
	}
	if len(unknown.Losses()) != 0 {
		t.Fatalf("unknown-only part committed losses: %+v", unknown.Losses())
	}
}

func TestStreamDecodeValidatesCandidateFields(t *testing.T) {
	chunks := []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"index":"0","content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"index":9223372036854775808,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"finishMessage":5,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"continuationToken":[],"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":"x","content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":1e400,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":1.5,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":9223372036854775808,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
	}
	valid := []byte(`{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP","finishMessage":null}]}`)
	for _, raw := range chunks {
		if _, _, err := DecodeResponseJSON([]byte(raw)); err == nil {
			t.Fatalf("DecodeResponseJSON accepted %s", raw)
		}
		d := NewStreamDecoder()
		if _, err := d.FeedJSON([]byte(raw)); err == nil {
			t.Fatalf("FeedJSON accepted %s", raw)
		}
		if _, err := d.FeedJSON(valid); err != nil {
			t.Fatalf("FeedJSON retry: %v", err)
		}
		if len(d.Losses()) != 0 {
			t.Fatalf("losses = %+v", d.Losses())
		}
	}
	nulls := []byte(`{"candidates":[{"index":null,"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP","finishMessage":null,"continuationToken":null,"avgLogprobs":null,"tokenCount":null}]}`)
	if _, losses, err := DecodeResponseJSON(nulls); err != nil || len(losses) != 0 {
		t.Fatalf("nulls: losses=%+v err=%v", losses, err)
	}
}
