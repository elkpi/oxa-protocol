package chatcompletions

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

func ptr[T any](v T) *T { return &v }

func TestGenericWireJSONPreservesResponseFormatType(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":{}}}}`), &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire.ResponseFormat.(map[string]any); !ok {
		t.Fatalf("expected generic response_format map, got %T", wire.ResponseFormat)
	}
}

func TestDecodeRequestJSONReportsPresentUnknownField(t *testing.T) {
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"Hi","unknown_extension":true}]}`)
	got, losses, err := DecodeRequestJSON(raw)
	if err != nil || got == nil || len(got.Messages) != 1 {
		t.Fatalf("DecodeRequestJSON: request=%+v err=%v", got, err)
	}
	if len(losses) != 1 || losses[0].Path != "messages[0].unknown_extension" || losses[0].Field != "unknown_extension" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %#v, want one nested unmapped-field", losses)
	}
}

func TestDecodeRequestJSONOpaqueToolArgumentsNotAudited(t *testing.T) {
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"Hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object","unknown_extension":true}}}]}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %#v, want none: schema payloads are opaque", losses)
	}
}

func TestResponseFormat(t *testing.T) {
	// 1. json_object
	wireObj := &Request{
		Model:          "gpt-4o",
		Messages:       []Message{{Role: "user", Content: "Hi"}},
		ResponseFormat: map[string]any{"type": "json_object"},
	}
	req, losses, err := DecodeRequest(wireObj)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode json_object: err=%v losses=%+v", err, losses)
	}
	if req.Params.ResponseFormat == nil || req.Params.ResponseFormat.Type != ir.ResponseFormatJSONObject {
		t.Fatalf("expected ResponseFormatJSONObject, got %+v", req.Params.ResponseFormat)
	}
	encoded, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode json_object: err=%v losses=%+v", err, losses)
	}
	rfWire, ok := encoded.ResponseFormat.(*ResponseFormatWire)
	if !ok || rfWire.Type != "json_object" {
		t.Fatalf("encoded response_format mismatch: %+v", encoded.ResponseFormat)
	}

	// 2. json_schema
	strict := true
	wireSchema := &Request{
		Model:    "gpt-4o",
		Messages: []Message{{Role: "user", Content: "Hi"}},
		ResponseFormat: &ResponseFormatWire{
			Type: "json_schema",
			JSONSchema: &JSONSchemaWire{
				Name:        "person",
				Description: "person schema",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Strict:      &strict,
			},
		},
	}
	reqSchema, losses, err := DecodeRequest(wireSchema)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode json_schema: err=%v losses=%+v", err, losses)
	}
	if reqSchema.Params.ResponseFormat == nil || reqSchema.Params.ResponseFormat.Type != ir.ResponseFormatJSONSchema {
		t.Fatalf("expected ResponseFormatJSONSchema, got %+v", reqSchema.Params.ResponseFormat)
	}
	if reqSchema.Params.ResponseFormat.Name != "person" || reqSchema.Params.ResponseFormat.Strict == nil || !*reqSchema.Params.ResponseFormat.Strict {
		t.Fatalf("expected fields mapped, got %+v", reqSchema.Params.ResponseFormat)
	}

	encodedSchema, losses, err := EncodeRequest(reqSchema)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode json_schema: err=%v losses=%+v", err, losses)
	}
	rfWireSchema, ok := encodedSchema.ResponseFormat.(*ResponseFormatWire)
	if !ok || rfWireSchema.Type != "json_schema" || rfWireSchema.JSONSchema.Name != "person" {
		t.Fatalf("encoded json_schema mismatch: %+v", encodedSchema.ResponseFormat)
	}
}

func TestResponseFormatRejectsNullSchema(t *testing.T) {
	wire := &Request{
		Model:    "gpt-4o",
		Messages: []Message{{Role: "user", Content: "json"}},
		ResponseFormat: &ResponseFormatWire{
			Type: "json_schema",
			JSONSchema: &JSONSchemaWire{
				Name:   "result",
				Schema: json.RawMessage("null"),
			},
		},
	}
	if _, _, err := DecodeRequest(wire); err == nil {
		t.Fatal("expected null json_schema.schema to be rejected")
	}
}

func TestDecodeRequestSystemAndParams(t *testing.T) {
	wire := &Request{
		Model: "gpt-4o-mini",
		Messages: []Message{
			{Role: "system", Content: "You are terse."},
			{Role: "user", Content: "Hi"},
		},
		Temperature: ptr(0.5),
		TopP:        ptr(0.9),
		MaxTokens:   ptr(int64(256)),
		Stop:        []string{"\n\n", "END"},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%v", err, losses)
	}
	if len(req.System) != 1 || req.System[0].Text != "You are terse." {
		t.Fatalf("system not mapped: %+v", req.System)
	}
	if req.Params.Temperature == nil || *req.Params.Temperature != 0.5 {
		t.Fatalf("temperature not mapped: %+v", req.Params)
	}
	if len(req.Params.StopSequences) != 2 {
		t.Fatalf("stop not mapped: %+v", req.Params)
	}
}

func TestDecodeRequestLogprobsPreserved(t *testing.T) {
	wire := &Request{
		Model:       "gpt-4o-mini",
		Messages:    []Message{{Role: "user", Content: "Hello"}},
		Logprobs:    true,
		TopLogprobs: 5,
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses: %+v", losses)
	}
	if req.Params.Logprobs == nil || !*req.Params.Logprobs || req.Params.TopLogprobs == nil || *req.Params.TopLogprobs != 5 {
		t.Fatalf("params: %+v", req.Params)
	}
}

func TestDecodeRequestPartsArray(t *testing.T) {
	wire := &Request{Model: "m", Messages: []Message{{
		Role:    "user",
		Content: []any{map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "text", "text": "b"}},
	}}}
	req, _, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := req.Messages[0].Content
	if len(got) != 2 || got[0].(ir.TextBlock).Text != "a" || got[1].(ir.TextBlock).Text != "b" {
		t.Fatalf("parts not mapped: %+v", got)
	}
}

func TestDecodeResponseUsageAndFinish(t *testing.T) {
	wire := &Response{
		ID: "chatcmpl-abc123", Object: "chat.completion", Created: 1720000000,
		Model: "gpt-4o-mini-2024-07-18",
		Choices: []Choice{{
			Index: 0, Message: Message{Role: "assistant", Content: "Hello there."},
			FinishReason: "stop",
		}},
		Usage: &UsageWire{PromptTokens: 9, CompletionTokens: 3, TotalTokens: 12},
	}
	resp, losses, err := DecodeResponse(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%v", err, losses)
	}
	if resp.StopReason != ir.StopEndTurn {
		t.Fatalf("finish_reason: %v", resp.StopReason)
	}
	if resp.Usage.InputTokens != 9 || resp.Usage.OutputTokens != 3 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
}

func TestDecodeResponseUnknownFinishReason(t *testing.T) {
	wire := &Response{
		ID: "id", Model: "m",
		Choices: []Choice{{Message: Message{Role: "assistant", Content: "x"}, FinishReason: "cosmic_ray"}},
	}
	resp, losses, err := DecodeResponse(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StopReason != ir.StopOther {
		t.Fatalf("want other, got %v", resp.StopReason)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses: %+v", losses)
	}
}

func TestEncodeRequest(t *testing.T) {
	req := &ir.Request{
		Model:  "gpt-4o-mini",
		System: []ir.SystemBlock{{Text: "You are a terse assistant."}},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hi"}}},
		},
		Params: ir.Params{MaxTokens: ptr(int64(100))},
	}
	wire, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%v", err, losses)
	}
	if len(wire.Messages) != 2 || wire.Messages[0].Role != "system" ||
		wire.Messages[0].Content != "You are a terse assistant." {
		t.Fatalf("system not rendered: %+v", wire.Messages)
	}
	if wire.MaxTokens == nil || *wire.MaxTokens != 100 {
		t.Fatalf("max_tokens not rendered: %+v", wire)
	}
}

func TestEncodeResponseDefaultsAndDerivedUsage(t *testing.T) {
	resp := &ir.Response{
		ID: "chatcmpl-abc123", Model: "gpt-4o-mini-2024-07-18",
		Content:    []ir.Block{ir.TextBlock{Text: "Hello there."}},
		StopReason: ir.StopEndTurn,
		Usage:      ir.Usage{InputTokens: 9, OutputTokens: 3},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%v", err, losses)
	}
	if wire.Object != "chat.completion" || wire.Created != 0 || len(wire.Choices) != 1 {
		t.Fatalf("envelope defaults wrong: %+v", wire)
	}
	if wire.Usage == nil || wire.Usage.TotalTokens != 12 {
		t.Fatalf("total_tokens not derived: %+v", wire.Usage)
	}
}

func TestEncodeResponseStopSequenceLoss(t *testing.T) {
	resp := &ir.Response{
		ID: "id", Model: "m", StopReason: ir.StopSequence, StopSequence: "END",
		Usage: ir.Usage{InputTokens: 1, OutputTokens: 1},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if wire.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish_reason: %q", wire.Choices[0].FinishReason)
	}
	if len(losses) != 1 || losses[0].Field != "stop_sequence" || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses: %+v", losses)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	orig := &Request{
		Model: "gpt-4o-mini",
		Messages: []Message{
			{Role: "system", Content: "s"},
			{Role: "user", Content: "u"},
			{Role: "assistant", Content: "a"},
			{Role: "user", Content: "u2"},
		},
		Temperature: ptr(0.1),
	}
	req, _, err := DecodeRequest(orig)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	back, _, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if back.Model != orig.Model || back.Temperature == nil || *back.Temperature != 0.1 {
		t.Fatalf("round trip drifted: %+v", back)
	}
	if len(back.Messages) != 4 || back.Messages[0].Role != "system" || back.Messages[3].Content != "u2" {
		t.Fatalf("messages drifted: %+v", back.Messages)
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	wire := &Request{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "Hi"}},
		Metadata: map[string]any{"user_id": "u1", "job": "x"},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("string metadata must not loss: %+v", losses)
	}
	if req.Metadata["user_id"] != "u1" || req.Metadata["job"] != "x" {
		t.Fatalf("metadata = %+v", req.Metadata)
	}
	out, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("encode losses: %+v", losses)
	}
	got, ok := out.Metadata.(map[string]string)
	if !ok || got["user_id"] != "u1" || got["job"] != "x" {
		t.Fatalf("rendered metadata = %#v", out.Metadata)
	}
	decoded, losses, err := DecodeRequest(out)
	if err != nil || len(losses) != 0 || decoded.Metadata["user_id"] != "u1" || decoded.Metadata["job"] != "x" {
		t.Fatalf("typed round-trip: decoded=%+v losses=%+v err=%v", decoded, losses, err)
	}
	if _, _, err := DecodeRequest(&Request{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "Hi"}},
		Metadata: map[string]any{"n": 1},
	}); err == nil {
		t.Fatal("non-string metadata value must be a structural error")
	}
	if _, _, err := DecodeRequest(&Request{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "Hi"}},
		Metadata: map[string]any{"": "v"},
	}); err == nil {
		t.Fatal("empty metadata key must be a structural error")
	}
}

func TestDecodeRequestToolCallsAndConsecutiveResults(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-4o-mini",
		"tools":[{"type":"function","function":{"name":"weather","description":"Get weather","parameters":{"type":"object"}}}],
		"tool_choice":"required",
		"messages":[
			{"role":"user","content":"Weather?"},
			{"role":"assistant","content":"Checking.","tool_calls":[
				{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}},
				{"id":"call_2","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Lyon\"}"}}
			]},
			{"role":"tool","tool_call_id":"call_1","content":"Sunny"},
			{"role":"tool","tool_call_id":"call_2","content":"Rainy"},
			{"role":"assistant","content":"Done."}
		]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	req, losses, err := DecodeRequest(&wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "weather" || req.ToolChoice == nil || req.ToolChoice.Mode != "any" {
		t.Fatalf("tools/tool choice not mapped: %+v %+v", req.Tools, req.ToolChoice)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("message count: %+v", req.Messages)
	}
	call, ok := req.Messages[1].Content[1].(ir.ToolUseBlock)
	if !ok || call.ID != "call_1" || string(call.Input) != `"{\"city\":\"Paris\"}"` {
		t.Fatalf("first tool call not mapped: %+v", req.Messages[1].Content)
	}
	if req.Messages[2].Role != ir.RoleUser || len(req.Messages[2].Content) != 2 {
		t.Fatalf("tool messages did not merge: %+v", req.Messages[2])
	}
	firstResult, ok := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if !ok || firstResult.ToolUseID != "call_1" || len(firstResult.Content) != 1 || firstResult.Content[0].(ir.TextBlock).Text != "Sunny" {
		t.Fatalf("first tool result not mapped: %+v", req.Messages[2].Content)
	}
}

func TestDecodeRequestImageParts(t *testing.T) {
	var wire Request
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-4o-mini",
		"messages":[{"role":"user","content":[
			{"type":"text","text":"Inspect these"},
			{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}},
			{"type":"image_url","image_url":{"url":"https://example.test/image.jpg"}}
		]}]
	}`), &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	req, losses, err := DecodeRequest(&wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	blocks := req.Messages[0].Content
	if len(blocks) != 3 {
		t.Fatalf("image blocks: %+v", blocks)
	}
	dataImage, ok := blocks[1].(ir.ImageBlock)
	if !ok || dataImage.MediaType != "image/png" || dataImage.Data != "aGVsbG8=" {
		t.Fatalf("data image: %+v", blocks[1])
	}
	urlImage, ok := blocks[2].(ir.ImageBlock)
	if !ok || urlImage.URL != "https://example.test/image.jpg" {
		t.Fatalf("URL image: %+v", blocks[2])
	}
}

