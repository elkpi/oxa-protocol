package messages

import (
	"bytes"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestAnthropicRequestSignatureGate(t *testing.T) {
	maxTokens := int64(10)
	thought := ir.ThinkingBlock{Thinking: "plan", Signature: "SIG"}
	req := &ir.Request{Model: "m", Params: ir.Params{MaxTokens: &maxTokens}, Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{thought, ir.ThinkingBlock{Thinking: "unsigned"}}},
	}}
	binding, _ := ir.BindSignature(ir.SignatureOriginAnthropic, ir.RequestSignatureRef(1, 0), thought)
	for _, opt := range []Option{WithSignatureBindings(binding), WithExpectedSignatureOrigin(ir.SignatureOriginAnthropic)} {
		raw, ls, err := EncodeRequestJSON(req, opt)
		if err != nil || !bytes.Contains(raw, []byte(`"signature":"SIG"`)) || len(ls) != 1 || ls[0].Reason != ir.LossDegraded {
			t.Error("wrong signed or unsigned thinking mapping", err)
		}
	}
	for _, opt := range []Option{WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginInteractions), WithSignatureBindings(binding.At(ir.RequestSignatureRef(1, 1)))} {
		raw, ls, err := EncodeRequestJSONStrictSchema(req, opt)
		if err != nil || bytes.Contains(raw, []byte(`"signature"`)) || !bytes.Contains(raw, []byte(`"plan"`)) || len(ls) != 2 || ls[0].Reason != ir.LossUnmappedField || ls[1].Reason != ir.LossDegraded {
			t.Error("incorrect rejected thinking loss or content", err)
		}
	}
}
