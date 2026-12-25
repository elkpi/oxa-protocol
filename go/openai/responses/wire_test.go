package responses

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

func ptr[T any](v T) *T { return &v }

func TestGenericWireJSONPreservesTextFormatType(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{"text":{"format":{"type":"json_schema","name":"x","schema":{}}}}`), &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire.Text.Format.(map[string]any); !ok {
		t.Fatalf("expected generic text.format map, got %T", wire.Text.Format)
	}
}

func TestDecodeRequestJSONReportsPresentFalseUnknownField(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","store":false}`)
	got, losses, err := DecodeRequestJSON(raw)
	if err != nil || got == nil || len(got.Messages) != 1 {
		t.Fatalf("DecodeRequestJSON: request=%+v err=%v", got, err)
	}
	if len(losses) != 1 || losses[0].Path != "store" || losses[0].Field != "store" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %#v, want one unmapped-field for present store:false", losses)
	}
}

func TestDecodeRequestLiteralRootKeyKeepsSourceOrder(t *testing.T) {
	cases := []struct {
		raw  string
		want []struct{ path, field string }
	}{
		{
			raw: `{"input[0].content[1]":false,"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"go","earlier":true},{"type":"input_audio","audio_url":"https://example.test/clip"}]}]}`,
			want: []struct{ path, field string }{
				{"input[0].content[1]", "input[0].content[1]"},
				{"input[0].content[0].earlier", "earlier"},
				{"input[0].content[1]", "type"},
			},
		},
		{
			raw: `{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"go","earlier":true},{"type":"input_audio","audio_url":"https://example.test/clip"}]}],"after":true,"input[0].content[1]":false}`,
			want: []struct{ path, field string }{
				{"input[0].content[0].earlier", "earlier"},
				{"input[0].content[1]", "type"},
				{"after", "after"},
				{"input[0].content[1]", "input[0].content[1]"},
			},
		},
	}
	for _, tc := range cases {
		_, losses, err := DecodeRequestJSON([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		if len(losses) != len(tc.want) {
			t.Fatalf("losses = %+v", losses)
		}
		for i := range tc.want {
			if losses[i].Path != tc.want[i].path || losses[i].Field != tc.want[i].field {
				t.Fatalf("losses = %+v", losses)
			}
		}
	}
}

func TestDecodeRequestJSONPreservesSourceOrderForUnknownFieldLosses(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","store":false,"previous_response_id":"resp_1"}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	if len(losses) != 2 || losses[0].Path != "store" || losses[1].Path != "previous_response_id" {
		t.Fatalf("losses = %#v, want store then previous_response_id", losses)
	}
}

func TestDecodeResponseJSONReportsUnknownFields(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		path string
	}{
		{
			name: "top-level null value",
			raw:  `{"id":"resp_1","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi"}]}],"unknown_extension":null}`,
			path: "unknown_extension",
		},
		{
			name: "nested false value",
			raw:  `{"id":"resp_1","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi","unknown_extension":false}]}]}`,
			path: "output[0].content[0].unknown_extension",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp, losses, err := DecodeResponseJSON([]byte(test.raw))
			if err != nil || resp == nil || len(resp.Content) != 1 {
				t.Fatalf("DecodeResponseJSON: response=%+v err=%v", resp, err)
			}
			if len(losses) != 1 || losses[0].Path != test.path || losses[0].Field != "unknown_extension" || losses[0].Reason != ir.LossUnmappedField {
				t.Fatalf("losses = %#v, want one unmapped-field at %q", losses, test.path)
			}
		})
	}
}

func TestTextFormat(t *testing.T) {
	strict := true
	wire := &Request{
		Model: "gpt-4o",
		Input: Input{Text: ptr("Hello")},
		Text: &TextParams{
			Format: &TextFormatWire{
				Type:        "json_schema",
				Name:        "user_info",
				Description: "User info",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Strict:      &strict,
			},
		},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	if req.Params.ResponseFormat == nil || req.Params.ResponseFormat.Type != ir.ResponseFormatJSONSchema {
		t.Fatalf("expected ResponseFormatJSONSchema, got %+v", req.Params.ResponseFormat)
	}
	if req.Params.ResponseFormat.Name != "user_info" {
		t.Fatalf("name mismatch: %+v", req.Params.ResponseFormat)
	}

	encoded, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%+v", err, losses)
	}
	if encoded.Text == nil || encoded.Text.Format == nil {
		t.Fatalf("encoded text.format is nil: %+v", encoded.Text)
	}
	tf, ok := encoded.Text.Format.(*TextFormatWire)
	if !ok || tf.Type != "json_schema" || tf.Name != "user_info" {
		t.Fatalf("encoded format mismatch: %+v", encoded.Text.Format)
	}
}

