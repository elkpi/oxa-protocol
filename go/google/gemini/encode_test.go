package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func mustEncodeRequest(t *testing.T, req *ir.Request, opts ...Option) (*Request, []ir.Loss) {
	t.Helper()
	wire, losses, err := EncodeRequest(req, opts...)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	return wire, losses
}

func TestEncodeRequestRejectsInvalidAudio(t *testing.T) {
	request := func(block ir.AudioBlock) *ir.Request {
		return &ir.Request{Model: "m", Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{block},
		}}}
	}
	if _, _, err := EncodeRequest(request(ir.AudioBlock{
		Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav"},
	})); err == nil {
		t.Fatal("accepted empty inline audio data")
	}
	if _, _, err := EncodeRequest(request(ir.AudioBlock{
		Source: ir.AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="},
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceOpenAI,
			Kind:   ir.NativeKindPromptCacheBreakpoint,
			Value:  "{}",
		}},
	})); err == nil {
		t.Fatal("accepted prompt_cache_breakpoint on an audio block")
	}
}

func TestEncodeRequestTextOmitModel(t *testing.T) {
	irReq, _ := mustDecodeRequest(t, `{"model":"gemini-2.5-flash",
		"systemInstruction":{"parts":[{"text":"Be brief."}]},
		"contents":[{"role":"user","parts":[{"text":"Hello"}]}],
		"generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}`)
	wire, losses := mustEncodeRequest(t, irReq)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if wire.Model != "" {
		t.Fatalf("model must not be written, got %q", wire.Model)
	}
	if wire.SystemInstruction == nil || wire.SystemInstruction.Parts[0].Text == nil ||
		*wire.SystemInstruction.Parts[0].Text != "Be brief." {
		t.Fatalf("system = %+v", wire.SystemInstruction)
	}
	if wire.GenerationConfig == nil || wire.GenerationConfig.MaxOutputTokens == nil ||
		*wire.GenerationConfig.MaxOutputTokens != 64 {
		t.Fatalf("generation = %+v", wire.GenerationConfig)
	}
}

func TestEncodeRequestToolLoopOmitsSyntheticID(t *testing.T) {
	irReq, _ := mustDecodeRequest(t, `{"contents":[
	 {"role":"user","parts":[{"text":"Weather?"}]},
	 {"role":"model","parts":[
	   {"text":"Checking.","thoughtSignature":"SIG_TEXT"},
	   {"functionCall":{"name":"weather","args":{"city":"Paris"}},"thoughtSignature":"SIG_CALL"}]},
	 {"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"output":"18 C"}}}]}]}`)
	wire, losses := mustEncodeRequest(t, irReq)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	call := wire.Contents[1].Parts[1].FunctionCall
	if call == nil || call.ID != "" || call.Name != "weather" {
		t.Fatalf("call = %+v", wire.Contents[1].Parts[1])
	}
	if string(call.Args) != `{"city":"Paris"}` {
		t.Fatalf("args = %s", call.Args)
	}
	result := wire.Contents[2].Parts[0].FunctionResponse
	if result == nil || result.ID != "" || result.Name != "weather" {
		t.Fatalf("result = %+v", wire.Contents[2].Parts[0])
	}
	if string(result.Response) != `{"output":"18 C"}` {
		t.Fatalf("response = %s", result.Response)
	}
}

func TestEncodeRequestNativeToolsWritesMemberObjects(t *testing.T) {
	irReq, _ := mustDecodeRequest(t, `{"contents":[{"role":"user","parts":[{"text":"Go"}]}],
	 "tools":[{"googleSearch":{}},{"functionDeclarations":[{"name":"clock","description":"Time",
	   "parameters":{"type":"OBJECT","properties":{"tz":{"type":"STRING"}},"propertyOrdering":["tz"]}}]}],
	 "safetySettings":[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_MEDIUM_AND_ABOVE"}],
	 "generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true},"topK":40}}`)
	wire, losses := mustEncodeRequest(t, irReq)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(doc["tools"], &tools); err != nil {
		t.Fatalf("tools: %v", err)
	}
	if string(tools[0]["googleSearch"]) != `{}` {
		t.Fatalf("native member = %s", tools[0]["googleSearch"])
	}
	if !strings.Contains(string(tools[1]["functionDeclarations"]), `"propertyOrdering":["tz"]`) {
		t.Fatalf("function declaration = %s", tools[1]["functionDeclarations"])
	}
	if string(doc["safetySettings"]) != `[{"category":"HARM_CATEGORY_HARASSMENT","threshold":"BLOCK_MEDIUM_AND_ABOVE"}]` {
		t.Fatalf("safety = %s", doc["safetySettings"])
	}
	if wire.GenerationConfig.TopK == nil || *wire.GenerationConfig.TopK != 40 {
		t.Fatalf("topK = %+v", wire.GenerationConfig.TopK)
	}
	if wire.GenerationConfig.ThinkingConfig.ThinkingLevel != "HIGH" ||
		wire.GenerationConfig.ThinkingConfig.IncludeThoughts == nil ||
		!*wire.GenerationConfig.ThinkingConfig.IncludeThoughts {
		t.Fatalf("thinking = %+v", wire.GenerationConfig.ThinkingConfig)
	}
}

