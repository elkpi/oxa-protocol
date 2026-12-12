package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
)

func TestDecodeAudioRequiresExactlyOneSource(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio"}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,QQ==","file_id":"f"}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","audio_url":null}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","file_id":null}]}]}`,
		// Nested official object combined with an extension source is ambiguous.
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"},"audio_url":"data:audio/wav;base64,QQ=="}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"},"file_id":"f"}]}]}`,
		// A present but null/typed-wrong nested object is a structural error.
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":null}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"format":"wav"}}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ=="}}]}]}`,
	} {
		if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
			t.Fatalf("expected structural error for %s", body)
		}
	}
}

func TestDecodeAudioNestedShape(t *testing.T) {
	cases := []struct {
		body  string
		media string
	}{
		{`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJD","format":"wav"}}]}]}`, "audio/wav"},
		{`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJD","format":"mp3"}}]}]}`, "audio/mpeg"},
	}
	for _, c := range cases {
		req, losses, err := DecodeRequestJSON([]byte(c.body))
		if err != nil {
			t.Fatalf("decode %s: %v", c.body, err)
		}
		if len(losses) != 0 {
			t.Fatalf("losses = %+v", losses)
		}
		audio, ok := req.Messages[0].Content[0].(ir.AudioBlock)
		if !ok || audio.Source.Type != "inline" || audio.Source.MediaType != c.media || audio.Source.Data != "QUJD" {
			t.Fatalf("audio = %#v", req.Messages[0].Content[0])
		}
	}

	// Unsupported nested format is a whole-block unsupported-semantic loss.
	req, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"go"},{"type":"input_audio","input_audio":{"data":"QUJD","format":"ogg"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages[0].Content) != 1 || len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("content = %#v losses = %+v", req.Messages[0].Content, losses)
	}
}

func TestAudioChatAndResponsesDecodeSameBlock(t *testing.T) {
	chatBody := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJD","format":"wav"}}]}]}`)
	chatReq, _, err := chatcompletions.DecodeRequestJSON(chatBody)
	if err != nil {
		t.Fatal(err)
	}
	chatAudio := chatReq.Messages[0].Content[0].(ir.AudioBlock)

	respBody := []byte(`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QUJD","format":"wav"}}]}]}`)
	respReq, _, err := DecodeRequestJSON(respBody)
	if err != nil {
		t.Fatal(err)
	}
	respAudio := respReq.Messages[0].Content[0].(ir.AudioBlock)

	if chatAudio.Source != respAudio.Source {
		t.Fatalf("chat %#v != responses %#v", chatAudio.Source, respAudio.Source)
	}
}