func TestEncodeRequestToolResultsAndImage(t *testing.T) {
	req := &ir.Request{
		Model:      "gpt-4o-mini",
		Tools:      []ir.Tool{{Name: "weather", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		ToolChoice: &ir.ToolChoice{Mode: "tool", Name: "weather"},
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{
				ir.ImageBlock{URL: "https://example.test/image.jpg"},
				ir.ImageBlock{MediaType: "image/png", Data: "aGVsbG8="},
			}},
			{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "call_1", Name: "weather", Input: json.RawMessage(`"{\"city\":\"Paris\"}"`)}}},
			{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "call_1", Content: []ir.Block{ir.TextBlock{Text: "Sunny"}}}}},
		},
	}
	wire, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%+v", err, losses)
	}
	out, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if got["tool_choice"].(map[string]any)["function"].(map[string]any)["name"] != "weather" {
		t.Fatalf("tool choice: %s", out)
	}
	messages := got["messages"].([]any)
	userParts := messages[0].(map[string]any)["content"].([]any)
	if userParts[0].(map[string]any)["image_url"].(map[string]any)["url"] != "https://example.test/image.jpg" ||
		userParts[1].(map[string]any)["image_url"].(map[string]any)["url"] != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("images not rendered: %s", out)
	}
	assistant := messages[1].(map[string]any)
	if assistant["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("tool call: %s", out)
	}
	tool := messages[2].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "call_1" || tool["content"] != "Sunny" {
		t.Fatalf("tool result: %s", out)
	}
}

