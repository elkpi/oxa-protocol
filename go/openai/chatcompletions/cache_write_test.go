package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestDecodeResponseCacheWriteTokens(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	details := resp.Usage.InputTokensDetails
	if details == nil || details.CachedTokens == nil || *details.CachedTokens != 0 ||
		details.CacheWriteTokens == nil || *details.CacheWriteTokens != 0 {
		t.Fatalf("input details = %#v", details)
	}
}

func TestDecodeResponseCacheWriteTokensNegativeIsStructural(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":-1}}}`)
	if _, _, err := DecodeResponseJSON(raw); err == nil {
		t.Fatal("negative cache_write_tokens accepted")
	}
}

func TestEncodeResponseCacheWriteTokensAndDetailsLoss(t *testing.T) {
	cached, cacheWrite, ttl := int64(4), int64(0), int64(2)
	resp := &ir.Response{
		ID: "c", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "OK"}},
		Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 3,
			InputTokensDetails: &ir.InputTokensDetails{
				CachedTokens:            &cached,
				CacheWriteTokens:        &cacheWrite,
				CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL12hTokens: &ttl},
			},
		},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Usage struct {
			PromptTokensDetails map[string]any `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	details := doc.Usage.PromptTokensDetails
	if got, ok := details["cached_tokens"].(float64); !ok || got != 4 {
		t.Fatalf("cached_tokens = %#v", details["cached_tokens"])
	}
	if got, ok := details["cache_write_tokens"].(float64); !ok || got != 0 {
		t.Fatalf("cache_write_tokens = %#v", details["cache_write_tokens"])
	}
	if len(losses) != 1 || losses[0].Path != "usage.input_tokens_details.cache_write_tokens_details" ||
		losses[0].Field != "cache_write_tokens_details" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestStreamCacheWriteTokensRoundTrip(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":4,"cache_write_tokens":0}}}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.Flush()
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	var delta ir.MessageDelta
	for _, ev := range events {
		if value, ok := ev.(ir.MessageDelta); ok {
			delta = value
		}
	}
	details := delta.Usage.InputTokensDetails
	if details == nil || details.CachedTokens == nil || *details.CachedTokens != 4 ||
		details.CacheWriteTokens == nil || *details.CacheWriteTokens != 0 {
		t.Fatalf("stream usage details = %#v", details)
	}

	encoder := NewStreamEncoder()
	if _, _, err := encoder.Apply(ir.MessageStart{ID: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	chunks, losses, err := encoder.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: delta.Usage})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("encode losses = %+v", losses)
	}
	if _, _, err := encoder.Apply(ir.MessageDone{}); err != nil {
		t.Fatal(err)
	}
	var usage *UsageWire
	for _, chunk := range chunks {
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
	if usage == nil || usage.PromptTokensDetails == nil ||
		usage.PromptTokensDetails.CachedTokens != 4 ||
		usage.PromptTokensDetails.CacheWriteTokens == nil || *usage.PromptTokensDetails.CacheWriteTokens != 0 {
		t.Fatalf("encoded usage = %#v", usage)
	}
}

func TestStreamCacheWriteTokensDetailsLoss(t *testing.T) {
	cached, cacheWrite, ttl := int64(4), int64(2), int64(1)
	encoder := NewStreamEncoder()
	if _, _, err := encoder.Apply(ir.MessageStart{ID: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	_, losses, err := encoder.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{
		InputTokens: 10, OutputTokens: 3,
		InputTokensDetails: &ir.InputTokensDetails{
			CachedTokens:            &cached,
			CacheWriteTokens:        &cacheWrite,
			CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL30mTokens: &ttl},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "usage.input_tokens_details.cache_write_tokens_details" ||
		losses[0].Field != "cache_write_tokens_details" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestCacheWriteTokensInvalidShapes(t *testing.T) {
	cacheWrite, negative := int64(2), int64(-1)
	for _, tc := range []struct {
		name  string
		usage ir.Usage
	}{
		{"missing cached", ir.Usage{InputTokens: 1, OutputTokens: 1, InputTokensDetails: &ir.InputTokensDetails{CacheWriteTokens: &cacheWrite}}},
		{"negative cache write", ir.Usage{InputTokens: 1, OutputTokens: 1, InputTokensDetails: &ir.InputTokensDetails{CachedTokens: &cacheWrite, CacheWriteTokens: &negative}}},
	} {
		t.Run(tc.name+"/nonstream", func(t *testing.T) {
			if _, _, err := EncodeResponse(&ir.Response{ID: "c", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{ir.TextBlock{Text: "OK"}}, Usage: tc.usage}); err == nil {
				t.Fatal("invalid usage accepted")
			}
		})
		t.Run(tc.name+"/stream", func(t *testing.T) {
			encoder := NewStreamEncoder()
			if _, _, err := encoder.Apply(ir.MessageStart{ID: "c", Model: "m"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := encoder.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: tc.usage}); err == nil {
				t.Fatal("invalid usage accepted")
			}
		})
	}
}
