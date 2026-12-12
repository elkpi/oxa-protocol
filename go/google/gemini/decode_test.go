package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func mustDecodeRequest(t *testing.T, raw string, opts ...Option) (*ir.Request, []ir.Loss) {
	t.Helper()
	req, losses, err := DecodeRequestJSON([]byte(raw), opts...)
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	return req, losses
}

func TestDecodeRequestText(t *testing.T) {
	req, losses := mustDecodeRequest(t, `{"model":"gemini-2.5-flash",
		"systemInstruction":{"parts":[{"text":"Be brief."}]},
		"contents":[{"role":"user","parts":[{"text":"Hello"}]}],
		"generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}`)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if req.Model != "gemini-2.5-flash" || len(req.System) != 1 || req.System[0].Text != "Be brief." {
		t.Fatalf("request = %+v", req)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != ir.RoleUser || len(req.Messages[0].Content) != 1 {
		t.Fatalf("messages = %+v", req.Messages)
	}
	text, ok := req.Messages[0].Content[0].(ir.TextBlock)
	if !ok || text.Text != "Hello" {
		t.Fatalf("content = %+v", req.Messages[0].Content[0])
	}
	if req.Params.Temperature == nil || *req.Params.Temperature != 0.2 {
		t.Fatalf("temperature = %+v", req.Params.Temperature)
	}
	if req.Params.MaxTokens == nil || *req.Params.MaxTokens != 64 {
		t.Fatalf("max tokens = %+v", req.Params.MaxTokens)
	}
	if len(req.Params.StopSequences) != 1 || req.Params.StopSequences[0] != "END" {
		t.Fatalf("stop sequences = %+v", req.Params.StopSequences)
	}
}

func TestDecodeRequestToolLoop(t *testing.T) {
	req, losses := mustDecodeRequest(t, `{"contents":[
	 {"role":"user","parts":[{"text":"Weather in Paris?"}]},
	 {"role":"model","parts":[
	   {"text":"Checking.","thoughtSignature":"SIG_TEXT"},
	   {"functionCall":{"name":"weather","args":{"city":"Paris"},"id":"native_1"},"thoughtSignature":"SIG_CALL"}]},
	 {"role":"user","parts":[
	   {"functionResponse":{"name":"weather","response":{"output":"18 C"},"id":"native_1"}}]}]}`)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	assistant := req.Messages[1]
	text, ok := assistant.Content[0].(ir.TextBlock)
	if !ok || text.Signature != "SIG_TEXT" {
		t.Fatalf("text = %+v", assistant.Content[0])
	}
	call, ok := assistant.Content[1].(ir.ToolUseBlock)
	if !ok || call.ID != "native_1" || call.Name != "weather" || call.Signature != "SIG_CALL" {
		t.Fatalf("call = %+v", assistant.Content[1])
	}
	if string(call.Input) != `"{\"city\":\"Paris\"}"` {
		t.Fatalf("input = %s", call.Input)
	}
	result, ok := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if !ok || result.ToolUseID != "native_1" || result.IsError {
		t.Fatalf("result = %+v", req.Messages[2].Content[0])
	}
	if textBlock, ok := result.Content[0].(ir.TextBlock); !ok || textBlock.Text != "18 C" {
		t.Fatalf("result content = %+v", result.Content)
	}
	if len(result.Native) != 1 || result.Native[0].Kind != "function_response" {
		t.Fatalf("result native = %+v", result.Native)
	}
}

func TestDecodeRequestNativeTools(t *testing.T) {
	req, losses := mustDecodeRequest(t, `{"contents":[{"role":"user","parts":[{"text":"Go"}]}],
	 "tools":[{"googleSearch":{}},{"functionDeclarations":[{"name":"clock","description":"Time",
	   "parameters":{"type":"OBJECT","properties":{"tz":{"type":"STRING"}},"propertyOrdering":["tz"]}}]}],
	 "safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_MEDIUM_AND_ABOVE"}],
	 "generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true},"topK":40}}`)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if len(req.Tools) != 2 {
		t.Fatalf("tools = %+v", req.Tools)
	}
	native := req.Tools[0]
	if native.Type != ir.ToolTypeNative || native.Name != "googleSearch" || native.Source != "google" || native.Definition != `{"googleSearch":{}}` {
		t.Fatalf("native = %+v", native)
	}
	fn := req.Tools[1]
	if fn.Type != ir.ToolTypeFunction || fn.Name != "clock" || fn.Description != "Time" {
		t.Fatalf("function = %+v", fn)
	}
	if string(fn.InputSchema) != `{"type":"OBJECT","properties":{"tz":{"type":"STRING"}},"propertyOrdering":["tz"]}` {
		t.Fatalf("schema = %s", fn.InputSchema)
	}
	if req.Params.ReasoningEffort != "high" {
		t.Fatalf("effort = %q", req.Params.ReasoningEffort)
	}
	kinds := map[string]bool{}
	for _, n := range req.Native {
		kinds[n.Kind] = true
	}
	for _, want := range []string{"safety_settings", "top_k", "thinking_level", "thinking_include_thoughts"} {
		if !kinds[want] {
			t.Fatalf("missing native kind %s in %+v", want, req.Native)
		}
	}
}

func TestDecodeRequestMultimodal(t *testing.T) {
	req, losses := mustDecodeRequest(t, `{"contents":[{"role":"user","parts":[
	 {"inlineData":{"mimeType":"image/png","data":"AAA"}},
	 {"inlineData":{"mimeType":"application/pdf","data":"BBB"}},
	 {"fileData":{"mimeType":"image/png","fileUri":"https://x/y.png"}},
	 {"inlineData":{"mimeType":"audio/wav","data":"CCC","displayName":"clip"}},
	 {"text":"ok","videoMetadata":{"fps":30}}]}]}`)
	if len(req.Messages[0].Content) != 5 {
		t.Fatalf("content = %+v", req.Messages[0].Content)
	}
	if _, ok := req.Messages[0].Content[0].(ir.ImageBlock); !ok {
		t.Fatalf("first = %+v", req.Messages[0].Content[0])
	}
	if _, ok := req.Messages[0].Content[1].(ir.DocumentBlock); !ok {
		t.Fatalf("second = %+v", req.Messages[0].Content[1])
	}
	if img, ok := req.Messages[0].Content[2].(ir.ImageBlock); !ok || img.URL != "https://x/y.png" {
		t.Fatalf("third = %+v", req.Messages[0].Content[2])
	}
	if audio, ok := req.Messages[0].Content[3].(ir.AudioBlock); !ok || audio.Source.Data != "CCC" {
		t.Fatalf("fourth = %+v", req.Messages[0].Content[3])
	}
	got := map[string]bool{}
	for _, l := range losses {
		got[l.Path+"|"+l.Field+"|"+string(l.Reason)] = true
	}
	for _, want := range []string{
		"contents[0].parts[3].inlineData.displayName|displayName|unmapped-field",
		"contents[0].parts[4].videoMetadata|videoMetadata|unmapped-field",
	} {
		if !got[want] {
			t.Fatalf("missing loss %s in %+v", want, losses)
		}
	}
}

func TestDecodeRequestMissingModelUsesOption(t *testing.T) {
	req, _ := mustDecodeRequest(t, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		WithRequestModel("gemini-3-pro"))
	if req.Model != "gemini-3-pro" {
		t.Fatalf("model = %q", req.Model)
	}
	req, _ = mustDecodeRequest(t, `{"model":"body","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
		WithRequestModel("option"))
	if req.Model != "body" {
		t.Fatalf("body model must win, got %q", req.Model)
	}
}

func TestDecodeRequestSchemaDialectConflict(t *testing.T) {
	_, _, err := DecodeRequestJSON([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[{"name":"f","parameters":{},"parametersJsonSchema":{}}]}]}`))
	if err == nil {
		t.Fatal("expected a structural error")
	}
}

