package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestChatRequestSignatureGate(t *testing.T) {
	tool := ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{}"`), Signature: "T"}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.TextBlock{Text: "A", Signature: "S"}, tool}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "c"}}},
	}}
	binding, _ := ir.BindSignature(ir.SignatureOriginGenerateContent, ir.RequestSignatureRef(1, 1), tool)
	for _, tc := range []struct {
		name  string
		opts  []Option
		allow bool
	}{
		{"standard", []Option{WithSignatureBindings(binding)}, false},
		{"compat", []Option{WithGeminiCompatOutput()}, true},
		{"bound", []Option{WithSignatureBindings(binding), WithGeminiCompatOutput()}, true},
		{"declared", []Option{WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent), WithGeminiCompatOutput()}, true},
		{"foreign", []Option{WithExpectedSignatureOrigin(ir.SignatureOriginInteractions), WithGeminiCompatOutput()}, false},
		{"empty", []Option{WithSignatureBindings(), WithGeminiCompatOutput()}, false},
		{"moved", []Option{WithSignatureBindings(binding.At(ir.RequestSignatureRef(1, 0))), WithGeminiCompatOutput()}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, ls, err := EncodeRequest(req, tc.opts...)
			if err != nil || len(ls) == 0 || ls[0].Path != "messages[1].content[0].signature" {
				t.Fatal("unexpected non-host mapping", err)
			}
			extra := out.Messages[1].ToolCalls[0].ExtraContent
			if tc.allow {
				if len(ls) != 1 || extraSig(extra) != tool.Signature {
					t.Error("missing compatible signature")
				}
			} else if len(extra) != 0 || len(ls) != 2 || ls[1].Path != "messages[1].content[1].signature" || ls[1].Reason != ir.LossUnmappedField {
				t.Error("unexpected tool signature or loss")
			}
		})
	}
}