func TestDecodeRequestLiteralRootKeyKeepsSourceOrder(t *testing.T) {
	cases := []struct {
		raw  string
		want []struct{ path, field string }
	}{
		{
			raw: `{"messages[0].content[1]":false,"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go","earlier":true},{"type":"input_audio","input_audio":{"format":"ogg","data":"QQ=="}}]}]}`,
			want: []struct{ path, field string }{
				{"messages[0].content[1]", "messages[0].content[1]"},
				{"messages[0].content[0].earlier", "earlier"},
				{"messages[0].content[1]", "type"},
			},
		},
		{
			raw: `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go","earlier":true},{"type":"input_audio","input_audio":{"format":"ogg","data":"QQ=="}}]}],"after":true,"messages[0].content[1]":false}`,
			want: []struct{ path, field string }{
				{"messages[0].content[0].earlier", "earlier"},
				{"messages[0].content[1]", "type"},
				{"after", "after"},
				{"messages[0].content[1]", "messages[0].content[1]"},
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

func TestEncodeRequestToolResultOrderingLoss(t *testing.T) {
	// N-CC-9: tool messages are hoisted ahead of the trailing user content.
	// A user turn mixing ordinary content with tool results records exactly
	// one degraded loss when the hoisting does not preserve the source order;
	// a turn carrying only tool results (the normal post-tool-call case)
	// records none.
	cases := []struct {
		name       string
		content    []ir.Block
		wantTurn   []Message
		wantLosses int
	}{
		{
			name: "mixed turn records one degraded loss",
			content: []ir.Block{
				ir.TextBlock{Text: "Answer:"},
				ir.ToolResultBlock{ToolUseID: "call_1", Content: []ir.Block{ir.TextBlock{Text: "Sunny"}}},
			},
			wantTurn: []Message{
				{Role: "tool", Content: "Sunny", ToolCallID: "call_1"},
				{Role: "user", Content: "Answer:"},
			},
			wantLosses: 1,
		},
		{
			name: "pure tool-result turn records no loss",
			content: []ir.Block{
				ir.ToolResultBlock{ToolUseID: "call_1", Content: []ir.Block{ir.TextBlock{Text: "Sunny"}}},
			},
			wantTurn: []Message{
				{Role: "tool", Content: "Sunny", ToolCallID: "call_1"},
			},
			wantLosses: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &ir.Request{
				Model: "gpt-4o-mini",
				Messages: []ir.Message{
					{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Weather?"}}},
					{Role: ir.RoleAssistant, Content: []ir.Block{
						ir.TextBlock{Text: "Checking."},
						ir.ToolUseBlock{ID: "call_1", Name: "weather", Input: json.RawMessage(`"{\"city\":\"Paris\"}"`)},
					}},
					{Role: ir.RoleUser, Content: tc.content},
				},
			}
			out, losses, err := EncodeRequest(req)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			// The turn under test is messages[2]; the fixed prefix renders as
			// exactly two wire messages before it.
			got := out.Messages[2:]
			if len(got) != len(tc.wantTurn) {
				t.Fatalf("turn wire messages:\nwant %+v\ngot  %+v", tc.wantTurn, got)
			}
			for i := range tc.wantTurn {
				if got[i].Role != tc.wantTurn[i].Role || got[i].Content != tc.wantTurn[i].Content ||
					got[i].ToolCallID != tc.wantTurn[i].ToolCallID {
					t.Fatalf("turn wire message %d:\nwant %+v\ngot  %+v", i, tc.wantTurn[i], got[i])
				}
			}
			if len(losses) != tc.wantLosses {
				t.Fatalf("losses:\nwant %d\ngot  %+v", tc.wantLosses, losses)
			}
			if tc.wantLosses > 0 {
				l := losses[0]
				if l.Reason != ir.LossDegraded || l.Path != "messages[2]" || l.Field != "ordering" {
					t.Fatalf("degraded loss: %+v", l)
				}
			}
		})
	}
}

func TestMalformedAndNonImageDataURLsProduceLosses(t *testing.T) {
	wire := &Request{Model: "m", Messages: []Message{{
		Role: "user",
		Content: []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:text/plain;base64,aGVsbG8="}},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png,aGVsbG8="}},
		},
	}}}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	tb, ok := req.Messages[0].Content[0].(ir.TextBlock)
	if !ok || tb.Text != "" || len(tb.Native) != 0 {
		t.Fatalf("unsupported images must leave an empty text block: %+v", req.Messages[0].Content)
	}
	if len(losses) != 2 {
		t.Fatalf("want two semantic losses, got %+v", losses)
	}
	for _, loss := range losses {
		if loss.Reason != ir.LossUnsupportedSemantic {
			t.Fatalf("wrong loss: %+v", loss)
		}
	}
}

func TestToolArgumentsPreserveRawText(t *testing.T) {
	const arguments = "{\"city\":\"\\u0041BC\"}"
	wire := &Request{
		Model: "gpt-4o-mini",
		Messages: []Message{
			{Role: "user", Content: "Weather?"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID: "call_1", Type: "function",
				Function: FunctionWire{Name: "weather", Arguments: arguments},
			}}},
		},
	}

	req, losses, err := DecodeRequest(wire)
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: err=%v losses=%+v", err, losses)
	}
	call, ok := req.Messages[1].Content[0].(ir.ToolUseBlock)
	if !ok {
		t.Fatalf("assistant tool call not mapped: %+v", req.Messages[1].Content)
	}
	if got, want := string(call.Input), `"{\"city\":\"\\u0041BC\"}"`; got != want {
		t.Fatalf("tool input token changed:\nwant %s\ngot  %s", want, got)
	}

	out, losses, err := EncodeRequest(req)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: err=%v losses=%+v", err, losses)
	}
	if got := out.Messages[1].ToolCalls[0].Function.Arguments; got != arguments {
		t.Fatalf("function arguments changed:\nwant %s\ngot  %s", arguments, got)
	}
}