func TestDecodeRequestToolPairingMismatch(t *testing.T) {
	_, _, err := DecodeRequestJSON([]byte(`{"contents":[
	 {"role":"model","parts":[{"functionCall":{"name":"weather","args":{}}}]},
	 {"role":"user","parts":[{"functionResponse":{"name":"clock","response":{"output":"x"}}}]}]}`))
	if err == nil {
		t.Fatal("expected a structural error")
	}
}

func mustDecodeResponse(t *testing.T, raw string) (*ir.Response, []ir.Loss) {
	t.Helper()
	resp, losses, err := DecodeResponseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeResponseJSON: %v", err)
	}
	return resp, losses
}

func TestDecodeResponseSignedText(t *testing.T) {
	resp, losses := mustDecodeResponse(t, `{"responseId":"resp_1","modelVersion":"gemini-3-pro",
	 "candidates":[{"index":0,"content":{"role":"model","parts":[
	   {"text":"Thinking...","thought":true},{"text":"Answer."},{"text":"","thoughtSignature":"SIG_END"}]},
	  "finishReason":"STOP"}],
	 "usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":7,
	  "cachedContentTokenCount":2,"totalTokenCount":22}}`)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if resp.ID != "resp_1" || resp.Model != "gemini-3-pro" || resp.StopReason != ir.StopEndTurn {
		t.Fatalf("response = %+v", resp)
	}
	if len(resp.Content) != 2 {
		t.Fatalf("content = %+v", resp.Content)
	}
	if _, ok := resp.Content[0].(ir.ThinkingBlock); !ok {
		t.Fatalf("first = %+v", resp.Content[0])
	}
	text, ok := resp.Content[1].(ir.TextBlock)
	if !ok || text.Text != "Answer." || text.Signature != "SIG_END" {
		t.Fatalf("second = %+v", resp.Content[1])
	}
	if resp.Usage.OutputTokens != 12 {
		t.Fatalf("output tokens = %d", resp.Usage.OutputTokens)
	}
	if resp.Usage.OutputTokensDetails == nil || resp.Usage.OutputTokensDetails.ReasoningTokens == nil ||
		*resp.Usage.OutputTokensDetails.ReasoningTokens != 7 {
		t.Fatalf("reasoning tokens = %+v", resp.Usage.OutputTokensDetails)
	}
	if resp.Usage.InputTokensDetails == nil || *resp.Usage.InputTokensDetails.CachedTokens != 2 {
		t.Fatalf("cached tokens = %+v", resp.Usage.InputTokensDetails)
	}
}

