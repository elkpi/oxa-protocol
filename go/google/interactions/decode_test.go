package interactions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

func TestToolChoiceObjectRequiresAllowedTools(t *testing.T) {
	if _, _, err := DecodeRequestJSON([]byte(`{"model":"m","input":"hi","generation_config":{"tool_choice":{"disable":true}}}`)); err == nil {
		t.Fatal("expected a structural error for a tool_choice object without allowed_tools")
	}
	_, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":"hi","generation_config":{"tool_choice":{"allowed_tools":[{"name":"f"}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossDegraded || losses[0].Path != "generation_config.tool_choice" {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestToolHistoryRoundTrips(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Weather?"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "fc_1", Name: "weather", Input: []byte(`"{\"city\":\"Paris\"}"`)},
			ir.TextBlock{Text: "Checking."},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "fc_1", Content: []ir.Block{ir.TextBlock{Text: "18 C"}}},
		}},
	}}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := DecodeRequestJSON(wire)
	if err != nil {
		t.Fatalf("round trip decode failed: %v (wire=%s)", err, wire)
	}
	if len(got.Messages) != 3 {
		t.Fatalf("messages = %+v", got.Messages)
	}
	assistant := got.Messages[1]
	if len(assistant.Content) != 2 {
		t.Fatalf("assistant content = %+v", assistant.Content)
	}
	if _, ok := assistant.Content[0].(ir.ToolUseBlock); !ok {
		t.Fatalf("expected tool_use first: %+v", assistant.Content)
	}
	if _, ok := assistant.Content[1].(ir.TextBlock); !ok {
		t.Fatalf("expected text second: %+v", assistant.Content)
	}
}

func TestToolResultConcatenatesTextBlocks(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Weather?"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "fc_1", Name: "weather", Input: []byte(`"{}"`)}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "fc_1", Content: []ir.Block{
			ir.TextBlock{Text: "18 "}, ir.TextBlock{Text: "C"},
		}}}},
	}}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"result":"18 C"`) {
		t.Fatalf("tool result was not concatenated: %s", wire)
	}
	req.Messages[2].Content[0] = ir.ToolResultBlock{ToolUseID: "fc_1", Content: []ir.Block{ir.ImageBlock{MediaType: "image/png", Data: "QQ=="}}}
	if _, _, err := EncodeRequestJSON(req); err == nil {
		t.Fatal("expected a structural error for non-text tool result content")
	}
}

func TestInterleavedResultsRoundTrip(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Run both"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "a", Name: "f", Input: []byte(`"{}"`)},
			ir.ToolUseBlock{ID: "b", Name: "g", Input: []byte(`"{}"`)},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "a", Content: []ir.Block{ir.TextBlock{Text: "1"}}},
			ir.TextBlock{Text: "combined"},
			ir.ToolResultBlock{ToolUseID: "b", Content: []ir.Block{ir.TextBlock{Text: "2"}}},
		}},
	}}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := DecodeRequestJSON(wire)
	if err != nil {
		t.Fatalf("round trip decode failed: %v (wire=%s)", err, wire)
	}
	user := got.Messages[len(got.Messages)-1]
	if len(user.Content) != 3 {
		t.Fatalf("user content = %+v", user.Content)
	}
	if _, ok := user.Content[1].(ir.TextBlock); !ok {
		t.Fatalf("expected interleaved text in the middle: %+v", user.Content)
	}
}

func TestToolCallTextRunAndThoughtRoundTrip(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Weather?"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "fc_1", Name: "weather", Input: []byte(`"{}"`)},
			ir.TextBlock{Text: "Checking."},
			ir.TextBlock{Text: "Still checking."},
			ir.ThinkingBlock{Thinking: "Hmm"},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "fc_1", Content: []ir.Block{ir.TextBlock{Text: "18 C"}}},
		}},
	}}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := DecodeRequestJSON(wire)
	if err != nil {
		t.Fatalf("round trip decode failed: %v (wire=%s)", err, wire)
	}
	assistant := got.Messages[1]
	if len(assistant.Content) != 4 {
		t.Fatalf("assistant content = %+v", assistant.Content)
	}
	if _, ok := assistant.Content[0].(ir.ToolUseBlock); !ok {
		t.Fatalf("expected tool_use first: %+v", assistant.Content)
	}
	for i := 1; i < 3; i++ {
		if _, ok := assistant.Content[i].(ir.TextBlock); !ok {
			t.Fatalf("expected text at %d: %+v", i, assistant.Content)
		}
	}
	if _, ok := assistant.Content[3].(ir.ThinkingBlock); !ok {
		t.Fatalf("expected thinking last: %+v", assistant.Content)
	}
}

func TestResponseMediaIsDroppedWithLoss(t *testing.T) {
	raw := []byte(`{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"chart"},{"type":"image","mime_type":"image/png","data":"AA=="},{"type":"document","mime_type":"application/pdf","data":"AA=="}]}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("content = %+v", resp.Content)
	}
	if len(losses) != 2 {
		t.Fatalf("losses = %+v", losses)
	}
	if _, _, err := EncodeResponseJSON(resp); err != nil {
		t.Fatalf("re-encode failed: %v", err)
	}
}