func TestToolChoiceMappings(t *testing.T) {
	named := ToolChoiceWire{
		Type: "function",
	}
	named.Function.Name = "weather"
	cases := []struct {
		name     string
		wire     any
		mode     string
		toolName string
	}{
		{name: "auto", wire: "auto", mode: "auto"},
		{name: "none", wire: "none", mode: "none"},
		{name: "required", wire: "required", mode: "any"},
		{name: "named", wire: named, mode: "tool", toolName: "weather"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := &Request{Model: "m", ToolChoice: tc.wire, Messages: []Message{{Role: "user", Content: "x"}}}
			req, losses, err := DecodeRequest(in)
			if err != nil || len(losses) != 0 {
				t.Fatalf("decode: err=%v losses=%+v", err, losses)
			}
			if req.ToolChoice == nil || req.ToolChoice.Mode != tc.mode || req.ToolChoice.Name != tc.toolName {
				t.Fatalf("decoded choice: %+v", req.ToolChoice)
			}
			out, losses, err := EncodeRequest(req)
			if err != nil || len(losses) != 0 {
				t.Fatalf("encode: err=%v losses=%+v", err, losses)
			}
			switch want := tc.wire.(type) {
			case string:
				if got, ok := out.ToolChoice.(string); !ok || got != want {
					t.Fatalf("encoded choice: %#v", out.ToolChoice)
				}
			case ToolChoiceWire:
				got, ok := out.ToolChoice.(ToolChoiceWire)
				if !ok || got.Type != want.Type || got.Function.Name != want.Function.Name {
					t.Fatalf("encoded choice: %#v", out.ToolChoice)
				}
			}
		})
	}
}