func chatAudioRequest(t *testing.T) *ir.Request {
	t.Helper()
	chatBody := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"input_text","text":"Listen"},{"type":"input_audio","input_audio":{"data":"QUJD","format":"mp3"}}]}]}`)
	chatReq, _, err := chatcompletions.DecodeRequestJSON(chatBody)
	if err != nil {
		t.Fatal(err)
	}
	return chatReq
}

func encodeRequestJSON(t *testing.T, req *ir.Request, opts ...Option) string {
	t.Helper()
	wire, _, err := EncodeRequest(req, opts...)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// Encoding is unchanged by default: inline audio stays a data URL
// (spec/19 N-AUD-2).
func TestAudioChatToResponsesEncodesDataURLByDefault(t *testing.T) {
	out := encodeRequestJSON(t, chatAudioRequest(t))
	if !strings.Contains(out, `"audio_url":"data:audio/mpeg;base64,QUJD"`) {
		t.Fatalf("expected the default data URL audio shape, got %s", out)
	}
	if strings.Contains(out, `"input_audio":`) {
		t.Fatalf("expected no nested input_audio object, got %s", out)
	}
}

// official_audio_output opts a plain wav/mp3 block into the nested object.
func TestAudioChatToResponsesEncodesNestedWithOfficialAudioOutput(t *testing.T) {
	out := encodeRequestJSON(t, chatAudioRequest(t), WithOfficialAudioOutput())
	if !strings.Contains(out, `"input_audio":{"data":"QUJD","format":"mp3"}`) {
		t.Fatalf("expected the nested audio shape, got %s", out)
	}
	if strings.Contains(out, "audio_url") {
		t.Fatalf("expected no audio_url, got %s", out)
	}
}

// The option applies to every audio position, including tool results; other
// inline MIME and file references keep their existing shapes.
func TestAudioOfficialAudioOutputCoversToolResults(t *testing.T) {
	inline := func(media string) ir.AudioBlock {
		return ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: media, Data: "QQ=="}}
	}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "f", Name: "rec", Input: json.RawMessage(`"{}"`)},
			ir.CustomToolUseBlock{ID: "c", Name: "run", Input: json.RawMessage(`"play"`)},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "f", Content: []ir.Block{ir.TextBlock{Text: "keep"}, inline("audio/wav")}},
			ir.CustomToolResultBlock{ToolUseID: "c", Output: ir.CustomToolOutput{Content: []ir.Block{inline("audio/ogg"), inline("audio/wav; rate=2"), inline("audio/mp3")}}},
		}},
	}}
	out := encodeRequestJSON(t, req, WithOfficialAudioOutput())
	var wire struct {
		Input []struct {
			Type   string `json:"type"`
			Output any    `json:"output"`
		} `json:"input"`
	}
	if err := json.Unmarshal([]byte(out), &wire); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"function_call_output": []any{
			map[string]any{"type": "input_text", "text": "keep"},
			map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": "QQ==", "format": "wav"}},
		},
		"custom_tool_call_output": []any{
			map[string]any{"type": "input_audio", "audio_url": "data:audio/ogg;base64,QQ=="},
			map[string]any{"type": "input_audio", "audio_url": "data:audio/wav;rate=2;base64,QQ=="},
			map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": "QQ==", "format": "mp3"}},
		},
	}
	seen := map[string]bool{}
	for _, item := range wire.Input {
		if expected, ok := want[item.Type]; ok {
			seen[item.Type] = true
			got, _ := json.Marshal(item.Output)
			exp, _ := json.Marshal(expected)
			if string(got) != string(exp) {
				t.Fatalf("%s output = %s, want %s", item.Type, got, exp)
			}
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("missing tool outputs in %s", out)
	}
}

// Audio at a position that is not a request audio input is dropped with its
// loss; its payload is not validated (spec/19 N-AUD-2).
func TestAudioInAssistantHistoryDropsWithoutValidatingPayload(t *testing.T) {
	for _, source := range []string{
		`"input_audio":42`, `"input_audio":null`, `"input_audio":["QQ==","wav"]`, `"input_audio":{"data":"QQ==","format":"wav"}`,
		`"audio_url":42`, `"audio_url":null`, `"file_id":42`, `"file_id":null`,
	} {
		raw := []byte(`{"model":"m","input":[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"output_text","text":"keep"},{"type":"input_audio",` + source + `}]}]}`)
		req, losses, err := DecodeRequestJSON(raw)
		if err != nil {
			t.Fatalf("%s: decode failed: %v", source, err)
		}
		text, ok := req.Messages[1].Content[0].(ir.TextBlock)
		if len(req.Messages[1].Content) != 1 || !ok || text.Text != "keep" {
			t.Fatalf("%s: content = %#v", source, req.Messages[1].Content)
		}
		if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic || losses[0].Path != "input[1].content[1]" {
			t.Fatalf("%s: losses = %+v", source, losses)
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

// A typed request encoded with the option decodes back without a JSON round
// trip: the nested member itself marks the source as present.
func TestAudioOfficialAudioOutputTypedRoundTrip(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "f", Name: "rec", Input: json.RawMessage(`"{}"`)}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "f", Content: []ir.Block{
			ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/mpeg", Data: "QUJD"}},
		}}}},
	}}
	wire, _, err := EncodeRequest(req, WithOfficialAudioOutput())
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("typed round trip: %v", err)
	}
	first, ok := decoded.Messages[0].Content[0].(ir.AudioBlock)
	if !ok || first.Source.MediaType != "audio/wav" || first.Source.Data != "QQ==" {
		t.Fatalf("user audio = %#v", decoded.Messages[0].Content[0])
	}
	result, ok := decoded.Messages[2].Content[0].(ir.ToolResultBlock)
	if !ok || len(result.Content) != 1 {
		t.Fatalf("tool result = %#v", decoded.Messages[2].Content)
	}
	toolAudio, ok := result.Content[0].(ir.AudioBlock)
	if !ok || toolAudio.Source.MediaType != "audio/mpeg" {
		t.Fatalf("tool audio = %#v", result.Content[0])
	}
}
