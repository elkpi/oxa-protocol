package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// extraSig reads the rendered signature out of an opaque extra_content value.
func extraSig(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var wrapper struct {
		Google struct {
			ThoughtSignature json.RawMessage `json:"thought_signature"`
		} `json:"google"`
	}
	if json.Unmarshal(raw, &wrapper) != nil {
		return ""
	}
	var signature string
	_ = json.Unmarshal(wrapper.Google.ThoughtSignature, &signature)
	return signature
}

func decodeOneResponse(t *testing.T, toolCallJSON string) (*ir.Response, []ir.Loss, error) {
	t.Helper()
	raw := []byte(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[` + toolCallJSON + `]},"finish_reason":"tool_calls"}]}`)
	return DecodeResponseJSON(raw)
}

func TestToolCallThoughtSignatureDecodeResponse(t *testing.T) {
	resp, losses, err := decodeOneResponse(t, `{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"SIG"}}}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	if tool := resp.Content[0].(ir.ToolUseBlock); tool.Signature != "SIG" {
		t.Fatalf("signature = %q, want SIG", tool.Signature)
	}
}

func TestToolCallThoughtSignatureEmptyIsAbsent(t *testing.T) {
	resp, losses, err := decodeOneResponse(t, `{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":""}}}`)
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

func TestToolCallExtraContentUnknownSiblingReportsLossButKeepsSignature(t *testing.T) {
	resp, losses, err := decodeOneResponse(t, `{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"SIG","other":true}}}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "other" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one unmapped-field for other", losses)
	}
	if tool := resp.Content[0].(ir.ToolUseBlock); tool.Signature != "SIG" {
		t.Fatalf("signature = %q, want SIG", tool.Signature)
	}
}

func TestToolCallExtraContentMalformedReportsLossNoSignature(t *testing.T) {
	cases := map[string]string{
		"non-string signature": `{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":123}}}`,
		"wrapper scalar":       `{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":"x"}`,
		"wrapper null":         `{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":null}`,
		"google scalar":        `{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":"x"}}`,
	}
	for name, call := range cases {
		resp, losses, err := decodeOneResponse(t, call)
		if err != nil {
			t.Fatalf("%s: decode returned error, want lenient loss: %v", name, err)
		}
		if len(losses) != 1 || losses[0].Field != "extra_content" || losses[0].Reason != ir.LossUnmappedField {
			t.Fatalf("%s: losses = %+v, want one unmapped-field on extra_content", name, losses)
		}
		if tool := resp.Content[0].(ir.ToolUseBlock); tool.Signature != "" {
			t.Fatalf("%s: signature = %q, want empty", name, tool.Signature)
		}
	}
}

func TestCustomToolCallExtraContentReportsLoss(t *testing.T) {
	_, losses, err := decodeOneResponse(t, `{"id":"c","type":"custom","custom":{"name":"f","input":"raw"},"extra_content":{"google":{"thought_signature":"SIG"}}}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "extra_content" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one unmapped-field on extra_content", losses)
	}
}

// A block-start signature is authoritative; a later SignatureDelta must not
// override it, and the result must not depend on whether argument fragments
// were streamed (spec equivalence, N-S-9). Default output omits the signature
// with one unmapped-field loss; gemini-compat output renders extra_content.
func TestToolSignatureBlockStartPrecedenceOverDelta(t *testing.T) {
	for _, compat := range []bool{false, true} {
		for _, withFragments := range []bool{false, true} {
			e := NewStreamEncoder(geminiOpts(compat)...)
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
			var lossCount int
			for _, ev := range events {
				out, losses, err := e.Apply(ev)
				if err != nil {
					t.Fatalf("compat=%t fragments=%t apply: %v", compat, withFragments, err)
				}
				lossCount += len(losses)
				for _, c := range out {
					for _, tc := range c.Choices[0].Delta.ToolCalls {
						if s := extraSig(tc.ExtraContent); s != "" {
							got = s
						}
					}
				}
			}
			if compat {
				if got != "START" {
					t.Fatalf("compat fragments=%t signature = %q, want START (block-start wins)", withFragments, got)
				}
				if lossCount != 0 {
					t.Fatalf("compat fragments=%t losses = %d, want none", withFragments, lossCount)
				}
			} else {
				if got != "" {
					t.Fatalf("default fragments=%t extra_content = %q, want none", withFragments, got)
				}
				if lossCount != 1 {
					t.Fatalf("default fragments=%t losses = %d, want exactly one unmapped-field", withFragments, lossCount)
				}
			}
		}
	}
}

// geminiOpts returns the gemini-compat option when enabled.
func geminiOpts(enabled bool) []Option {
	if enabled {
		return []Option{WithGeminiCompatOutput()}
	}
	return nil
}

// A delta-only signature on a block with no argument fragments must ride on the
// synthesized declaration chunk, never ahead of id/type/function.
func TestToolSignatureDeltaOnlyFollowsDeclaration(t *testing.T) {
	e := NewStreamEncoder(WithGeminiCompatOutput())
	events := []ir.Event{
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`)}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "DELTA"}},
		ir.ContentBlockStop{Index: 0},
		ir.MessageDelta{StopReason: ir.StopToolUse},
		ir.MessageDone{},
	}
	var firstTools []ToolCallDelta
	for _, ev := range events {
		out, _, err := e.Apply(ev)
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		for _, c := range out {
			if len(c.Choices[0].Delta.ToolCalls) > 0 {
				firstTools = append(firstTools, c.Choices[0].Delta.ToolCalls...)
			}
		}
	}
	if len(firstTools) == 0 {
		t.Fatal("no tool delta emitted")
	}
	first := firstTools[0]
	if first.ID == nil || first.Function == nil || first.Function.Name == nil {
		t.Fatalf("first tool delta lacks declaration: %+v", first)
	}
	if extraSig(first.ExtraContent) != "DELTA" {
		t.Fatalf("first tool delta extra_content = %q, want DELTA", extraSig(first.ExtraContent))
	}
}