func TestCompletionEmptyIDIsRejected(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"id":"","status":"completed"}}`)); err == nil {
		t.Fatal("expected a structural error for an empty completion id")
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"id":null,"status":"completed"}}`)); err != nil {
		t.Fatalf("a null completion id should be accepted: %v", err)
	}
}

func TestSchemaRoundTripCarriesValue(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","title":"Test"}}],"response_format":{"type":"text","mime_type":"application/json","schema":{"type":"object"}}}`)
	req, _, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := DecodeRequestJSON(wire)
	if err != nil {
		t.Fatalf("schema round trip failed: %v (wire=%s)", err, wire)
	}
	if got.Tools[0].Name != "f" || got.Params.ResponseFormat == nil || got.Params.ResponseFormat.Type != ir.ResponseFormatJSONSchema {
		t.Fatalf("schema round trip lost tools or format: %+v", got)
	}
}

func TestObjectFunctionResultIsStructuralError(t *testing.T) {
	raw := []byte(`{
		"model":"m",
		"input":[
			{"type":"user_input","content":[{"type":"text","text":"Weather?"}]},
			{"type":"function_call","id":"fc_1","name":"weather","arguments":{}},
			{"type":"function_result","call_id":"fc_1","result":{"temp":"18 C"}}
		]
	}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err == nil {
		t.Fatal("expected a structural error")
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestFunctionArgumentsPreserveRawJSONOnEncode(t *testing.T) {
	arguments := `{ "city": "P\u0061ris", "n": 1e+01 }`
	call := `{"type":"function_call","id":"c1","name":"weather","arguments":` + arguments + `}`
	requestRaw := []byte(`{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},` + call + `,{"type":"function_result","call_id":"c1","result":"ok"}]}`)
	responseRaw := []byte(`{"id":"r","model":"m","status":"requires_action","steps":[` + call + `]}`)
	request, _, err := DecodeRequestJSON(requestRaw)
	if err != nil {
		t.Fatal(err)
	}
	response, _, err := DecodeResponseJSON(responseRaw)
	if err != nil {
		t.Fatal(err)
	}
	for name, encode := range map[string]func() ([]byte, error){
		"request":  func() ([]byte, error) { raw, _, err := EncodeRequestJSON(request); return raw, err },
		"response": func() ([]byte, error) { raw, _, err := EncodeResponseJSON(response); return raw, err },
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := encode()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), arguments) {
				t.Fatalf("tool arguments lost their source bytes: %s", raw)
			}
		})
	}
}

func TestFunctionToolRequiresParameters(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","tools":[{"type":"function","name":"f"}]}`)
	if _, _, err := DecodeRequestJSON(raw); err == nil {
		t.Fatal("expected a structural error for missing parameters")
	}
}

func TestEmptyThoughtIsEncodeErrorNotPanic(t *testing.T) {
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{ir.ThinkingBlock{}}}},
	}
	if _, _, err := EncodeRequestJSON(req); err == nil {
		t.Fatal("expected an encode error for an empty thought block")
	}
}

func TestMaxTokensResponseIsNotIncomplete(t *testing.T) {
	resp := &ir.Response{ID: "resp_1", Model: "m", StopReason: ir.StopMaxTokens}
	_, _, err := EncodeResponseJSON(resp)
	if err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("error = %v", err)
	}
}

