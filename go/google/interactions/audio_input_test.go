package interactions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func audioRequest(t *testing.T, content []ir.Block) *ir.Request {
	t.Helper()
	return &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Content: content}}}
}

func TestInputAudioOptInDecode(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","data":"QUJD","mime_type":"audio/OGG","channels":2,"sample_rate":16000},{"type":"text","text":"after"}]}`)

	// The default entry keeps the pre-audio loss and drops the audio item.
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages[0].Content) != 2 || len(losses) != 1 || losses[0].Path != "input[1]" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("default decode = %+v, losses = %+v", req.Messages, losses)
	}

	req, losses, err = DecodeRequestJSON(raw, WithInputAudio())
	if err != nil {
		t.Fatal(err)
	}
	content := req.Messages[0].Content
	if len(content) != 3 {
		t.Fatalf("content = %+v", content)
	}
	if _, ok := content[0].(ir.TextBlock); !ok {
		t.Fatalf("first block = %T", content[0])
	}
	audio, ok := content[1].(ir.AudioBlock)
	if !ok || audio.Source.Type != "inline" || audio.Source.MediaType != "audio/OGG" || audio.Source.Data != "QUJD" {
		t.Fatalf("audio = %+v", content[1])
	}
	if _, ok := content[2].(ir.TextBlock); !ok {
		t.Fatalf("third block = %T", content[2])
	}
	wantLosses := map[string]string{
		"input[1].channels":    "channels",
		"input[1].sample_rate": "sample_rate",
	}
	if len(losses) != len(wantLosses) {
		t.Fatalf("losses = %+v", losses)
	}
	for _, loss := range losses {
		if wantLosses[loss.Path] != loss.Field || loss.Reason != ir.LossUnmappedField {
			t.Fatalf("unexpected loss %+v", loss)
		}
	}

	// A single content item and a user_input step use the same mapping.
	single, singleLosses, err := DecodeRequestJSON(
		[]byte(`{"model":"m","input":{"type":"audio","data":"QQ==","mime_type":"audio/wav"}}`),
		WithInputAudio(),
	)
	if err != nil || len(singleLosses) != 0 {
		t.Fatalf("single = %v, losses = %+v", err, singleLosses)
	}
	if audio, ok := single.Messages[0].Content[0].(ir.AudioBlock); !ok || audio.Source.MediaType != "audio/wav" {
		t.Fatalf("single content = %+v", single.Messages[0].Content)
	}
	step, stepLosses, err := DecodeRequestJSON(
		[]byte(`{"model":"m","input":[{"type":"user_input","content":[{"type":"audio","data":"QQ==","mime_type":"audio/wav"}]}]}`),
		WithInputAudio(),
	)
	if err != nil || len(stepLosses) != 0 || len(step.Messages[0].Content) != 1 {
		t.Fatalf("step = %v, losses = %+v", err, stepLosses)
	}
	if _, ok := step.Messages[0].Content[0].(ir.AudioBlock); !ok {
		t.Fatalf("step content = %+v", step.Messages[0].Content)
	}
}

