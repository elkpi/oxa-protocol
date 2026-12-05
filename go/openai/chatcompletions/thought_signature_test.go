package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestToolCallThoughtSignatureDecodeResponse(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"SIG"}}}]},"finish_reason":"tool_calls"}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	tool, ok := resp.Content[0].(ir.ToolUseBlock)
	if !ok {
		t.Fatalf("block = %T, want ToolUseBlock", resp.Content[0])
	}
	if tool.Signature != "SIG" {
		t.Fatalf("signature = %q, want SIG", tool.Signature)
	}
}

func TestToolCallThoughtSignatureEmptyIsAbsent(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":""}}}]},"finish_reason":"tool_calls"}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	if tool := resp.Content[0].(ir.ToolUseBlock); tool.Signature != "" {
		t.Fatalf("signature = %q, want empty", tool.Signature)
	}
}

func TestToolCallThoughtSignatureNonStringIsIgnored(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":123}}}]},"finish_reason":"tool_calls"}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatalf("decode: %v, want lenient success", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	if tool := resp.Content[0].(ir.ToolUseBlock); tool.Signature != "" {
		t.Fatalf("signature = %q, want empty for non-string value", tool.Signature)
	}
}

// A block-start signature is authoritative; a later SignatureDelta must not
// override it, and the result must not depend on whether argument fragments
// were streamed (spec equivalence, N-S-9).
func TestToolSignatureBlockStartPrecedenceOverDelta(t *testing.T) {
	for _, withFragments := range []bool{false, true} {
		e := NewStreamEncoder()
		events := []ir.Event{
			ir.MessageStart{ID: "r", Model: "m"},
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`), Signature: "START"}},
		}
		if withFragments {
			events = append(events, ir.ContentBlockDelta{Index: 0, Delta: ir.InputJSONDelta{PartialJSON: []byte(`"{}"`)}})
		}
		events = append(events,
			ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "DELTA"}},
			ir.ContentBlockStop{Index: 0},
			ir.MessageDelta{StopReason: ir.StopToolUse},
			ir.MessageDone{},
		)
		var got string
		for _, ev := range events {
			out, losses, err := e.Apply(ev)
			if err != nil {
				t.Fatalf("fragments=%t apply: %v", withFragments, err)
			}
			if len(losses) != 0 {
				t.Fatalf("fragments=%t losses = %+v, want none", withFragments, losses)
			}
			for _, c := range out {
				for _, tc := range c.Choices[0].Delta.ToolCalls {
					if tc.ExtraContent != nil && tc.ExtraContent.Google != nil && len(tc.ExtraContent.Google.ThoughtSignature) > 0 {
						var s string
						_ = json.Unmarshal(tc.ExtraContent.Google.ThoughtSignature, &s)
						if s != "" {
							got = s
						}
					}
				}
			}
		}
		if got != "START" {
			t.Fatalf("fragments=%t signature = %q, want START (block-start wins)", withFragments, got)
		}
	}
}

func TestToolCallThoughtSignatureRequestRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"m","messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"SIG"}}}]}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("decode losses = %+v, want none", losses)
	}
	tool := req.Messages[0].Content[0].(ir.ToolUseBlock)
	if tool.Signature != "SIG" {
		t.Fatalf("decoded signature = %q, want SIG", tool.Signature)
	}
	out, encLosses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	if len(encLosses) != 0 {
		t.Fatalf("encode losses = %+v, want none", encLosses)
	}
	tc := out.Messages[0].ToolCalls[0]
	if tc.ExtraContent == nil || tc.ExtraContent.Google == nil || len(tc.ExtraContent.Google.ThoughtSignature) == 0 {
		t.Fatalf("extra_content not restored: %+v", tc.ExtraContent)
	}
	var restored string
	if err := json.Unmarshal(tc.ExtraContent.Google.ThoughtSignature, &restored); err != nil || restored != "SIG" {
		t.Fatalf("restored signature = %q (err %v), want SIG", restored, err)
	}
}

func TestToolCallThoughtSignatureEncodeResponse(t *testing.T) {
	resp := &ir.Response{
		Model: "m",
		Content: []ir.Block{
			ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`), Signature: "SIG"},
		},
		StopReason: ir.StopToolUse,
	}
	out, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	tc := out.Choices[0].Message.ToolCalls[0]
	if tc.ExtraContent == nil || tc.ExtraContent.Google == nil || len(tc.ExtraContent.Google.ThoughtSignature) == 0 {
		t.Fatalf("extra_content not rendered: %+v", tc.ExtraContent)
	}
	var rendered string
	if err := json.Unmarshal(tc.ExtraContent.Google.ThoughtSignature, &rendered); err != nil || rendered != "SIG" {
		t.Fatalf("rendered signature = %q (err %v), want SIG", rendered, err)
	}
}