func TestMalformedFieldTypesAreStructuralErrors(t *testing.T) {
	cases := map[string]string{
		"system_instruction null":        `{"model":"m","input":"hi","system_instruction":null}`,
		"tools null":                     `{"model":"m","input":"hi","tools":null}`,
		"tools not an array":             `{"model":"m","input":"hi","tools":{}}`,
		"tools item not an object":       `{"model":"m","input":"hi","tools":[5]}`,
		"generation_config null":         `{"model":"m","input":"hi","generation_config":null}`,
		"temperature string":             `{"model":"m","input":"hi","generation_config":{"temperature":"0.5"}}`,
		"temperature null":               `{"model":"m","input":"hi","generation_config":{"temperature":null}}`,
		"top_p bool":                     `{"model":"m","input":"hi","generation_config":{"top_p":true}}`,
		"max_output_tokens float":        `{"model":"m","input":"hi","generation_config":{"max_output_tokens":1.7}}`,
		"max_output_tokens string":       `{"model":"m","input":"hi","generation_config":{"max_output_tokens":"64"}}`,
		"max_output_tokens null":         `{"model":"m","input":"hi","generation_config":{"max_output_tokens":null}}`,
		"stop_sequences string":          `{"model":"m","input":"hi","generation_config":{"stop_sequences":"END"}}`,
		"stop_sequences null":            `{"model":"m","input":"hi","generation_config":{"stop_sequences":null}}`,
		"stop_sequences non-string item": `{"model":"m","input":"hi","generation_config":{"stop_sequences":[5]}}`,
		"stop_sequences null item":       `{"model":"m","input":"hi","generation_config":{"stop_sequences":[null]}}`,
		"text without text":              `{"model":"m","input":[{"type":"text"}]}`,
		"text null":                      `{"model":"m","input":[{"type":"text","text":null}]}`,
		"tool_choice null":               `{"model":"m","input":"hi","generation_config":{"tool_choice":null}}`,
		"tool_choice number":             `{"model":"m","input":"hi","generation_config":{"tool_choice":5}}`,
		"response_format null":           `{"model":"m","input":"hi","response_format":null}`,
		"schema null":                    `{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":null}}`,
		"schema number":                  `{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":5}}`,
		"thought signature number":       `{"model":"m","input":[{"type":"thought","summary":[{"type":"text","text":"t"}],"signature":5}]}`,
		"is_error string":                `{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":"false"}]}`,
		"is_error null":                  `{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":null}]}`,
	}
	for name, wire := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := DecodeRequestJSON([]byte(wire)); err == nil {
				t.Fatalf("expected a structural error for %s", wire)
			}
		})
	}
}

func TestMalformedUsageTypesAreStructuralErrors(t *testing.T) {
	cases := map[string]string{
		"usage not an object": `{"id":"r","model":"m","status":"completed","usage":[1,2]}`,
		"input tokens string": `{"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":"3"}}`,
		"output tokens float": `{"id":"r","model":"m","status":"completed","usage":{"total_output_tokens":1.7}}`,
		"input tokens null":   `{"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":null}}`,
		"usage null":          `{"id":"r","model":"m","status":"completed","usage":null}`,
	}
	for name, wire := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := DecodeResponseJSON([]byte(wire)); err == nil {
				t.Fatalf("expected a structural error for %s", wire)
			}
		})
	}
}

func TestUnknownTopLevelKeysFollowSourceOrder(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","zz":1,"aa":2,"mm":3}`)
	var first string
	for i := 0; i < 20; i++ {
		_, losses, err := DecodeRequestJSON(raw)
		if err != nil {
			t.Fatal(err)
		}
		var fields []string
		for _, loss := range losses {
			if loss.Reason == ir.LossUnmappedField {
				fields = append(fields, loss.Field)
			}
		}
		order := strings.Join(fields, ",")
		if i == 0 {
			first = order
			continue
		}
		if order != first {
			t.Fatalf("loss order changed: %q vs %q", first, order)
		}
	}
	if first != "zz,aa,mm" {
		t.Fatalf("unexpected loss order: %q", first)
	}
}