func TestInputAudioURIIsUnsupported(t *testing.T) {
	req, losses, err := DecodeRequestJSON(
		[]byte(`{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","uri":"https://example.test/a.wav","mime_type":"audio/wav","channels":2}]}`),
		WithInputAudio(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages[0].Content) != 1 || len(losses) != 1 ||
		losses[0].Path != "input[1]" || losses[0].Field != "type" ||
		losses[0].Reason != ir.LossUnsupportedSemantic || losses[0].Detail != audioUnsupportedDetail {
		t.Fatalf("content = %+v, losses = %+v", req.Messages[0].Content, losses)
	}
}

func TestInputAudioStructuralErrors(t *testing.T) {
	badItems := []string{
		`{"type":"audio"}`,
		`{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":"https://example.test/a"}`,
		`{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":null}`,
		`{"type":"audio","data":null,"mime_type":"audio/wav"}`,
		`{"type":"audio","data":"","mime_type":"audio/wav"}`,
		`{"type":"audio","data":5,"mime_type":"audio/wav"}`,
		`{"type":"audio","data":"QQ=="}`,
		`{"type":"audio","data":"QQ==","mime_type":""}`,
		`{"type":"audio","data":"QQ==","mime_type":5}`,
		`{"type":"audio","data":"QQ==","mime_type":"audio/"}`,
		`{"type":"audio","data":"QQ==","mime_type":"image/png"}`,
		`{"type":"audio","uri":5}`,
		`{"type":"audio","uri":""}`,
		`{"type":"audio","uri":"https://example.test/a","mime_type":"image/png"}`,
	}
	for _, item := range badItems {
		raw := []byte(`{"model":"m","input":[` + item + `]}`)
		if _, _, err := DecodeRequestJSON(raw, WithInputAudio()); err == nil {
			t.Fatalf("enabled decode accepted %s", item)
		}
	}
	// Without the option, the malformed payload is absorbed by the old loss.
	if _, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"type":"text","text":"hi"},{"type":"audio","data":5,"mime_type":"image/png"}]}`)); err != nil || len(losses) != 1 {
		t.Fatalf("default decode = %v, losses = %+v", err, losses)
	}
}

func TestInputAudioOutsideUserContentKeepsPlacementLoss(t *testing.T) {
	req, losses, err := DecodeRequestJSON(
		[]byte(`{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"model_output","content":[{"type":"audio","data":5,"uri":null}]}]}`),
		WithInputAudio(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 1 || len(losses) != 1 ||
		losses[0].Path != "input[1].content[0]" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("messages = %+v, losses = %+v", req.Messages, losses)
	}
	resp, respLosses, err := DecodeResponseJSON(
		[]byte(`{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"audio","data":5}]}]}`),
		WithInputAudio(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 0 || len(respLosses) != 1 || respLosses[0].Path != "steps[0].content[0]" {
		t.Fatalf("response = %+v, losses = %+v", resp.Content, respLosses)
	}
}

func TestInputAudioOptInEncode(t *testing.T) {
	inline := ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/ogg", Data: "QUJD"}}
	req := audioRequest(t, []ir.Block{
		ir.TextBlock{Text: "Listen"},
		inline,
		ir.TextBlock{Text: "after"},
	})
	raw, losses, err := EncodeRequestJSON(req, WithInputAudio())
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	text := string(raw)
	if !strings.Contains(text, `"type":"audio"`) ||
		!strings.Contains(text, `"mime_type":"audio/ogg"`) ||
		!strings.Contains(text, `"data":"QUJD"`) ||
		strings.Index(text, `"Listen"`) > strings.Index(text, `"audio"`) ||
		strings.Index(text, `"audio"`) > strings.Index(text, `"after"`) {
		t.Fatalf("wire = %s", text)
	}

	// The default entry keeps the pre-audio block loss.
	raw, losses, err = EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"audio"`) || len(losses) != 1 ||
		losses[0].Path != "messages[0].content[1]" || losses[0].Detail != "Interactions has no representation for this block" {
		t.Fatalf("default wire = %s, losses = %+v", raw, losses)
	}

	// A retained audio block audits its native annotations at its path.
	annotated := inline
	annotated.Native = []ir.NativeAnnotation{{Source: "future_provider", Kind: "marker", Value: "true"}}
	_, annotations, err := EncodeRequestJSON(audioRequest(t, []ir.Block{annotated}), WithInputAudio())
	if err != nil || len(annotations) != 1 ||
		annotations[0].Path != "messages[0].content[0].native[0]" || annotations[0].Field != "source" {
		t.Fatalf("native losses = %+v, err = %v", annotations, err)
	}
}

func TestInputAudioUnsupportedEncodeSources(t *testing.T) {
	req := audioRequest(t, []ir.Block{
		ir.TextBlock{Text: "Keep"},
		ir.AudioBlock{Source: ir.AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: "https://example.test/a", MediaType: "audio/ogg"}},
		ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "image/png", Data: "QQ=="}},
		ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav"}},
	})
	raw, losses, err := EncodeRequestJSON(req, WithInputAudio())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"audio"`) || len(losses) != 3 {
		t.Fatalf("wire = %s, losses = %+v", raw, losses)
	}
	for index, loss := range losses {
		if loss.Path != "messages[0].content["+string(rune('1'+index))+"]" ||
			loss.Field != "type" || loss.Reason != ir.LossUnsupportedSemantic ||
			loss.Detail != audioUnsupportedDetail {
			t.Fatalf("loss = %+v", loss)
		}
	}
}

func TestInputAudioEncodeToolResultAndAssistant(t *testing.T) {
	inline := ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}}
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"{}"`)},
			inline,
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "c", Content: []ir.Block{
				ir.TextBlock{Text: "a"},
				inline,
				ir.TextBlock{Text: "b"},
			}},
		}},
	}}
	raw, losses, err := EncodeRequestJSON(req, WithInputAudio())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"result":"ab"`) || len(losses) != 2 {
		t.Fatalf("wire = %s, losses = %+v", raw, losses)
	}
	wantPaths := map[string]bool{
		"messages[1].content[1]":            true,
		"messages[2].content[0].content[1]": true,
	}
	for _, loss := range losses {
		if !wantPaths[loss.Path] || loss.Field != "type" || loss.Detail != audioUnsupportedDetail {
			t.Fatalf("loss = %+v", loss)
		}
	}
	if _, _, err := EncodeRequestJSON(req); err == nil || !strings.Contains(err.Error(), "function result content must be text") {
		t.Fatalf("default tool result audio error = %v", err)
	}

	emptyResult := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"{}"`)}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "c", Content: []ir.Block{inline}}}},
	}}
	if _, _, err := EncodeRequestJSON(emptyResult, WithInputAudio()); err == nil {
		t.Fatal("expected an empty tool result structural error")
	}
}

func TestInputAudioStrictSchemaComposes(t *testing.T) {
	req := audioRequest(t, []ir.Block{
		ir.TextBlock{Text: "Listen"},
		ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}},
	})
	raw, losses, err := EncodeRequestJSONStrictSchema(req, WithInputAudio())
	if err != nil || len(losses) != 0 {
		t.Fatalf("strict = %s, losses = %+v, err = %v", raw, losses, err)
	}
	if !strings.Contains(string(raw), `"audio"`) {
		t.Fatalf("strict wire = %s", raw)
	}
}
