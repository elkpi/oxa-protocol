package chatcompletions

import (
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

func TestToolCallThoughtSignatureNonStringIsStructuralError(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":123}}}]},"finish_reason":"tool_calls"}]}`)
	if _, _, err := DecodeResponseJSON(raw); err == nil {
		t.Fatal("expected structural error for non-string thought_signature")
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
	if tc.ExtraContent == nil || tc.ExtraContent.Google == nil || tc.ExtraContent.Google.ThoughtSignature == nil {
		t.Fatalf("extra_content not restored: %+v", tc.ExtraContent)
	}
	if *tc.ExtraContent.Google.ThoughtSignature != "SIG" {
		t.Fatalf("restored signature = %q, want SIG", *tc.ExtraContent.Google.ThoughtSignature)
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
	if tc.ExtraContent == nil || tc.ExtraContent.Google == nil || tc.ExtraContent.Google.ThoughtSignature == nil {
		t.Fatalf("extra_content not rendered: %+v", tc.ExtraContent)
	}
	if *tc.ExtraContent.Google.ThoughtSignature != "SIG" {
		t.Fatalf("rendered signature = %q, want SIG", *tc.ExtraContent.Google.ThoughtSignature)
	}
}