func TestNestedUnknownFieldsAreAuditedInSourceOrder(t *testing.T) {
	raw := []byte(`{"model":"m","input":{"type":"text","text":"hi","new_field":2},"z":1,"a":3}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, loss := range losses {
		if loss.Reason == ir.LossUnmappedField {
			paths = append(paths, loss.Path)
		}
	}
	want := []string{"input.new_field", "z", "a"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestEncodeValidatesToolsAndToolUse(t *testing.T) {
	user := []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}}
	cases := map[string]*ir.Request{
		"tool without schema":    {Model: "m", Messages: user, Tools: []ir.Tool{{Name: "f", Type: ir.ToolTypeFunction}}},
		"tool schema not object": {Model: "m", Messages: user, Tools: []ir.Tool{{Name: "f", Type: ir.ToolTypeFunction, InputSchema: []byte(`[]`)}}},
		"tool name empty":        {Model: "m", Messages: user, Tools: []ir.Tool{{Type: ir.ToolTypeFunction, InputSchema: []byte(`{}`)}}},
		"tool_use empty id":      {Model: "m", Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{Name: "f", Input: []byte(`"{}"`)}}}}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := EncodeRequestJSON(req); err == nil {
				t.Fatal("expected an encode error")
			}
		})
	}
}

func TestUnmappedUsageDetailsReportLossesOnEncode(t *testing.T) {
	one := int64(1)
	_, losses, err := EncodeResponseJSON(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Usage: ir.Usage{InputTokens: 1, OutputTokens: 2, CacheReadInputTokens: &one, CacheCreationInputTokens: &one,
			InputTokensDetails: &ir.InputTokensDetails{CachedTokens: &one}}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"usage.cache_read_input_tokens": false, "usage.cache_creation_input_tokens": false, "usage.cached_tokens": false}
	for _, loss := range losses {
		if _, ok := want[loss.Path]; ok {
			want[loss.Path] = true
		}
	}
	for path, seen := range want {
		if !seen {
			t.Errorf("missing loss at %s", path)
		}
	}
}

func TestEncodeMediaReferencesAreLosses(t *testing.T) {
	user := func(blocks ...ir.Block) []ir.Message {
		return []ir.Message{{Role: ir.RoleUser, Content: blocks}}
	}
	cases := map[string][]ir.Message{
		"url image":        user(ir.TextBlock{Text: "hi"}, ir.ImageBlock{URL: "https://example.invalid/p.png"}),
		"url document":     user(ir.TextBlock{Text: "hi"}, ir.DocumentBlock{URL: "https://example.invalid/d.pdf"}),
		"file_id document": user(ir.TextBlock{Text: "hi"}, ir.DocumentBlock{FileID: "files/abc"}),
	}
	for name, messages := range cases {
		t.Run(name, func(t *testing.T) {
			raw, losses, err := EncodeRequestJSON(&ir.Request{Model: "m", Messages: messages})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic || losses[0].Path != "messages[0].content[1]" {
				t.Fatalf("losses = %+v", losses)
			}
			if !strings.Contains(string(raw), `"text":"hi"`) || strings.Contains(string(raw), "image") || strings.Contains(string(raw), "document") {
				t.Fatalf("unexpected wire: %s", raw)
			}
		})
	}
}

func TestEncodeDropsBlockSignatureWithLoss(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.TextBlock{Text: "x", Signature: "SIG"}}},
	}}
	raw, losses, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField || losses[0].Path != "messages[1].content[0]" {
		t.Fatalf("request losses = %+v", losses)
	}
	if strings.Contains(string(raw), "SIG") {
		t.Fatalf("signature leaked: %s", raw)
	}
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{ir.TextBlock{Text: "x", Signature: "SIG"}}}
	raw, losses, err = EncodeResponseJSON(resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "signature" || losses[0].Path != "content[0]" {
		t.Fatalf("response losses = %+v", losses)
	}
	if strings.Contains(string(raw), "SIG") {
		t.Fatalf("signature leaked: %s", raw)
	}
}

func TestEncodeResponseStatusMatchesRetainedCalls(t *testing.T) {
	tool := ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"{}"`)}
	custom := ir.CustomToolUseBlock{ID: "c", Name: "f", Input: []byte(`"x"`)}
	cases := map[string]*ir.Response{
		"tool_use without call": {ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{custom}},
		"end_turn with call":    {ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{tool}},
	}
	for name, resp := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := EncodeResponseJSON(resp); err == nil {
				t.Fatal("expected a structural error")
			}
		})
	}
	if _, _, err := EncodeResponseJSON(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{tool}}); err != nil {
		t.Fatalf("valid tool_use response rejected: %v", err)
	}
}

