package ir

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSignatureBinding(t *testing.T) {
	for _, origin := range []SignatureOrigin{SignatureOriginGenerateContent, SignatureOriginAnthropic, SignatureOriginInteractions} {
		if !origin.Valid() {
			t.Error("missing supported origin")
		}
	}
	for _, origin := range []SignatureOrigin{"", "google", "Anthropic", "gemini"} {
		if origin.Valid() {
			t.Error("unexpected supported origin")
		}
	}
	if SignatureFingerprint("SIG") != "97e4d819fa492642" || CallFingerprint("weather", `{"city":"Paris"}`) != "7719e565d15636ef" {
		t.Fatal("fingerprint mismatch")
	}
	tool := ToolUseBlock{ID: "c", Name: "weather", Input: json.RawMessage(`"{\"city\":\"Paris\"}"`), Signature: "opaque-test-token"}
	ref := ResponseSignatureRef(2)
	binding, ok := BindSignature(SignatureOriginGenerateContent, ref, tool)
	if !ok || binding.CallFingerprint != "7719e565d15636ef" || binding.CallID != "c" || binding.BlockType != BlockTypeToolUse || !binding.Matches(ref, tool) {
		t.Fatal("incorrect binding")
	}
	if _, ok := BindSignature("google", ref, tool); ok {
		t.Error("inferred vendor origin")
	}
	if _, ok := BindSignature(SignatureOriginAnthropic, ref, ThinkingBlock{}); ok {
		t.Error("bound unsigned block")
	}
	if _, ok := BindSignature(SignatureOriginAnthropic, ref, CompactionBlock{Signature: tool.Signature}); ok {
		t.Error("bound compaction")
	}
	newRef := RequestSignatureRef(3, 1)
	moved := binding.At(newRef)
	if binding.Ref != ref || moved.Matches(ref, tool) || !moved.Matches(newRef, tool) || moved.Matches(newRef, TextBlock{Signature: tool.Signature}) {
		t.Fatal("wrong position or block type")
	}
	for _, mutate := range []func(*ToolUseBlock){
		func(b *ToolUseBlock) { b.ID = "other" }, func(b *ToolUseBlock) { b.Name = "other" },
		func(b *ToolUseBlock) { b.Input = json.RawMessage(`"{\"city\": \"Paris\"}"`) }, func(b *ToolUseBlock) { b.Signature += " " },
	} {
		changed := tool
		mutate(&changed)
		if moved.Matches(newRef, changed) {
			t.Error("accepted changed call or token")
		}
	}
	// A different JSON escape for the same outer string represents the same raw arguments.
	tool.Input = json.RawMessage(`"{\"city\":\"Paris\"}"`)
	if !moved.Matches(newRef, tool) {
		t.Error("fingerprinted outer string encoding")
	}
}

func TestSignatureGateInvalidConfiguration(t *testing.T) {
	if gate, err := NewSignatureGate(SignatureOriginInteractions, "gemini", nil, nil); err == nil || gate != nil {
		t.Fatal("accepted an inconsistent target protocol")
	}
	opts := SignatureOptions{Collect: true}
	if gate, err := opts.RequestGate(nil, SignatureOriginGenerateContent, "gemini"); err == nil || gate != nil {
		t.Fatal("accepted nil request")
	}
}

func TestSignatureGate(t *testing.T) {
	origin := SignatureOriginGenerateContent
	ref := RequestSignatureRef(1, 0)
	tool := ToolUseBlock{ID: "c", Name: "weather", Input: json.RawMessage(`"{}"`), Signature: "opaque-test-token"}
	binding, _ := BindSignature(origin, ref, tool)
	foreign, stale := binding, binding
	foreign.Origin, stale.CallID = SignatureOriginInteractions, "other"
	unknown := SignatureOrigin(tool.Signature)
	for _, tc := range []struct {
		name     string
		bindings []SignatureBinding
		decl     *SignatureOrigin
		detail   string
	}{
		{"match", []SignatureBinding{binding}, nil, ""},
		{"declared", nil, &origin, ""},
		{"binding wins", []SignatureBinding{binding}, &unknown, ""},
		{"different position", []SignatureBinding{binding.At(RequestSignatureRef(1, 1))}, nil, `signature origin is not verified for target "gemini"`},
		{"unknown", nil, &unknown, `signature origin "unknown" is not accepted by target "gemini"`},
		{"foreign", []SignatureBinding{foreign}, &origin, `signature origin "interactions" is not accepted by target "gemini"`},
		{"stale", []SignatureBinding{stale}, &origin, `signature binding does not match this block`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, err := NewSignatureGate(origin, "gemini", tc.bindings, tc.decl)
			if err != nil {
				t.Fatal(err)
			}
			sig, loss := gate.Resolve(ref, tool, "messages[1].content[0]")
			if tc.detail == "" {
				if sig != tool.Signature || loss != nil {
					t.Error("rejected valid signature")
				}
			} else if sig != "" || loss == nil || *loss != (Loss{Path: "messages[1].content[0].signature", Field: "signature", Reason: LossUnmappedField, Detail: tc.detail}) {
				t.Error("incorrect rejection")
			}
			raw, err := json.Marshal([]any{binding, loss})
			if err != nil || strings.Contains(string(raw)+fmt.Sprintf("%+v %+v", binding, loss), tool.Signature) {
				t.Error("leaked credential")
			}
		})
	}
	for _, refs := range [][]SignatureBinding{{binding, binding}, {binding.At(ResponseSignatureRef(0))}, {binding.At(RequestSignatureRef(0, -1))}} {
		if _, err := NewSignatureGate(origin, "gemini", refs, nil); err == nil {
			t.Error("accepted invalid binding position")
		}
	}
}