func TestUnsupportedRequestContentProducesLoss(t *testing.T) {
	wire := &Request{
		Model:             "m",
		ParallelToolCalls: ptr(true),
		FunctionCall:      map[string]any{"name": "legacy"},
		Messages: []Message{{
			Role:    "user",
			Content: []any{map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.test/a.wav"}}},
		}},
	}
	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	tb, ok := req.Messages[0].Content[0].(ir.TextBlock)
	if len(req.Messages) != 1 || len(req.Messages[0].Content) != 1 || !ok || tb.Text != "" || len(tb.Native) != 0 {
		t.Fatalf("unsupported content must leave an empty text block: %+v", req.Messages)
	}
	if len(losses) != 2 {
		t.Fatalf("want two losses, got %+v", losses)
	}
	for _, loss := range losses {
		if loss.Reason != ir.LossUnmappedField && loss.Reason != ir.LossUnsupportedSemantic {
			t.Fatalf("unexpected loss: %+v", loss)
		}
	}
}

func TestEncodeToolResultUnsupportedContentRecordsLoss(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "x"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "call_1", Name: "weather", Input: json.RawMessage(`"{}"`)}}},
			{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{
				ToolUseID: "call_1",
				Content:   []ir.Block{ir.TextBlock{Text: "sunny"}, ir.ImageBlock{URL: "https://example.test/weather.png"}},
			}}},
		},
	}
	out, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(out.Messages) != 3 || out.Messages[2].Content != "sunny" {
		t.Fatalf("tool result not rendered: %+v", out.Messages)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("unsupported tool result content needs semantic loss: %+v", losses)
	}
}