func TestStaleToolResultAcrossTurnsIsRejected(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"first"},{"type":"model_output","content":[{"type":"text","text":"done"}]},{"type":"function_result","call_id":"c","result":"stale"}]}`)
	if _, _, err := DecodeRequestJSON(raw); err == nil {
		t.Fatal("expected a structural error for a stale tool result")
	}
}

func TestMediaOnlyRequestIsStructuralError(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.ImageBlock{URL: "https://example.invalid/p.png"}}}}}
	if _, _, err := EncodeRequestJSON(req); err == nil {
		t.Fatal("expected an error when only unsupported media remains")
	}
}

func TestDuplicateCallIdsAreRejected(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_call","id":"c","name":"g","arguments":{}},{"type":"function_result","call_id":"c","result":"1"},{"type":"function_result","call_id":"c","result":"2"}]}`)
	if _, _, err := DecodeRequestJSON(raw); err == nil {
		t.Fatal("expected a structural error for duplicate call ids")
	}
}

func TestAnnotationsNullReportsLoss(t *testing.T) {
	_, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"type":"text","text":"hi","annotations":null}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "input[0].annotations" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestResponseStepAndFormatUnknownMembersAreAudited(t *testing.T) {
	_, losses, err := DecodeResponseJSON([]byte(`{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"hi"}],"future":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "steps[0].future" {
		t.Fatalf("response step losses = %+v", losses)
	}
	_, losses, err = DecodeRequestJSON([]byte(`{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"text/plain","future":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "response_format.future" {
		t.Fatalf("response_format losses = %+v", losses)
	}
}

func TestDecodeMediaFieldsFollowNIX4(t *testing.T) {
	for _, item := range []string{
		`{"type":"image","data":"QQ==","mime_type":"image/png","uri":""}`,
		`{"type":"image","data":"QQ==","mime_type":"image/png","uri":5}`,
		`{"type":"document","data":"","mime_type":"application/pdf"}`,
		`{"type":"document","data":"QQ==","mime_type":5}`,
		`{"type":"document","data":5,"mime_type":"application/pdf"}`,
	} {
		req, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"type":"text","text":"hi"},` + item + `]}`))
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", item, err)
		}
		if len(req.Messages[0].Content) != 1 || len(losses) != 1 ||
			losses[0].Path != "input[1]" || losses[0].Field != "type" || losses[0].Reason != ir.LossUnsupportedSemantic {
			t.Fatalf("%s: content = %+v, losses = %+v", item, req.Messages[0].Content, losses)
		}
	}
	for _, item := range []string{
		`{"type":"image","data":"","mime_type":"image/png"}`,
		`{"type":"image","data":"QQ==","mime_type":""}`,
	} {
		if _, _, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"type":"text","text":"hi"},` + item + `]}`)); err == nil {
			t.Fatalf("%s: expected a structural error", item)
		}
	}
}