func TestDecodeResponseToolCallsAndUsage(t *testing.T) {
	resp, losses := mustDecodeResponse(t, `{"responseId":"resp_2","modelVersion":"gemini-3-pro",
	 "candidates":[{"index":0,"content":{"role":"model","parts":[
	   {"functionCall":{"name":"weather","args":{"city":"Paris"}},"thoughtSignature":"SIG_FIRST"},
	   {"functionCall":{"name":"clock","args":{"tz":"UTC"}}}]},"finishReason":"STOP"}],
	 "usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":3}}`)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if resp.StopReason != ir.StopToolUse || len(resp.Content) != 2 {
		t.Fatalf("response = %+v", resp)
	}
	first, ok := resp.Content[0].(ir.ToolUseBlock)
	if !ok || first.ID != "gemini_call_0_0" || first.Signature != "SIG_FIRST" {
		t.Fatalf("first = %+v", resp.Content[0])
	}
	second, ok := resp.Content[1].(ir.ToolUseBlock)
	if !ok || second.ID != "gemini_call_0_1" || second.Signature != "" {
		t.Fatalf("second = %+v", resp.Content[1])
	}
	if resp.Usage.OutputTokens != 3 {
		t.Fatalf("output tokens = %d", resp.Usage.OutputTokens)
	}
}

func TestDecodeResponseBlockedPrompt(t *testing.T) {
	resp, losses := mustDecodeResponse(t, `{"promptFeedback":{"blockReason":"SAFETY",
	 "safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"HIGH"}]}}`)
	if resp.StopReason != ir.StopRefusal || len(resp.Content) != 0 {
		t.Fatalf("response = %+v", resp)
	}
	got := map[string]bool{}
	for _, l := range losses {
		got[l.Path+"|"+l.Field+"|"+string(l.Reason)] = true
	}
	for _, want := range []string{
		"promptFeedback.blockReason|blockReason|degraded",
		"promptFeedback.safetyRatings[0].category|category|unmapped-field",
		"promptFeedback.safetyRatings[0].probability|probability|unmapped-field",
	} {
		if !got[want] {
			t.Fatalf("missing loss %s in %+v", want, losses)
		}
	}
}