func TestWithModelMap(t *testing.T) {
	wire := &Request{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "Hi"}},
	}
	// face -> IR: model name mapped through the table.
	req, _, err := DecodeRequest(wire, WithModelMap(modelmap.Table{"gpt-4o-mini": "gpt-4o"}))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.Model != "gpt-4o" {
		t.Fatalf("decode model not mapped: %q", req.Model)
	}
	// No options: identity passthrough (spec/03 s2).
	reqDefault, _, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("decode default: %v", err)
	}
	if reqDefault.Model != "gpt-4o-mini" {
		t.Fatalf("default must be identity: %q", reqDefault.Model)
	}
	// IR -> face: model name mapped back through the table.
	irReq := &ir.Request{
		Model:    "gpt-4o",
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Hi"}}}},
	}
	out, _, err := EncodeRequest(irReq, WithModelMap(modelmap.Table{"gpt-4o": "gpt-4o-mini"}))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if out.Model != "gpt-4o-mini" {
		t.Fatalf("encode model not mapped: %q", out.Model)
	}
	// The table applies to both response directions too.
	irResp := &ir.Response{ID: "i", Model: "gpt-4o", StopReason: ir.StopEndTurn}
	respOut, _, err := EncodeResponse(irResp, WithModelMap(modelmap.Table{"gpt-4o": "gpt-4o-mini"}))
	if err != nil {
		t.Fatalf("encode response: %v", err)
	}
	if respOut.Model != "gpt-4o-mini" {
		t.Fatalf("encode response model not mapped: %q", respOut.Model)
	}
	wireResp := &Response{
		ID: "i", Model: "gpt-4o-mini",
		Choices: []Choice{{Message: Message{Role: "assistant", Content: "x"}, FinishReason: "stop"}},
	}
	respIn, _, err := DecodeResponse(wireResp, WithModelMap(modelmap.Table{"gpt-4o-mini": "gpt-4o"}))
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if respIn.Model != "gpt-4o" {
		t.Fatalf("decode response model not mapped: %q", respIn.Model)
	}
}

