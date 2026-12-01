package responses

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestDecodeAudioRequiresExactlyOneSource(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio"}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,QQ==","file_id":"f"}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","audio_url":null}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","file_id":null}]}]}`,
	} {
		if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
			t.Fatalf("expected structural error for %s", body)
		}
	}
}

func TestDecodeAudioFunctionOutputParts(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"role":"user","content":"go"},{"type":"function_call","call_id":"f","name":"x","arguments":"{}"},{"type":"function_call_output","call_id":"f","output":[{"type":"input_audio","file_id":"audio_1"}]}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	result, ok := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if !ok || len(result.Content) != 1 {
		t.Fatalf("content = %#v", req.Messages[2].Content)
	}
	audio, ok := result.Content[0].(ir.AudioBlock)
	if !ok || audio.Source.Value != "audio_1" {
		t.Fatalf("audio = %#v", result.Content[0])
	}
}

func TestAudioFunctionOutputTypedRoundTrip(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "f", Name: "rec", Input: json.RawMessage(`"{}"`)}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "f", Content: []ir.Block{
			ir.TextBlock{Text: "keep"},
			ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}},
		}}}},
	}}
	wire, _, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := DecodeRequest(wire); err != nil {
		t.Fatalf("typed round trip: %v", err)
	}
}

func TestAudioFileReferenceMediaTypeLoss(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
		ir.AudioBlock{Source: ir.AudioSource{Type: "reference", Provider: "openai", ReferenceType: "file_id", Value: "f", MediaType: "audio/wav"}},
	}}}}
	_, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Field != "media_type" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestAudioFunctionOutputUnknownFieldLoss(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"role":"user","content":"go"},{"type":"function_call","call_id":"f","name":"x","arguments":"{}"},{"type":"function_call_output","call_id":"f","output":[{"type":"input_audio","file_id":"f","extra":true}]}]}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Field != "extra" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestAudioLossUsesOriginalIndexAfterToolResult(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "f", Name: "rec", Input: json.RawMessage(`"{}"`)}}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "f", Content: []ir.Block{ir.TextBlock{Text: "keep"}}},
			ir.AudioBlock{Source: ir.AudioSource{Type: "reference", Provider: "openai", ReferenceType: "file_id", Value: "fixture", MediaType: "audio/wav"}},
		}},
	}}
	_, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "messages[2].content[1]" || losses[0].Field != "media_type" {
		t.Fatalf("losses = %+v", losses)
	}
}