func TestDecodeResponseFinishReasons(t *testing.T) {
	cases := []struct {
		reason  string
		want    ir.StopReason
		losses  int
		details []string
	}{
		{"MAX_TOKENS", ir.StopMaxTokens, 0, nil},
		{"SAFETY", ir.StopRefusal, 1, []string{"filtered finish reason SAFETY has no IR equivalent"}},
		{"OTHER", ir.StopOther, 1, []string{"unmapped finish reason OTHER"}},
	}
	for _, tc := range cases {
		resp, losses := mustDecodeResponse(t, `{"responseId":"r","modelVersion":"m","candidates":[
		 {"index":0,"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":"`+tc.reason+`"}]}`)
		if resp.StopReason != tc.want || len(losses) != tc.losses {
			t.Fatalf("%s: response=%+v losses=%+v", tc.reason, resp, losses)
		}
		for i, detail := range tc.details {
			if losses[i].Detail != detail {
				t.Fatalf("%s detail = %q", tc.reason, losses[i].Detail)
			}
		}
	}
}

func TestDecodeResponseDropsExtraCandidates(t *testing.T) {
	_, losses := mustDecodeResponse(t, `{"responseId":"r","modelVersion":"m","candidates":[
	 {"index":0,"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":"STOP"},
	 {"index":1,"content":{"role":"model","parts":[{"text":"y"}]},"finishReason":"STOP"}]}`)
	if len(losses) != 1 || losses[0].Path != "candidates[1]" ||
		losses[0].Detail != "additional candidates are not represented" {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestDecodeResponseMalformedExtraCandidateDoesNotDropFirst(t *testing.T) {
	body := `{"responseId":"r1","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"},{"index":1,"content":{"role":"model","parts":[{"inlineData":{"mimeType":null,"data":"abc"}}]},"finishReason":"STOP"}]}`
	resp, losses, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatalf("DecodeResponseJSON: %v", err)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("content = %+v", resp.Content)
	}
	tb, ok := resp.Content[0].(ir.TextBlock)
	if !ok || tb.Text != "ok" {
		t.Fatalf("content[0] = %+v", resp.Content[0])
	}
	if len(losses) != 1 || losses[0].Path != "candidates[1]" ||
		losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestExtraCandidatePreservesRetainedToolInputBytes(t *testing.T) {
	body := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{ "x": "<tag>&", "n": 1.00 }}}]},"finishReason":"STOP"},{"content":{"parts":[{"inlineData":{"mimeType":null}}]}}]}`
	resp, _, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var input string
	if err := json.Unmarshal(resp.Content[0].(ir.ToolUseBlock).Input, &input); err != nil {
		t.Fatal(err)
	}
	if input != `{ "x": "<tag>&", "n": 1.00 }` {
		t.Fatalf("input = %q", input)
	}
	decoder := NewStreamDecoder()
	events, err := decoder.FeedJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if delta, ok := event.(ir.ContentBlockDelta); ok {
			if tool, ok := delta.Delta.(ir.InputJSONDelta); ok {
				if err := json.Unmarshal(tool.PartialJSON, &input); err != nil {
					t.Fatal(err)
				}
				if input != `{ "x": "<tag>&", "n": 1.00 }` {
					t.Fatalf("stream input = %q", input)
				}
				return
			}
		}
	}
	t.Fatal("missing tool input delta")
}

func TestResponseLossesFollowSourceOrder(t *testing.T) {
	body := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{},"callExtra":null},"partExtra":false},{"functionResponse":{"id":"c","name":"f","response":{"output":"ok"},"parts":[{"text":"detail","nestedExtra":1}],"afterParts":0}}]},"finishReason":"STOP"}]}`
	_, losses, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"callExtra", "partExtra", "nestedExtra", "afterParts"}
	got := make([]string, len(losses))
	for i, loss := range losses {
		got[i] = loss.Field
	}
	if len(got) != len(want) {
		t.Fatalf("fields = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fields = %#v", got)
		}
	}
}

func TestResponseFunctionResultHasNoNative(t *testing.T) {
	body := `{"responseId":"resp_fr","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}`
	resp, losses, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	result, ok := resp.Content[1].(ir.ToolResultBlock)
	if !ok {
		t.Fatalf("content = %+v", resp.Content)
	}
	if len(result.Native) != 0 {
		t.Fatalf("response tool result carried native: %+v", result.Native)
	}
}