func TestDecodeRequestPreservesAssistantReasoningContent(t *testing.T) {
	wire := &Request{
		Model: "o3-mini",
		Messages: []Message{
			{Role: RoleUser, Content: "Solve this."},
			{
				Role:             RoleAssistant,
				Content:          "The answer is 42.",
				ReasoningContent: "I evaluated the constraints.",
			},
		},
	}

	req, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %#v", losses)
	}
	content := req.Messages[1].Content
	if len(content) != 2 {
		t.Fatalf("assistant blocks = %#v, want thinking then text", content)
	}
	thinking, ok := content[0].(ir.ThinkingBlock)
	if !ok || thinking.Thinking != "I evaluated the constraints." {
		t.Fatalf("first assistant block = %#v, want ThinkingBlock", content[0])
	}
}

func TestDecodeResponseCopiesUsageDetails(t *testing.T) {
	wire := &Response{
		ID: "chatcmpl_usage", Model: "o3-mini",
		Choices: []Choice{{
			Message:      Message{Role: RoleAssistant, Content: "done"},
			FinishReason: FinishReasonStop,
		}},
		Usage: &UsageWire{
			PromptTokens: 1, CompletionTokens: 1,
			PromptTokensDetails: &PromptTokensDetailsWire{CachedTokens: 7},
		},
	}

	resp, _, err := DecodeResponse(wire)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	wire.Usage.PromptTokensDetails.CachedTokens = 99
	if got := *resp.Usage.InputTokensDetails.CachedTokens; got != 7 {
		t.Fatalf("cached token count aliases wire input: got %d, want 7", got)
	}
}

func TestEncodeResponsePreservesExplicitZeroUsageDetail(t *testing.T) {
	zero := int64(0)
	out, _, err := EncodeResponse(&ir.Response{
		ID: "chatcmpl_zero", Model: "o3-mini", StopReason: ir.StopEndTurn,
		Usage: ir.Usage{
			InputTokensDetails: &ir.InputTokensDetails{CachedTokens: &zero},
		},
	})
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	usage := doc["usage"].(map[string]any)
	details := usage["prompt_tokens_details"].(map[string]any)
	if got, ok := details["cached_tokens"].(float64); !ok || got != 0 {
		t.Fatalf("cached_tokens = %#v, want explicit 0", details["cached_tokens"])
	}
}