func TestDroppedSummaryEntryAbsorbsMembers(t *testing.T) {
	_, losses, err := DecodeRequestJSON([]byte(`{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},{"type":"thought","summary":[{"type":"image","data":"AAA","future":1}],"signature":"S"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("a dropped summary entry must absorb its members: %+v", losses)
	}
}

func TestDroppedStepIsTransparentToJoining(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"future_step"},{"type":"model_output","content":[{"type":"text","text":"check"}]},{"type":"function_result","call_id":"c","result":"ok"}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(req.Messages) != 3 {
		t.Fatalf("messages = %+v", req.Messages)
	}
	if len(req.Messages[1].Content) != 2 {
		t.Fatalf("assistant content = %+v", req.Messages[1].Content)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestAssistantFirstInputIsStructuralError(t *testing.T) {
	for _, raw := range []string{
		`{"model":"m","input":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}]}`,
		`{"model":"m","input":{"type":"future_step"}}`,
	} {
		if _, _, err := DecodeRequestJSON([]byte(raw)); err == nil {
			t.Fatalf("expected a structural error for %s", raw)
		}
	}
}

func TestEncoderRejectsAssistantFirstAndArraySchema(t *testing.T) {
	assistantFirst := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{ir.TextBlock{Text: "x"}}}}}
	if _, _, err := EncodeRequestJSON(assistantFirst); err == nil {
		t.Fatal("expected an encode error for an assistant-first request")
	}
	arraySchema := &ir.Request{Model: "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		Params:   ir.Params{ResponseFormat: &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: []byte(`[]`)}},
	}
	if _, _, err := EncodeRequestJSON(arraySchema); err == nil {
		t.Fatal("expected an encode error for a non-object response-format schema")
	}
}

func TestEncoderRejectsRequestThatBecomesAssistantFirstAfterDropping(t *testing.T) {
	req := &ir.Request{Model: "m", Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.ImageBlock{URL: "https://example.invalid/p.png"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{ir.TextBlock{Text: "summary"}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "next"}}},
	}}
	if _, _, err := EncodeRequestJSON(req); err == nil {
		t.Fatal("expected an encode error when dropping the leading user message yields an assistant-first request")
	}
}

func TestModelMapAppliesOnBothDirections(t *testing.T) {
	req, _, err := DecodeRequestJSON([]byte(`{"model":"in","input":"hi"}`), WithModelMap(modelmap.Table{"in": "ir"}))
	if err != nil {
		t.Fatal(err)
	}
	if req.Model != "ir" {
		t.Fatalf("decode model = %q", req.Model)
	}
	wire, _, err := EncodeRequestJSON(req, WithModelMap(modelmap.Table{"ir": "out"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"model":"out"`) {
		t.Fatalf("encode model not mapped: %s", wire)
	}
	d := NewStreamDecoder(WithModelMap(modelmap.Table{"in": "ir"}))
	events, err := d.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"in"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if start, ok := events[0].(ir.MessageStart); !ok || start.Model != "ir" {
		t.Fatalf("stream decode events = %+v", events)
	}
	e := NewStreamEncoder(WithModelMap(modelmap.Table{"ir": "out"}))
	encoded, _, err := e.Apply(ir.MessageStart{ID: "r", Model: "ir"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded[0]), `"model":"out"`) {
		t.Fatalf("stream encode model not mapped: %s", encoded[0])
	}
}

func TestDisableParallelNativeOmissionIsNotDuplicated(t *testing.T) {
	disabled := true
	base := &ir.Request{
		Model:      "m",
		Messages:   []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "hi"}}}},
		ToolChoice: &ir.ToolChoice{Mode: ir.ToolChoiceAuto, DisableParallel: &disabled},
		Native: []ir.NativeAnnotation{{
			Source: "anthropic", Kind: "disable_parallel_tool_use", Value: `"true"`,
			Omission: &ir.NativeOmission{Field: "disable_parallel_tool_use", Reason: ir.LossUnmappedField},
		}},
	}
	_, losses, err := EncodeRequestJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, l := range losses {
		if l.Field == "disable_parallel" || l.Field == "disable_parallel_tool_use" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one parallel-tool loss, got %d: %+v", count, losses)
	}
	base.ToolChoice = &ir.ToolChoice{Mode: ir.ToolChoiceAuto}
	if _, losses, err = EncodeRequestJSON(base); err != nil {
		t.Fatal(err)
	}
	count = 0
	for _, l := range losses {
		if l.Field == "disable_parallel" || l.Field == "disable_parallel_tool_use" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("native-only omission must report one loss, got %d: %+v", count, losses)
	}
}

func TestResponseLogprobsReportsLoss(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{
		ir.TextBlock{Text: "x", Logprobs: `[{"token":"x","logprob":-1}]`},
	}}
	wire, losses, err := EncodeResponseJSON(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"text":"x"`) {
		t.Fatalf("text was not preserved: %s", wire)
	}
	found := false
	for _, l := range losses {
		if l.Path == "content[0]" && l.Field == "logprobs" && l.Reason == ir.LossUnmappedField {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a logprobs loss: %+v", losses)
	}
}
