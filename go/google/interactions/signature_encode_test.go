package interactions

import (
	"bytes"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestInteractionsRequestSignatureGate(t *testing.T) {
	thought := ir.ThinkingBlock{Signature: "SIG"}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{thought, ir.TextBlock{Text: "A", Signature: "no-host"}}},
	}}
	binding, _ := ir.BindSignature(ir.SignatureOriginInteractions, ir.RequestSignatureRef(1, 0), thought)
	for _, opt := range []Option{WithSignatureBindings(binding), WithExpectedSignatureOrigin(ir.SignatureOriginInteractions)} {
		raw, ls, err := EncodeRequestJSON(req, opt)
		if err != nil || !bytes.Contains(raw, []byte(`"signature":"SIG"`)) || len(ls) != 1 || ls[0].Path != "messages[1].content[1]" {
			t.Error("wrong thought or text mapping", err)
		}
	}
	for _, opt := range []Option{WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent)} {
		raw, ls, err := EncodeRequestJSONStrictSchema(req, opt)
		if err != nil || bytes.Contains(raw, []byte(`"thought"`)) || !bytes.Contains(raw, []byte(`"A"`)) || len(ls) != 2 || ls[0].Path != "messages[1].content[0].signature" || ls[1].Path != "messages[1].content[1]" {
			t.Error("wrong signature-only step omission", err)
		}
	}
	req.Messages[1].Content[0] = ir.ThinkingBlock{}
	if raw, _, err := EncodeRequestJSON(req, WithSignatureBindings(binding)); err == nil || raw != nil {
		t.Error("accepted empty thought")
	}
}