func TestTextFormatRejectsNullSchema(t *testing.T) {
	wire := &Request{
		Model: "gpt-4o",
		Input: Input{Text: ptr("json")},
		Text: &TextParams{Format: &TextFormatWire{
			Type:   "json_schema",
			Name:   "result",
			Schema: json.RawMessage("null"),
		}},
	}
	if _, _, err := DecodeRequest(wire); err == nil {
		t.Fatal("expected null text.format.schema to be rejected")
	}
}

func TestDecodeRequestInstructionsAndSystemOrdering(t *testing.T) {
	wire := &Request{
		Model:        "gpt-4o-mini",
		Instructions: ptr("Instructions first."),
		Input: Input{Items: []InputItem{
			{Role: "system", Content: "System item second."},
			{Role: "system", Content: "System item third."},
			{Role: "user", Content: "Hi"},
		}},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%v", err, losses)
	}
	want := []string{"Instructions first.", "System item second.", "System item third."}
	if len(req.System) != len(want) {
		t.Fatalf("system blocks: %+v", req.System)
	}
	for i, text := range want {
		if req.System[i].Text != text {
			t.Fatalf("system order wrong at %d: %+v", i, req.System)
		}
	}
}

func TestDecodeRequestStringShorthand(t *testing.T) {
	wire := &Request{Model: "gpt-4o-mini", Input: Input{Text: ptr("Hello")}}
	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%v", err, losses)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != ir.RoleUser {
		t.Fatalf("messages: %+v", req.Messages)
	}
	if text, ok := req.Messages[0].Content[0].(ir.TextBlock); !ok || text.Text != "Hello" {
		t.Fatalf("shorthand not mapped: %+v", req.Messages[0].Content)
	}
}

func TestDecodeRequestParamsNameMapping(t *testing.T) {
	wire := &Request{
		Model:           "gpt-4o-mini",
		Input:           Input{Text: ptr("Hello")},
		Temperature:     ptr(0.5),
		TopP:            ptr(0.9),
		MaxOutputTokens: ptr(int64(256)),
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%v", err, losses)
	}
	if req.Params.MaxTokens == nil || *req.Params.MaxTokens != 256 {
		t.Fatalf("max_output_tokens not mapped to MaxTokens: %+v", req.Params)
	}
}

