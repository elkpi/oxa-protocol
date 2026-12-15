package gemini

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestGeminiRequestSignatureGate(t *testing.T) {
	tool := ir.ToolUseBlock{ID: "c", Name: "f", Input: json.RawMessage(`"{ }"`), Signature: "SIG_CALL"}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{tool}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "c"}}},
	}}
	origin := ir.SignatureOriginGenerateContent
	binding, _ := ir.BindSignature(origin, ir.RequestSignatureRef(1, 0), tool)
	stale := binding
	stale.CallFingerprint = ir.CallFingerprint(tool.Name, "{}")
	foreign := binding
	foreign.Origin = ir.SignatureOriginInteractions
	for _, tc := range []struct {
		name  string
		opts  []Option
		allow bool
	}{
		{"legacy", nil, true},
		{"bound", []Option{WithSignatureBindings(binding)}, true},
		{"declared", []Option{WithExpectedSignatureOrigin(origin)}, true},
		{"unverified", []Option{WithSignatureBindings()}, false},
		{"invalid", []Option{WithExpectedSignatureOrigin("google")}, false},
		{"moved", []Option{WithSignatureBindings(binding.At(ir.RequestSignatureRef(1, 1)))}, false},
		{"stale", []Option{WithSignatureBindings(stale), WithExpectedSignatureOrigin(origin)}, false},
		{"foreign", []Option{WithExpectedSignatureOrigin(origin), WithSignatureBindings(foreign)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, encode := range []func(*ir.Request, ...Option) ([]byte, []ir.Loss, error){EncodeRequestJSON, EncodeRequestJSONStrictSchema} {
				raw, ls, err := encode(req, tc.opts...)
				if err != nil || bytes.Contains(raw, []byte(tool.Signature)) != tc.allow || bytes.Contains(raw, []byte(`"thoughtSignature"`)) != tc.allow {
					t.Fatal("wrong signature disposition", err)
				}
				if tc.allow && len(ls) != 0 {
					t.Error("unexpected signature loss")
				}
				if !tc.allow && (len(ls) != 1 || ls[0].Path != "messages[1].content[0].signature" || ls[0].Reason != ir.LossUnmappedField || strings.Contains(ls[0].Detail, tool.Signature)) {
					t.Error("wrong rejection loss")
				}
			}
		})
	}
	if out, _, err := EncodeRequest(req, WithSignatureBindings(binding), WithSignatureBindings(binding)); err == nil || out != nil {
		t.Error("duplicate binding emitted request")
	}
	tool.Signature = ""
	req.Messages[1].Content[0] = tool
	if raw, ls, err := EncodeRequestJSON(req, WithSignatureBindings(binding)); err != nil || bytes.Contains(raw, []byte("thoughtSignature")) || len(ls) != 1 || ls[0].Reason != ir.LossDegraded {
		t.Error("changed unsigned history warning", err)
	}
}

func TestGeminiSignatureOriginalPositions(t *testing.T) {
	text := ir.TextBlock{Text: "A", Signature: "TEXT"}
	thought := ir.ThinkingBlock{Thinking: "B", Signature: "THINK"}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{text}},
		{Role: ir.RoleAssistant, Content: []ir.Block{thought}},
	}}
	b, _ := ir.BindSignature(ir.SignatureOriginGenerateContent, ir.RequestSignatureRef(2, 0), thought)
	out, ls, err := EncodeRequest(req, WithSignatureBindings(b))
	if err != nil || len(ls) != 1 || ls[0].Path != "messages[1].content[0].signature" || len(out.Contents) != 2 {
		t.Fatal("wrong original position", err)
	}
	parts := out.Contents[1].Parts
	if len(parts) != 2 || parts[0].ThoughtSignature != nil || parts[1].ThoughtSignature == nil || *parts[1].ThoughtSignature != thought.Signature {
		t.Error("wrong merged signature")
	}
}