func TestEncodeRequestMergesAdjacentSameRole(t *testing.T) {
	req := &ir.Request{Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "one"}}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "two"}}},
	}}
	wire, hits := mustEncodeRequest(t, req)
	if len(hits) != 0 || len(wire.Contents) != 1 || len(wire.Contents[0].Parts) != 2 {
		t.Fatalf("wire = %+v losses = %+v", wire, hits)
	}
}

func TestEncodeRequestDoesNotMergeToolResultTurn(t *testing.T) {
	req := &ir.Request{Messages: []ir.Message{
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "q"}}},
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.TextBlock{Text: "calling", Signature: "S"},
			ir.ToolUseBlock{ID: "native_1", Name: "f", Input: json.RawMessage(`"{}"`), Signature: "S2"},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{
			ir.ToolResultBlock{ToolUseID: "native_1", Content: []ir.Block{ir.TextBlock{Text: "r"}}},
		}},
		{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "next"}}},
	}}
	wire, losses := mustEncodeRequest(t, req)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if len(wire.Contents) != 4 {
		t.Fatalf("tool-result turn must stay separate, got %d contents", len(wire.Contents))
	}
	result := wire.Contents[2].Parts[0].FunctionResponse
	if result == nil || result.ID != "native_1" {
		t.Fatalf("native id must be written, got %+v", wire.Contents[2].Parts[0])
	}
}

func TestEncodeRequestDeveloperSystemDegraded(t *testing.T) {
	req := &ir.Request{System: []ir.SystemBlock{{Text: "dev", Role: ir.SystemRoleDeveloper}}}
	_, losses := mustEncodeRequest(t, req)
	if len(losses) != 1 || losses[0].Path != "system[0]" || losses[0].Field != "role" ||
		losses[0].Reason != ir.LossDegraded {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestEncodeRequestToolChoiceModes(t *testing.T) {
	fnTool := ir.Tool{Name: "f"}
	cases := []struct {
		choice *ir.ToolChoice
		tools  []ir.Tool
		mode   string
		names  []string
		hits   int
		detail string
	}{
		{&ir.ToolChoice{Mode: ir.ToolChoiceAuto}, nil, "AUTO", nil, 0, ""},
		{&ir.ToolChoice{Mode: ir.ToolChoiceNone}, nil, "NONE", nil, 0, ""},
		{&ir.ToolChoice{Mode: ir.ToolChoiceAny}, nil, "ANY", nil, 0, ""},
		{&ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "f"}, []ir.Tool{fnTool}, "ANY", []string{"f"}, 0, ""},
		{&ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "f", DisableParallel: boolPtr(true)}, []ir.Tool{fnTool}, "ANY", []string{"f"}, 1, "Gemini has no parallel tool switch"},
		{&ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: "f", ToolType: ir.ToolTypeCustom}, nil, "", nil, 1, "Gemini tool choice names a dropped tool"},
	}
	for _, tc := range cases {
		req := &ir.Request{Tools: tc.tools, ToolChoice: tc.choice}
		wire, losses := mustEncodeRequest(t, req)
		if tc.mode == "" {
			if wire.ToolConfig != nil {
				t.Fatalf("choice %+v -> dropped choice must omit toolConfig, got %+v", tc.choice, wire.ToolConfig)
			}
		} else if wire.ToolConfig == nil || wire.ToolConfig.FunctionCallingConfig == nil ||
			wire.ToolConfig.FunctionCallingConfig.Mode != tc.mode {
			t.Fatalf("choice %+v -> %+v", tc.choice, wire.ToolConfig)
		} else if len(wire.ToolConfig.FunctionCallingConfig.AllowedFunctionNames) != len(tc.names) {
			t.Fatalf("names = %+v", wire.ToolConfig.FunctionCallingConfig.AllowedFunctionNames)
		}
		if len(losses) != tc.hits {
			t.Fatalf("losses = %+v", losses)
		}
		if tc.detail != "" && losses[0].Detail != tc.detail {
			t.Fatalf("detail = %q", losses[0].Detail)
		}
	}
}

func boolPtr(v bool) *bool { return &v }

func TestEncodeRequestParamsAndNativeOptions(t *testing.T) {
	req := &ir.Request{
		Params: ir.Params{
			ReasoningEffort: "max",
			Verbosity:       "high",
			ResponseFormat:  &ir.ResponseFormat{Type: "json_schema", Name: "x", Schema: json.RawMessage(`{"type":"object"}`)},
		},
		Metadata: map[string]string{"k": "v"},
	}
	wire, losses := mustEncodeRequest(t, req)
	if wire.GenerationConfig.ResponseMimeType != "application/json" ||
		string(wire.GenerationConfig.ResponseJSONSchema) != `{"type":"object"}` {
		t.Fatalf("format = %+v", wire.GenerationConfig)
	}
	if wire.GenerationConfig.ThinkingConfig == nil ||
		wire.GenerationConfig.ThinkingConfig.ThinkingLevel != "XHIGH" {
		t.Fatalf("thinking = %+v", wire.GenerationConfig.ThinkingConfig)
	}
	want := map[string]bool{
		"params.reasoning_effort|reasoning_effort|degraded": true,
		"params.verbosity|verbosity|unmapped-field":         true,
		"metadata|metadata|unmapped-field":                  true,
		"params.response_format.name|name|unmapped-field":   true,
	}
	got := map[string]bool{}
	for _, l := range losses {
		got[l.Path+"|"+l.Field+"|"+string(l.Reason)] = true
	}
	for key := range want {
		if !got[key] {
			t.Fatalf("missing %s in %+v", key, losses)
		}
	}
}

