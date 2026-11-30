package responses

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestDecodeAudioRequiresExactlyOneSource(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio"}]}]}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,QQ==","file_id":"f"}]}]}`,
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