func TestToolStreamRejectsDeltaAfterSignatureAndDuplicate(t *testing.T) {
	cases := map[string][]ir.Event{
		"content after signature_delta": {
			ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "S"}},
			ir.ContentBlockDelta{Index: 0, Delta: ir.InputJSONDelta{PartialJSON: []byte(`"{}"`)}},
		},
		"duplicate signature_delta": {
			ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "S"}},
			ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "S2"}},
		},
	}
	for name, deltas := range cases {
		e := NewStreamEncoder()
		pre := []ir.Event{
			ir.MessageStart{ID: "r", Model: "m"},
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`)}},
		}
		var err error
		for _, ev := range append(pre, deltas...) {
			if _, _, err = e.Apply(ev); err != nil {
				break
			}
		}
		if err == nil {
			t.Fatalf("%s: expected structural error", name)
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
	if tool := req.Messages[0].Content[0].(ir.ToolUseBlock); tool.Signature != "SIG" {
		t.Fatalf("decoded signature = %q, want SIG", tool.Signature)
	}
	out, encLosses, err := EncodeRequest(req, WithGeminiCompatOutput())
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	if len(encLosses) != 0 {
		t.Fatalf("encode losses = %+v, want none", encLosses)
	}
	if got := extraSig(out.Messages[0].ToolCalls[0].ExtraContent); got != "SIG" {
		t.Fatalf("restored signature = %q, want SIG", got)
	}
}

func TestToolCallThoughtSignatureEncodeResponse(t *testing.T) {
	resp := &ir.Response{
		Model:      "m",
		Content:    []ir.Block{ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`), Signature: "SIG"}},
		StopReason: ir.StopToolUse,
	}
	out, losses, err := EncodeResponse(resp, WithGeminiCompatOutput())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	if got := extraSig(out.Choices[0].Message.ToolCalls[0].ExtraContent); got != "SIG" {
		t.Fatalf("rendered signature = %q, want SIG", got)
	}
}

// Default encode omits a tool signature with exactly one unmapped-field loss
// (3.4.0 behavior restored); gemini-compat output renders it instead.
func TestToolSignatureDefaultOmittedWithoutCompat(t *testing.T) {
	resp := &ir.Response{
		Model:      "m",
		Content:    []ir.Block{ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`), Signature: "SIG"}},
		StopReason: ir.StopToolUse,
	}
	out, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one signature unmapped-field", losses)
	}
	if tc := out.Choices[0].Message.ToolCalls[0]; extraSig(tc.ExtraContent) != "" {
		t.Fatalf("extra_content = %q, want absent", extraSig(tc.ExtraContent))
	}
}