func TestDecodeRequestStopSequenceLossOnEncode(t *testing.T) {
	req := &ir.Request{
		Model:    "gpt-4o-mini",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hi"}}}},
		Params:   ir.Params{StopSequences: []string{"END"}},
	}
	out, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(losses) != 1 || losses[0].Field != "stop_sequences" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses: %+v", losses)
	}
	if out.MaxOutputTokens != nil {
		t.Fatalf("unexpected max_output_tokens: %+v", out)
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	text := "Hi"
	wire := &Request{
		Model:    "gpt-4o-mini",
		Input:    Input{Text: &text},
		Metadata: map[string]string{"user_id": "u1"},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 || req.Metadata["user_id"] != "u1" {
		t.Fatalf("metadata = %+v losses=%+v", req.Metadata, losses)
	}
	out, losses, err := EncodeRequest(&ir.Request{
		Model:    "gpt-4o-mini",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hi"}}}},
		Metadata: map[string]string{"k": "v"},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, ok := out.Metadata.(map[string]string)
	if !ok || got["k"] != "v" || len(losses) != 0 {
		t.Fatalf("rendered = %+v losses=%+v", out.Metadata, losses)
	}
	for _, bad := range []string{
		`{"model":"gpt-4o-mini","input":"Hi","metadata":{"job":null}}`,
		`{"model":"gpt-4o-mini","input":"Hi","metadata":{"job":123}}`,
		`{"model":"gpt-4o-mini","input":"Hi","metadata":{"":"v"}}`,
	} {
		if _, _, err := DecodeRequestJSON([]byte(bad)); err == nil {
			t.Fatalf("expected structural error for %s", bad)
		}
	}
}

func TestDecodeRequestToolConversationAndMerging(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-4o-mini",
		"tools":[{"type":"function","name":"weather","description":"Get weather","parameters":{"type":"object"},"strict":true}],
		"tool_choice":"required",
		"input":[
			{"role":"user","content":"Weather?"},
			{"type":"function_call","call_id":"call_1","name":"weather","arguments":"{\"city\":\"Paris\"}"},
			{"type":"function_call","call_id":"call_2","name":"weather","arguments":"{\"city\":\"Lyon\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"Sunny"},
			{"type":"function_call_output","call_id":"call_2","output":"Rainy"},
			{"role":"assistant","content":"Done."}
		]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	req, losses, err := DecodeRequest(&wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses: %+v", losses)
	}
	if len(req.Tools) != 1 || req.Tools[0].Strict == nil || !*req.Tools[0].Strict {
		t.Fatalf("strict: %+v", req.Tools)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "weather" || req.ToolChoice == nil || req.ToolChoice.Mode != "any" {
		t.Fatalf("tools/tool choice: %+v %+v", req.Tools, req.ToolChoice)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("message count: %+v", req.Messages)
	}
	assistant := req.Messages[1]
	if assistant.Role != ir.RoleAssistant || len(assistant.Content) != 2 {
		t.Fatalf("function calls did not merge: %+v", assistant)
	}
	call, ok := assistant.Content[0].(ir.ToolUseBlock)
	if !ok || call.ID != "call_1" || string(call.Input) != `"{\"city\":\"Paris\"}"` {
		t.Fatalf("function call not mapped: %+v", assistant.Content)
	}
	results := req.Messages[2]
	if results.Role != ir.RoleUser || len(results.Content) != 2 {
		t.Fatalf("outputs did not merge: %+v", results)
	}
	first, ok := results.Content[0].(ir.ToolResultBlock)
	if !ok || first.ToolUseID != "call_1" || first.Content[0].(ir.TextBlock).Text != "Sunny" {
		t.Fatalf("output not mapped: %+v", results.Content)
	}
}

func TestToolArgumentsPreserveRawText(t *testing.T) {
	const arguments = "{\"city\":\"\\u0041BC\"}"
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-4o-mini",
		"input":[
			{"role":"user","content":"Weather?"},
			{"type":"function_call","call_id":"call_1","name":"weather","arguments":"{\"city\":\"\\u0041BC\"}"}
		]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	req, losses, err := DecodeRequest(&wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	call, ok := req.Messages[1].Content[0].(ir.ToolUseBlock)
	if !ok {
		t.Fatalf("function call not mapped: %+v", req.Messages[1].Content)
	}
	if got, want := string(call.Input), `"{\"city\":\"\\u0041BC\"}"`; got != want {
		t.Fatalf("tool input token changed:\nwant %s\ngot  %s", want, got)
	}
	out, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%+v", err, losses)
	}
	if got := out.Input.Items[1].Arguments; got != arguments {
		t.Fatalf("arguments changed:\nwant %s\ngot  %s", arguments, got)
	}
}

func TestDecodeResponseStatuses(t *testing.T) {
	base := func() *Response {
		return &Response{
			ID: "resp_1", Object: "response", Model: "gpt-4o-mini",
			Output: []OutputItem{{
				Type: "message", ID: "msg_1", Status: "completed", Role: "assistant",
				Content: []OutputContent{{Type: "output_text", Text: "Hi", Annotations: []json.RawMessage{}}},
			}},
			Usage: &UsageWire{InputTokens: 9, OutputTokens: 3},
		}
	}
	cases := []struct {
		name       string
		mutate     func(*Response)
		stop       ir.StopReason
		wantLosses int
	}{
		{"completed", func(*Response) {}, ir.StopEndTurn, 0},
		{"incomplete max_output_tokens", func(w *Response) {
			w.Status = "incomplete"
			w.IncompleteDetails = &IncompleteWire{Reason: "max_output_tokens"}
		}, ir.StopMaxTokens, 0},
		{"incomplete content_filter", func(w *Response) {
			w.Status = "incomplete"
			w.IncompleteDetails = &IncompleteWire{Reason: "content_filter"}
		}, ir.StopOther, 1},
		{"failed with error", func(w *Response) {
			w.Status = "failed"
			w.Error = &ErrorWire{Code: "rate_limit_exceeded", Message: "slow down"}
		}, ir.StopOther, 1},
		{"missing usage zeros", func(w *Response) { w.Usage = nil }, ir.StopEndTurn, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wire := base()
			wire.Status = "completed"
			tc.mutate(wire)
			if wire.Status == "" {
				wire.Status = "completed"
			}
			resp, losses, err := DecodeResponse(wire)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.StopReason != tc.stop {
				t.Fatalf("stop reason: %v", resp.StopReason)
			}
			if len(losses) != tc.wantLosses {
				t.Fatalf("losses: %+v", losses)
			}
			if wire.Usage == nil && (resp.Usage.InputTokens != 0 || resp.Usage.OutputTokens != 0) {
				t.Fatalf("usage must be zeros: %+v", resp.Usage)
			}
		})
	}
}

func TestDecodeResponseToolCallAndReasoningLoss(t *testing.T) {
	var wire Response
	if err := json.Unmarshal([]byte(`{
		"id":"resp_2","object":"response","status":"completed","model":"gpt-4o-mini",
		"output":[
			{"type":"reasoning","id":"rs_1","summary":[]},
			{"type":"function_call","id":"fc_1","call_id":"call_9","name":"weather","arguments":"{\"city\":\"Paris\"}"},
			{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[
				{"type":"output_text","text":"Done.","annotations":[{"type":"url_citation"}]}
			]}
		],
		"usage":{"input_tokens":10,"output_tokens":4,"total_tokens":14}
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	resp, losses, err := DecodeResponse(&wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Fatalf("stop reason: %v", resp.StopReason)
	}
	// one reasoning-item loss; annotations now map to Citations without loss
	if len(losses) != 1 {
		t.Fatalf("losses: %+v", losses)
	}
	blocks := resp.Content
	if len(blocks) != 2 {
		t.Fatalf("content: %+v", blocks)
	}
	tb, ok := blocks[0].(ir.TextBlock)
	if !ok || len(tb.Citations) != 1 || tb.Citations[0].Source != ir.CitationSourceOpenAI {
		t.Fatalf("expected text citation, got %+v", blocks[0])
	}
	// N-R-5: text blocks come first, then tool uses, regardless of the wire
	// order of the output items (here the function_call item preceded the
	// message item).
	if _, ok := blocks[0].(ir.TextBlock); !ok {
		t.Fatalf("text must come first: %+v", blocks)
	}
	if _, ok := blocks[1].(ir.ToolUseBlock); !ok {
		t.Fatalf("tool use must come second: %+v", blocks)
	}
}

func TestEncodeResponseDefaultsAndStopReasons(t *testing.T) {
	resp := &ir.Response{
		ID: "resp_abc123", Model: "gpt-4o-mini",
		Content:    []ir.Block{ir.TextBlock{Text: "Hello there."}},
		StopReason: ir.StopEndTurn,
		Usage:      ir.Usage{InputTokens: 9, OutputTokens: 3},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%v", err, losses)
	}
	if wire.Object != "response" || wire.Status != "completed" || len(wire.Output) != 1 {
		t.Fatalf("envelope defaults wrong: %+v", wire)
	}
	item := wire.Output[0]
	if item.ID != "msg_abc123" || item.Status != "completed" || item.Role != "assistant" ||
		len(item.Content) != 1 || len(item.Content[0].Annotations) != 0 {
		t.Fatalf("message item defaults wrong: %+v", item)
	}
	if wire.Usage == nil || wire.Usage.TotalTokens != 12 {
		t.Fatalf("total_tokens not derived: %+v", wire.Usage)
	}

	maxTokens, _, err := EncodeResponse(&ir.Response{
		ID: "r", Model: "m", Content: []ir.Block{ir.TextBlock{Text: "x"}}, StopReason: ir.StopMaxTokens,
	})
	if err != nil || maxTokens.Status != "incomplete" ||
		maxTokens.IncompleteDetails == nil || maxTokens.IncompleteDetails.Reason != "max_output_tokens" {
		t.Fatalf("max_tokens status: %+v", maxTokens)
	}
	refusal, _, err := EncodeResponse(&ir.Response{
		ID: "r", Model: "m", Content: []ir.Block{ir.TextBlock{Text: "x"}}, StopReason: ir.StopRefusal,
	})
	if err != nil || refusal.Status != "failed" || refusal.Error == nil || refusal.Error.Code != "refusal" {
		t.Fatalf("refusal status: %+v", refusal)
	}
	sequence, seqLosses, err := EncodeResponse(&ir.Response{
		ID: "r", Model: "m", Content: []ir.Block{ir.TextBlock{Text: "x"}}, StopReason: ir.StopSequence,
	})
	if err != nil || sequence.Status != "completed" || len(seqLosses) != 1 || seqLosses[0].Field != "stop_sequence" {
		t.Fatalf("stop_sequence: %+v %+v", sequence, seqLosses)
	}
}

func TestEncodeResponseToolUse(t *testing.T) {
	resp := &ir.Response{
		ID: "resp_3", Model: "gpt-4o-mini",
		Content: []ir.Block{
			ir.TextBlock{Text: "Checking."},
			ir.ToolUseBlock{ID: "call_9", Name: "weather", Input: json.RawMessage(`"{\"city\":\"Paris\"}"`)},
		},
		StopReason: ir.StopToolUse,
		Usage:      ir.Usage{InputTokens: 10, OutputTokens: 5},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%v", err, losses)
	}
	if len(wire.Output) != 2 {
		t.Fatalf("output: %+v", wire.Output)
	}
	if wire.Output[0].Type != "message" || wire.Output[1].Type != "function_call" {
		t.Fatalf("output order: %+v", wire.Output)
	}
	call := wire.Output[1]
	if call.ID != "fc_abc123" || call.CallID != "call_9" || call.Name != "weather" ||
		call.Arguments != `{"city":"Paris"}` {
		t.Fatalf("function_call item: %+v", call)
	}
}

func TestEncodeRequestStringShorthandAndImages(t *testing.T) {
	// One user text message renders as the string shorthand.
	req := &ir.Request{
		Model:    "gpt-4o-mini",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hello"}}}},
	}
	out, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%v", err, losses)
	}
	if out.Input.Text == nil || *out.Input.Text != "Hello" {
		t.Fatalf("shorthand not rendered: %+v", out.Input)
	}
	// Images render as input_image parts in an item array.
	req.Messages[0].Content = []ir.Block{
		ir.TextBlock{Text: "Inspect"},
		ir.ImageBlock{URL: "https://example.test/image.jpg"},
		ir.ImageBlock{MediaType: "image/png", Data: "aGVsbG8="},
	}
	out, _, err = EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if out.Input.Text != nil || len(out.Input.Items) != 1 {
		t.Fatalf("item array not rendered: %+v", out.Input)
	}
	parts, ok := out.Input.Items[0].Content.([]ContentPart)
	if !ok || len(parts) != 3 || parts[1].ImageURL != "https://example.test/image.jpg" ||
		parts[2].ImageURL != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("parts: %+v", out.Input.Items[0].Content)
	}
}

func TestUnknownInputItemAndVerbosityLosses(t *testing.T) {
	wire := &Request{
		Model: "gpt-4o-mini",
		Input: Input{Items: []InputItem{
			{Type: "future_item"},
			{Role: "user", Content: "Hi"},
		}},
		Text: &TextParams{Verbosity: ptr("low"), Format: map[string]any{"type": "unknown_format"}},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(req.Messages) != 1 {
		t.Fatalf("messages: %+v", req.Messages)
	}
	if req.Params.Verbosity != "low" || len(losses) != 2 {
		t.Fatalf("want preserved verbosity and two losses (item type, format), got verbosity=%q losses=%+v", req.Params.Verbosity, losses)
	}
}

func TestWithModelMap(t *testing.T) {
	wire := &Request{Model: "gpt-4o-mini", Input: Input{Text: ptr("Hi")}}
	req, _, err := DecodeRequest(wire, WithModelMap(modelmap.Table{"gpt-4o-mini": "gpt-4o"}))
	if err != nil || req.Model != "gpt-4o" {
		t.Fatalf("decode model not mapped: %q err=%v", req.Model, err)
	}
	irReq := &ir.Request{
		Model:    "gpt-4o",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hi"}}}},
	}
	out, _, err := EncodeRequest(irReq, WithModelMap(modelmap.Table{"gpt-4o": "gpt-4o-mini"}))
	if err != nil || out.Model != "gpt-4o-mini" {
		t.Fatalf("encode model not mapped: %q err=%v", out.Model, err)
	}
	irResp := &ir.Response{ID: "i", Model: "gpt-4o", StopReason: ir.StopEndTurn}
	respOut, _, err := EncodeResponse(irResp, WithModelMap(modelmap.Table{"gpt-4o": "gpt-4o-mini"}))
	if err != nil || respOut.Model != "gpt-4o-mini" {
		t.Fatalf("encode response model not mapped: %q err=%v", respOut.Model, err)
	}
	wireResp := &Response{
		ID: "i", Object: "response", Status: "completed", Model: "gpt-4o-mini",
		Output: []OutputItem{{Type: "message", Content: []OutputContent{{Type: "output_text", Text: "x"}}}},
	}
	respIn, _, err := DecodeResponse(wireResp, WithModelMap(modelmap.Table{"gpt-4o-mini": "gpt-4o"}))
	if err != nil || respIn.Model != "gpt-4o" {
		t.Fatalf("decode response model not mapped: %q err=%v", respIn.Model, err)
	}
}

func TestEncodeRequestShorthandConditions(t *testing.T) {
	single := func(content []ir.Block, system []ir.SystemBlock) *ir.Request {
		return &ir.Request{
			Model:    "gpt-4o-mini",
			System:   system,
			Messages: []ir.Message{{Role: ir.RoleUser, Content: content}},
		}
	}
	// One text block, no system: the string shorthand.
	out, _, err := EncodeRequest(single([]ir.Block{ir.TextBlock{Text: "Hi"}}, nil))
	if err != nil || out.Input.Text == nil || *out.Input.Text != "Hi" {
		t.Fatalf("shorthand must render: err=%v input=%+v", err, out.Input)
	}
	// Instructions present: the array form even for a single text block.
	out, _, err = EncodeRequest(single([]ir.Block{ir.TextBlock{Text: "Hi"}},
		[]ir.SystemBlock{{Text: "You are terse."}}))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if out.Input.Text != nil || len(out.Input.Items) != 1 || out.Input.Items[0].Role != "user" {
		t.Fatalf("instructions must force the array form: %+v", out.Input)
	}
	if out.Instructions == nil || *out.Instructions != "You are terse." {
		t.Fatalf("instructions not rendered: %+v", out.Instructions)
	}
	// One user message, two text blocks: the array form with a parts array.
	out, _, err = EncodeRequest(single([]ir.Block{
		ir.TextBlock{Text: "Hello, "}, ir.TextBlock{Text: "world."},
	}, nil))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if out.Input.Text != nil || len(out.Input.Items) != 1 {
		t.Fatalf("two text blocks must force the array form: %+v", out.Input)
	}
	parts, ok := out.Input.Items[0].Content.([]ContentPart)
	if !ok || len(parts) != 2 || parts[0].Type != "input_text" || parts[1].Text != "world." {
		t.Fatalf("two text blocks must render as parts: %+v", out.Input.Items[0].Content)
	}
}

func TestDecodeAssistantRunOrdersTextBeforeToolUse(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-4o-mini",
		"input":[
			{"role":"user","content":"Weather?"},
			{"type":"function_call","call_id":"call_1","name":"weather","arguments":"{\"city\":\"Paris\"}"},
			{"role":"assistant","content":"Checking."}
		]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	req, losses, err := DecodeRequest(&wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	if len(req.Messages) != 2 || req.Messages[1].Role != ir.RoleAssistant {
		t.Fatalf("messages: %+v", req.Messages)
	}
	content := req.Messages[1].Content
	if len(content) != 2 {
		t.Fatalf("run did not merge: %+v", content)
	}
	if _, ok := content[0].(ir.TextBlock); !ok {
		t.Fatalf("text must come first: %+v", content)
	}
	if _, ok := content[1].(ir.ToolUseBlock); !ok {
		t.Fatalf("tool use must come second: %+v", content)
	}
}

func TestDecodeRequestDropsUnknownReasoningEffort(t *testing.T) {
	wire := &Request{
		Model:     "o3-mini",
		Input:     Input{Text: ptr("Solve this.")},
		Reasoning: map[string]any{"effort": "banana"},
	}

	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if req.Params.ReasoningEffort != "" {
		t.Fatalf("ReasoningEffort = %q, want empty for unknown value", req.Params.ReasoningEffort)
	}
	if len(losses) != 1 || losses[0].Path != "reasoning.effort" || losses[0].Field != "effort" || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses = %#v, want unknown-effort unmapped-value loss", losses)
	}
}

func TestDecodeRequestPreservesReasoningInputItem(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"o3-mini",
		"input":[
			{"role":"user","content":"Solve this."},
			{"type":"reasoning","summary":[{"type":"output_text","text":"I evaluated the constraints.","annotations":[]}]}
		]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	req, losses, err := DecodeRequest(&wire)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %#v", losses)
	}
	if len(req.Messages) != 2 {
		t.Fatalf("messages = %#v", req.Messages)
	}
	thinking, ok := req.Messages[1].Content[0].(ir.ThinkingBlock)
	if !ok || thinking.Thinking != "I evaluated the constraints." {
		t.Fatalf("assistant reasoning = %#v, want ThinkingBlock", req.Messages[1].Content)
	}
}

func TestEncodeRequestPreservesAssistantThinkingBlock(t *testing.T) {
	out, losses, err := EncodeRequest(&ir.Request{
		Model: "o3-mini",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Solve this."}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{ir.ThinkingBlock{Thinking: "I evaluated the constraints."}}},
		},
	})
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %#v", losses)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	items := doc["input"].([]any)
	reasoning := items[1].(map[string]any)
	if reasoning["type"] != ItemTypeReasoning {
		t.Fatalf("assistant item = %#v, want reasoning item", reasoning)
	}
	summary := reasoning["summary"].([]any)
	if summary[0].(map[string]any)["text"] != "I evaluated the constraints." {
		t.Fatalf("reasoning summary = %#v", summary)
	}
}

func TestEncodeResponseReportsSignedThinkingLoss(t *testing.T) {
	out, losses, err := EncodeResponse(&ir.Response{
		ID: "resp_signed", Model: "o3-mini", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.ThinkingBlock{Thinking: "I evaluated the constraints.", Signature: "sig_123"}},
	})
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	if len(out.Output) != 1 || out.Output[0].Type != ItemTypeReasoning {
		t.Fatalf("output = %#v", out.Output)
	}
	if len(losses) != 1 || losses[0].Path != "content[0].signature" || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %#v, want signature unmapped-field loss", losses)
	}
}

func TestDecodeRequestJSONPreservesReasoningSummaryText(t *testing.T) {
	raw := []byte(`{"model":"m","input":[
		{"type":"reasoning","summary":[{"type":"summary_text","text":"T"}]},
		{"type":"message","role":"user","content":"u"}
	]}`)

	reqJSON, lossesJSON, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lossesJSON) != 0 {
		t.Fatalf("lossesJSON = %#v, want 0", lossesJSON)
	}

	var wire Request
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	reqTyped, lossesTyped, err := DecodeRequest(&wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(lossesTyped) != 0 {
		t.Fatalf("lossesTyped = %#v, want 0", lossesTyped)
	}

	if got := reqJSON.Messages[0].Content[0].(ir.ThinkingBlock).Thinking; got != "T" {
		t.Fatalf("DecodeRequestJSON dropped summary text: %q", got)
	}
	if got := reqTyped.Messages[0].Content[0].(ir.ThinkingBlock).Thinking; got != "T" {
		t.Fatalf("DecodeRequest dropped summary text: %q", got)
	}
}

func TestDecodeAnnotationsIntegerPreservation(t *testing.T) {
	raw := []byte(`{
		"id":"r","object":"response","status":"completed","model":"m",
		"output":[
			{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[
				{"type":"output_text","text":"Docs","annotations":[
					{"type":"file_citation","file_id":"f","filename":"x","index":9007199254740993}
				]}
			]}
		],
		"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}
	}`)
	var wire Response
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	resp, losses, err := DecodeResponse(&wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("unexpected losses: %+v", losses)
	}
	tb := resp.Content[0].(ir.TextBlock)
	if len(tb.Citations) != 1 {
		t.Fatalf("expected 1 citation, got %d", len(tb.Citations))
	}
	const wantVal = `{"file_id":"f","filename":"x","index":9007199254740993,"type":"file_citation"}`
	if tb.Citations[0].Value != wantVal {
		t.Fatalf("citation value = %s, want %s", tb.Citations[0].Value, wantVal)
	}

	// Re-encode and verify integer preserved
	enc, _, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	encBytes, err := json.Marshal(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encBytes), "9007199254740993") {
		t.Fatalf("encoded output lost large int: %s", string(encBytes))
	}
}

func TestEncodeMultipleTextBlocksPreservesPartsAndAnnotations(t *testing.T) {
	resp := &ir.Response{
		ID:         "r_multi",
		Model:      "gpt-4o",
		StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			ir.TextBlock{Text: "AAAA"},
			ir.TextBlock{
				Text: "Docs",
				Citations: []ir.TextCitation{
					{
						Source: ir.CitationSourceOpenAI,
						Value:  `{"end_index":4,"start_index":0,"title":"Docs","type":"url_citation","url":"https://example.test"}`,
					},
				},
			},
		},
	}
	enc, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if len(enc.Output) != 1 || enc.Output[0].Type != ItemTypeMessage {
		t.Fatalf("expected 1 message item, got %+v", enc.Output)
	}
	parts := enc.Output[0].Content
	if len(parts) != 2 {
		t.Fatalf("expected 2 output_text parts, got %d", len(parts))
	}
	if parts[0].Text != "AAAA" || len(parts[0].Annotations) != 0 {
		t.Fatalf("part 0 mismatch: %+v", parts[0])
	}
	if parts[1].Text != "Docs" || len(parts[1].Annotations) != 1 {
		t.Fatalf("part 1 mismatch: %+v", parts[1])
	}
}

func TestEncodeResponseInvalidCitationRejected(t *testing.T) {
	for _, invalid := range []string{"not-json", "[]", `{"type":4}`} {
		resp := &ir.Response{
			ID:         "r_err",
			Model:      "gpt-4o",
			StopReason: ir.StopEndTurn,
			Content: []ir.Block{
				ir.TextBlock{
					Text: "Docs",
					Citations: []ir.TextCitation{
						{Source: ir.CitationSourceOpenAI, Value: invalid},
					},
				},
			},
		}
		_, _, err := EncodeResponse(resp)
		if err == nil {
			t.Fatalf("expected error for citation value %q, got nil", invalid)
		}
	}
}

func TestDecodeResponseJSONPreservesReasoningSummaryText(t *testing.T) {
	raw := []byte(`{
		"id":"resp_1",
		"object":"response",
		"status":"completed",
		"model":"m",
		"output":[
			{"type":"reasoning","summary":[{"type":"summary_text","text":"thought"}]}
		]
	}`)

	respJSON, lossesJSON, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lossesJSON) != 0 {
		t.Fatalf("lossesJSON = %#v, want 0", lossesJSON)
	}
	if got := respJSON.Content[0].(ir.ThinkingBlock).Thinking; got != "thought" {
		t.Fatalf("DecodeResponseJSON dropped summary text: %q", got)
	}
}

func TestDecodeRequestJSONPreservesMixedSummaryTextAndOutputText(t *testing.T) {
	raw := []byte(`{"model":"m","input":[
		{"type":"reasoning","summary":[
			{"type":"output_text","text":"A"},
			{"type":"summary_text","text":"B"}
		]},
		{"type":"message","role":"user","content":"u"}
	]}`)

	reqJSON, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %#v, want 0", losses)
	}
	if len(reqJSON.Messages[0].Content) != 2 {
		t.Fatalf("content blocks = %#v, want 2 thinking blocks", reqJSON.Messages[0].Content)
	}
	first := reqJSON.Messages[0].Content[0].(ir.ThinkingBlock).Thinking
	second := reqJSON.Messages[0].Content[1].(ir.ThinkingBlock).Thinking
	if first != "A" || second != "B" {
		t.Fatalf("got thinking blocks %q and %q, want A and B", first, second)
	}
}

func TestAdditionalToolsNestedAuditRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"additional_tools","role":"developer","id":"later","future_item":true,"tools":[{"type":"namespace","name":"repo","outer":false,"tools":[{"type":"toolbox","name":"inner","middle":null,"tools":[{"type":"function","name":"read","parameters":{"properties":{"future":{"const":900719925474099312345}}},"leaf":true}]}]}]},{"role":"user","content":"go"}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"input[0].tools[0].outer", "input[0].tools[0].tools[0].middle", "input[0].tools[0].tools[0].tools[0].leaf"}
	if len(losses) != len(want) {
		t.Fatalf("losses: %+v", losses)
	}
	for i, path := range want {
		if losses[i].Path != path || losses[i].Reason != ir.LossUnmappedField {
			t.Fatalf("loss %d: %+v", i, losses[i])
		}
	}
	if req.ToolChangeGroups[0].ID != "later" || req.ToolChangeGroups[0].MessageIndex != 0 {
		t.Fatalf("group: %+v", req.ToolChangeGroups[0])
	}
	wire, encodeLosses, err := EncodeRequest(req)
	if err != nil || len(encodeLosses) != 0 {
		t.Fatalf("encode losses %v, error %v", encodeLosses, err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`"future_item":true`, `900719925474099312345`, `"id":"later"`} {
		if !strings.Contains(string(encoded), text) {
			t.Fatalf("missing %s in %s", text, encoded)
		}
	}
	if strings.Contains(string(encoded), `"leaf"`) {
		t.Fatalf("unknown declaration field retained: %s", encoded)
	}
}

func TestDecodeAdditionalToolsUnknownFieldsAudited(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"additional_tools","role":"developer","status":"queued","future_execution":true,"tools":[{"type":"function","name":"read","parameters":{"type":"object","x-big":9007199254740991},"future_execution":true},{"type":"custom","name":"run","future_execution":true},{"type":"toolbox","name":"repo","future_execution":true,"tools":[{"type":"function","name":"read","parameters":{"type":"object"}}]}]},{"role":"user","content":"go"}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	if len(req.ToolChangeGroups) != 1 || len(req.ToolChangeGroups[0].Parts) != 3 {
		t.Fatalf("groups=%+v", req.ToolChangeGroups)
	}
	want := []struct{ path, field string }{
		{"input[0].tools[0].future_execution", "future_execution"},
		{"input[0].tools[1].future_execution", "future_execution"},
		{"input[0].tools[2].future_execution", "future_execution"},
	}
	if len(losses) != len(want) {
		t.Fatalf("losses = %#v, want %d unmapped-field records", losses, len(want))
	}
	for i, w := range want {
		if losses[i].Path != w.path || losses[i].Field != w.field || losses[i].Reason != ir.LossUnmappedField {
			t.Fatalf("losses[%d] = %#v, want %+v", i, losses[i], w)
		}
	}
}

// TestRequestUnmarshalTypeErrorNamesField pins the encoding/json type-error
// text for members that Request.UnmarshalJSON decodes through an intermediate
// value: the message must still name the offending member.
func TestRequestUnmarshalTypeErrorNamesField(t *testing.T) {
	for _, tc := range []struct{ raw, wantField, wantType string }{
		{`{"model":"m","input":"x","parallel_tool_calls":"true"}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","input":"x","parallel_tool_calls":1}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","input":"x","parallel_tool_calls":{}}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","input":"x","prompt_cache_key":5}`, "prompt_cache_key", "string"},
		{`{"model":"m","input":"x","prompt_cache_key":[]}`, "prompt_cache_key", "string"},
	} {
		var wire Request
		err := wire.UnmarshalJSON([]byte(tc.raw))
		if err == nil {
			t.Errorf("Request.UnmarshalJSON(%s) succeeded, want type error", tc.raw)
			continue
		}
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			t.Errorf("Request.UnmarshalJSON(%s) error = %T %v, want *json.UnmarshalTypeError", tc.raw, err, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantField) || typeErr.Field != tc.wantField {
			t.Errorf("Request.UnmarshalJSON(%s) error = %q (Field %q), want it to name %q", tc.raw, err, typeErr.Field, tc.wantField)
		}
		if typeErr.Type.String() != tc.wantType {
			t.Errorf("Request.UnmarshalJSON(%s) error type = %s, want %s", tc.raw, typeErr.Type, tc.wantType)
		}
	}
}