func TestEncodeRequestUnsignedFunctionCallDegraded(t *testing.T) {
	req := &ir.Request{Messages: []ir.Message{
		{Role: ir.RoleAssistant, Content: []ir.Block{
			ir.ToolUseBlock{ID: "native_1", Name: "f", Input: json.RawMessage(`"{}"`)},
		}},
	}}
	_, losses := mustEncodeRequest(t, req)
	if len(losses) != 1 || losses[0].Field != "signature" || losses[0].Reason != ir.LossDegraded ||
		losses[0].Detail != "function call history carries no thought signature" {
		t.Fatalf("losses = %+v", losses)
	}
}

func mustEncodeResponse(t *testing.T, resp *ir.Response) (*Response, []ir.Loss) {
	t.Helper()
	wire, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	return wire, losses
}

func TestEncodeResponseTextAndSignature(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{
		ir.ThinkingBlock{Thinking: "t"},
		ir.TextBlock{Text: "A.", Signature: "SIG"},
	}}
	wire, losses := mustEncodeResponse(t, resp)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if wire.ResponseID != "r" || wire.ModelVersion != "m" || wire.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("wire = %+v", wire)
	}
	parts := wire.Candidates[0].Content.Parts
	if parts[0].Thought == nil || !*parts[0].Thought {
		t.Fatalf("thinking part = %+v", parts[0])
	}
	if parts[1].Text == nil || *parts[1].Text != "A." || parts[1].ThoughtSignature == nil ||
		*parts[1].ThoughtSignature != "SIG" {
		t.Fatalf("text part = %+v", parts[1])
	}
}

func TestEncodeResponseToolCallsWithSignature(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopToolUse, Content: []ir.Block{
		ir.ToolUseBlock{ID: "gemini_call_0_0", Name: "f", Input: json.RawMessage(`"{\"a\":1}"`), Signature: "SIG"},
	}}
	wire, losses := mustEncodeResponse(t, resp)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	call := wire.Candidates[0].Content.Parts[0].FunctionCall
	if call == nil || call.ID != "" || call.Name != "f" ||
		wire.Candidates[0].Content.Parts[0].ThoughtSignature == nil {
		t.Fatalf("part = %+v", wire.Candidates[0].Content.Parts[0])
	}
	if wire.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("finish = %q", wire.Candidates[0].FinishReason)
	}
}

func TestEncodeResponseUsageSplitsThoughts(t *testing.T) {
	reasoning := int64(7)
	cached := int64(2)
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Usage: ir.Usage{InputTokens: 10, OutputTokens: 12,
			InputTokensDetails:  &ir.InputTokensDetails{CachedTokens: &cached},
			OutputTokensDetails: &ir.OutputTokensDetails{ReasoningTokens: &reasoning}}}
	wire, losses := mustEncodeResponse(t, resp)
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	u := wire.UsageMetadata
	if u.CandidatesTokenCount == nil || *u.CandidatesTokenCount != 5 ||
		u.ThoughtsTokenCount == nil || *u.ThoughtsTokenCount != 7 ||
		u.PromptTokenCount == nil || *u.PromptTokenCount != 10 ||
		u.CachedContentTokenCount == nil || *u.CachedContentTokenCount != 2 {
		t.Fatalf("usage = %+v", u)
	}
}

func TestEncodeResponseRefusalIsDegraded(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopRefusal,
		Content: []ir.Block{ir.RefusalBlock{Refusal: "no"}}}
	wire, losses := mustEncodeResponse(t, resp)
	if len(losses) != 1 || losses[0].Reason != ir.LossDegraded ||
		losses[0].Detail != "refusal content is rendered as text" {
		t.Fatalf("losses = %+v", losses)
	}
	if wire.Candidates[0].FinishReason != "SAFETY" {
		t.Fatalf("finish = %q", wire.Candidates[0].FinishReason)
	}
	if text := wire.Candidates[0].Content.Parts[0].Text; text == nil || *text != "no" {
		t.Fatalf("part = %+v", wire.Candidates[0].Content.Parts[0])
	}
}

func TestEncodeResponseStopSequenceLoss(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopSequence, StopSequence: "END"}
	_, losses := mustEncodeResponse(t, resp)
	if len(losses) != 1 || losses[0].Reason != ir.LossUnmappedValue ||
		losses[0].Detail != "Gemini has no stop sequence name" {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestEncodeResponseOtherStopIsError(t *testing.T) {
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopOther}
	if _, _, err := EncodeResponse(resp); err == nil {
		t.Fatal("expected a structural error")
	}
}