func TestChatCompletionsRequestControls(t *testing.T) {
	// 1. Conflict between max_tokens and max_completion_tokens returns error
	rawConflict := []byte(`{
		"model": "gpt-5",
		"messages": [{"role": "user", "content": "hi"}],
		"max_tokens": 100,
		"max_completion_tokens": 200
	}`)
	if _, _, err := DecodeRequestJSON(rawConflict); err == nil || !strings.Contains(err.Error(), "cannot specify both max_tokens and max_completion_tokens") {
		t.Fatalf("expected conflict error between max_tokens and max_completion_tokens, got: %v", err)
	}

	// 2. stream_options with unknown field reports unmapped-field loss at stream_options.<field>
	rawUnknownChild := []byte(`{
		"model": "gpt-5",
		"messages": [{"role": "user", "content": "hi"}],
		"stream": true,
		"stream_options": {
			"include_usage": true,
			"future_option": "extra"
		}
	}`)
	_, lossesUnknown, err := DecodeRequestJSON(rawUnknownChild)
	if err != nil {
		t.Fatalf("DecodeRequestJSON failed: %v", err)
	}
	foundUnknown := false
	for _, l := range lossesUnknown {
		if l.Path == "stream_options.future_option" && l.Field == "future_option" && l.Reason == ir.LossUnmappedField {
			foundUnknown = true
		}
	}
	if !foundUnknown {
		t.Fatalf("expected stream_options.future_option unmapped-field loss, got: %+v", lossesUnknown)
	}

	// 3. stream_options non-boolean include_usage returns structural error
	rawInvalidChild := []byte(`{
		"model": "gpt-5",
		"messages": [{"role": "user", "content": "hi"}],
		"stream_options": {
			"include_usage": "not-bool"
		}
	}`)
	if _, _, err := DecodeRequestJSON(rawInvalidChild); err == nil {
		t.Fatalf("expected error for non-boolean include_usage")
	}

	// 4. max_completion_tokens <= 0 returns error
	for _, badVal := range []string{"0", "-1"} {
		rawBad := []byte(fmt.Sprintf(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":%s}`, badVal))
		if _, _, err := DecodeRequestJSON(rawBad); err == nil || !strings.Contains(err.Error(), "max_completion_tokens must be a positive integer") {
			t.Fatalf("expected positive integer error for %s, got %v", badVal, err)
		}
	}

	// 5. null values for store, stream, stream_options decode and round-trip to null
	rawNulls := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"store":null,"stream":null,"stream_options":null}`)
	reqNulls, lossesNulls, err := DecodeRequestJSON(rawNulls)
	if err != nil || len(lossesNulls) != 0 {
		t.Fatalf("decode nulls failed: err=%v, losses=%v", err, lossesNulls)
	}
	encNulls, _, err := EncodeRequest(reqNulls)
	if err != nil {
		t.Fatalf("encode nulls failed: %v", err)
	}
	bytesNulls, _ := json.Marshal(encNulls)
	var docNulls map[string]any
	_ = json.Unmarshal(bytesNulls, &docNulls)
	if val, ok := docNulls["store"]; !ok || val != nil {
		t.Fatalf("expected explicit null for store, got %v (ok=%v)", val, ok)
	}
	if val, ok := docNulls["stream"]; !ok || val != nil {
		t.Fatalf("expected explicit null for stream, got %v (ok=%v)", val, ok)
	}
	if val, ok := docNulls["stream_options"]; !ok || val != nil {
		t.Fatalf("expected explicit null for stream_options, got %v (ok=%v)", val, ok)
	}

	// 6. stream_options does not leak unknown fields into native value or encode
	reqUnknown, _, _ := DecodeRequestJSON(rawUnknownChild)
	for _, n := range reqUnknown.Native {
		if n.Kind == ir.NativeKindStreamOptions {
			if strings.Contains(n.Value, "future_option") {
				t.Fatalf("native stream_options leaked unknown field: %s", n.Value)
			}
		}
	}
	encUnknown, _, _ := EncodeRequest(reqUnknown)
	bytesUnknown, _ := json.Marshal(encUnknown)
	if strings.Contains(string(bytesUnknown), "future_option") {
		t.Fatalf("encoded stream_options leaked unknown field: %s", string(bytesUnknown))
	}
}

// TestRequestUnmarshalTypeErrorNamesField pins the encoding/json type-error
// text for members that Request.UnmarshalJSON decodes through an intermediate
// value: the message must still name the offending member.
func TestRequestUnmarshalTypeErrorNamesField(t *testing.T) {
	for _, tc := range []struct{ raw, wantField, wantType string }{
		{`{"model":"m","messages":[],"parallel_tool_calls":"true"}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","messages":[],"parallel_tool_calls":1}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","messages":[],"parallel_tool_calls":{}}`, "parallel_tool_calls", "bool"},
		{`{"model":"m","messages":[],"prompt_cache_key":5}`, "prompt_cache_key", "string"},
		{`{"model":"m","messages":[],"prompt_cache_key":[]}`, "prompt_cache_key", "string"},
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