func TestResponseToolAudioIsOmitted(t *testing.T) {
	body := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}},{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]}}]},"finishReason":"STOP"}]}`
	resp, losses, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := resp.Content[1].(ir.ToolResultBlock)
	if !ok || len(result.Content) != 0 {
		t.Fatalf("unexpected response content: %#v", resp.Content)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses: %+v", losses)
	}
	if losses[0].Path != "candidates[0].content.parts[1].functionResponse.parts[0]" {
		t.Fatalf("loss path: %s", losses[0].Path)
	}
	if losses[0].Detail != audioLossDetail {
		t.Fatalf("loss detail: %q", losses[0].Detail)
	}
}

func TestResponseAudioUsesAudioLossDetail(t *testing.T) {
	body := `{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}]}`
	_, losses, err := DecodeResponseJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Detail != audioLossDetail {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestImageMediaMetadataReportsLosses(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"QQ==","displayName":"clip","extra":1}},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf","other":2}}]}]}`
	_, losses, err := DecodeRequestJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"contents[0].parts[0].inlineData.displayName",
		"contents[0].parts[0].inlineData.extra",
		"contents[0].parts[1].fileData.other",
	}
	got := make([]string, len(losses))
	for i, loss := range losses {
		got[i] = loss.Path
	}
	if len(got) != len(want) {
		t.Fatalf("paths = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paths = %#v", got)
		}
	}
}

func TestTypedMediaDecoderAcceptsConstructedParts(t *testing.T) {
	wire := &Request{Model: "m", Contents: []Content{{
		Role: "user",
		Parts: []Part{
			{InlineData: &Blob{MimeType: "audio/wav", Data: "QQ=="}},
			{InlineData: &Blob{MimeType: "image/png", Data: "QQ=="}},
			{FileData: &FileData{MimeType: "audio/wav", FileURI: "fixture"}},
		},
	}}}
	if _, _, err := DecodeRequest(wire); err != nil {
		t.Fatal(err)
	}
}

func TestMediaRequiresStringMimeType(t *testing.T) {
	for _, part := range []string{
		`{"inlineData":{"data":"QQ=="}}`,
		`{"inlineData":{"mimeType":42,"data":"QQ=="}}`,
		`{"inlineData":{"mimeType":null,"data":"QQ=="}}`,
		`{"inlineData":{"mimeType":"","data":"QQ=="}}`,
		`{"fileData":{"fileUri":"fixture"}}`,
		`{"fileData":{"mimeType":"","fileUri":"fixture"}}`,
	} {
		body := `{"model":"m","contents":[{"role":"user","parts":[` + part + `]}]}`
		if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
			t.Errorf("accepted media without a string mimeType: %s", part)
		}
	}
}

func TestDecodeRequestRejectsNullAudioSource(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"inlineData":null,"fileData":{"mimeType":"audio/wav","fileUri":"fixture"}}]}]}`
	if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
		t.Fatal("accepted an explicit null audio source")
	}
}

func TestDroppedModelAudioAbsorbsUnknownFields(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}]}`
	_, losses, err := DecodeRequestJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Path != "contents[1].parts[0]" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
	if losses[0].Detail != "Gemini part has no supported IR representation" {
		t.Fatalf("request assistant audio detail = %q", losses[0].Detail)
	}
}

func TestDottedUnknownFieldKeepsNestedLossOrder(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}],"contents[0].parts[0].inlineData.nested":false}`
	_, losses, err := DecodeRequestJSON([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(losses))
	for i, loss := range losses {
		got[i] = loss.Path
	}
	want := []string{
		"contents[0].parts[0].inlineData.nested",
		"contents[0].parts[0].sibling",
		"contents[0].parts[0].inlineData.nested",
	}
	if len(got) != len(want) {
		t.Fatalf("paths = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paths = %#v", got)
		}
	}
	if losses[0].Field != "nested" || losses[2].Field != losses[2].Path {
		t.Fatalf("fields = %+v", losses)
	}
}

func TestDecodeRequestRejectsConflictingToolAudioSources(t *testing.T) {
	body := `{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"name":"f","id":"c"}}]},{"role":"user","parts":[{"functionResponse":{"name":"f","id":"c","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"fileData":{"mimeType":"audio/wav","fileUri":"fixture"}}]}}]}]}`
	if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
		t.Fatal("accepted conflicting tool audio sources")
	}
}

func TestDecodeRequestRejectsMissingAudioSourceValue(t *testing.T) {
	for _, part := range []string{
		`{"inlineData":{"mimeType":"audio/wav"}}`,
		`{"fileData":{"mimeType":"audio/wav"}}`,
	} {
		body := `{"model":"m","contents":[{"role":"user","parts":[` + part + `]}]}`
		if _, _, err := DecodeRequestJSON([]byte(body)); err == nil {
			t.Errorf("accepted audio without a source value: %s", part)
		}
	}
}
