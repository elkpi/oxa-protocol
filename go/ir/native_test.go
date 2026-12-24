package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNativePortableRoundTrip(t *testing.T) {
	req := &Request{
		Model: "test-model",
		Native: []NativeAnnotation{
			{
				Source: "anthropic",
				Kind:   "thinking_mode",
				Value:  `"adaptive"`,
				Omission: &NativeOmission{
					Field:  "type",
					Reason: LossUnmappedField,
				},
			},
			{
				Source: "anthropic",
				Kind:   "context_management",
				Value:  `{"edits":[{"keep":"all","type":"clear_thinking_20251015"}]}`,
				Omission: &NativeOmission{
					Field:  "context_management",
					Reason: LossUnsupportedSemantic,
				},
			},
		},
		System: []SystemBlock{
			{
				Text: "System prompt",
				Native: []NativeAnnotation{
					{
						Source: "anthropic",
						Kind:   "cache_control",
						Value:  `{"type":"ephemeral"}`,
						Omission: &NativeOmission{
							Field:  "cache_control",
							Reason: LossUnmappedField,
						},
					},
				},
			},
		},
		Messages: []Message{
			{
				Role: RoleUser,
				Content: []Block{
					TextBlock{
						Text: "Hello",
						Native: []NativeAnnotation{
							{
								Source: "anthropic",
								Kind:   "cache_control",
								Value:  `{"ttl":"1h","type":"ephemeral"}`,
								Omission: &NativeOmission{
									Field:  "cache_control",
									Reason: LossUnmappedField,
								},
							},
						},
					},
				},
			},
		},
		Tools: []Tool{
			{
				Name:        "lookup",
				InputSchema: json.RawMessage(`{"type":"object"}`),
				Native: []NativeAnnotation{
					{
						Source: "anthropic",
						Kind:   "cache_control",
						Value:  `{"type":"ephemeral"}`,
						Omission: &NativeOmission{
							Field:  "cache_control",
							Reason: LossUnmappedField,
						},
					},
				},
			},
		},
		Params: Params{
			ReasoningEffort: ReasoningEffortXHigh,
		},
	}

	bytes, err := MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest failed: %v", err)
	}

	readBack, err := UnmarshalRequest(bytes)
	if err != nil {
		t.Fatalf("UnmarshalRequest failed: %v", err)
	}

	if len(readBack.Native) != 2 || readBack.Native[0].Value != `"adaptive"` {
		t.Fatalf("request native[0].value mismatch: got %v", readBack.Native)
	}
	if len(readBack.System) != 1 || len(readBack.System[0].Native) != 1 || readBack.System[0].Native[0].Kind != "cache_control" {
		t.Fatalf("system native mismatch: got %v", readBack.System)
	}
	contentBlock, ok := readBack.Messages[0].Content[0].(TextBlock)
	if !ok || len(contentBlock.Native) != 1 || contentBlock.Native[0].Kind != "cache_control" {
		t.Fatalf("content block native mismatch: got %v", readBack.Messages[0].Content)
	}
	if len(readBack.Tools) != 1 || len(readBack.Tools[0].Native) != 1 || readBack.Tools[0].Native[0].Kind != "cache_control" {
		t.Fatalf("tools native mismatch: got %v", readBack.Tools)
	}
	if readBack.Params.ReasoningEffort != ReasoningEffortXHigh {
		t.Fatalf("reasoning effort mismatch: got %s", readBack.Params.ReasoningEffort)
	}
}

func TestNativeIRValidation(t *testing.T) {
	// Duplicate known kind on same host -> error
	dupReq := &Request{
		Model: "m",
		Native: []NativeAnnotation{
			{Source: "anthropic", Kind: "thinking_mode", Value: `"adaptive"`},
			{Source: "anthropic", Kind: "thinking_mode", Value: `"enabled"`},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}
	if err := ValidateNativeRequest(dupReq); err == nil {
		t.Fatalf("ValidateNativeRequest(duplicate_known_kind) expected error, got nil")
	}

	// Malformed JSON value -> error
	badJSONReq := &Request{
		Model: "m",
		Native: []NativeAnnotation{
			{Source: "anthropic", Kind: "cache_control", Value: `{not valid json}`},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}
	if err := ValidateNativeRequest(badJSONReq); err == nil {
		t.Fatalf("ValidateNativeRequest(bad_json) expected error, got nil")
	}

	// Known kind on unauthorized host (e.g. thinking_mode on SystemBlock) -> error
	badHostReq := &Request{
		Model: "m",
		System: []SystemBlock{
			{
				Text: "sys",
				Native: []NativeAnnotation{
					{Source: "anthropic", Kind: "thinking_mode", Value: `"adaptive"`},
				},
			},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}
	if err := ValidateNativeRequest(badHostReq); err == nil {
		t.Fatalf("ValidateNativeRequest(bad_host) expected error, got nil")
	}
}

func TestNativeOmissionDoesNotMutateRequest(t *testing.T) {
	req := &Request{
		Model: "m",
		Native: []NativeAnnotation{
			{
				Source: "future_provider",
				Kind:   "future_feature",
				Value:  `{"foo":"bar"}`,
			},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}

	losses, err := OmittedNativeRequestLosses(req, "responses")
	if err != nil {
		t.Fatalf("OmittedNativeRequestLosses failed: %v", err)
	}
	if len(losses) != 1 || losses[0].Reason != LossUnsupportedSemantic || losses[0].Field != "source" {
		t.Fatalf("expected one unsupported-semantic loss for unknown source, got %+v", losses)
	}

	// Verify request was not mutated
	if len(req.Native) != 1 || req.Native[0].Source != "future_provider" {
		t.Fatalf("request was mutated by OmittedNativeRequestLosses")
	}
}

func TestNativeProjectionOmissions(t *testing.T) {
	// Case 1: valid unedited budget projection -> exactly one degraded budget_tokens loss, no duplicate type loss
	req1 := &Request{
		Model: "m",
		Params: Params{
			ReasoningEffort: ReasoningEffortMedium,
		},
		Native: []NativeAnnotation{
			{
				Source:   "anthropic",
				Kind:     "thinking_mode",
				Value:    `"enabled"`,
				Omission: &NativeOmission{Field: "type", Reason: LossUnmappedField},
			},
			{
				Source:     "anthropic",
				Kind:       "thinking_budget",
				Value:      `8192`,
				Omission:   &NativeOmission{Field: "budget_tokens", Reason: LossDegraded, Detail: "budget approximated"},
				Projection: &NativeProjection{Origin: "budget", Effort: ReasoningEffortMedium},
			},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}

	losses1, err := OmittedNativeRequestLosses(req1, "responses")
	if err != nil {
		t.Fatalf("OmittedNativeRequestLosses failed: %v", err)
	}
	if len(losses1) != 1 || losses1[0].Field != "budget_tokens" || losses1[0].Reason != LossDegraded {
		t.Fatalf("expected one degraded budget_tokens loss, got %+v", losses1)
	}

	// Case 2: edited budget projection (caller changed ReasoningEffort to Low) -> stale budget degraded suppressed, mode type unmapped-field reported
	req2 := &Request{
		Model: "m",
		Params: Params{
			ReasoningEffort: ReasoningEffortLow,
		},
		Native: []NativeAnnotation{
			{
				Source:   "anthropic",
				Kind:     "thinking_mode",
				Value:    `"enabled"`,
				Omission: &NativeOmission{Field: "type", Reason: LossUnmappedField},
			},
			{
				Source:     "anthropic",
				Kind:       "thinking_budget",
				Value:      `8192`,
				Omission:   &NativeOmission{Field: "budget_tokens", Reason: LossDegraded, Detail: "budget approximated"},
				Projection: &NativeProjection{Origin: "budget", Effort: ReasoningEffortMedium},
			},
		},
		Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}}},
	}

	losses2, err := OmittedNativeRequestLosses(req2, "responses")
	if err != nil {
		t.Fatalf("OmittedNativeRequestLosses failed: %v", err)
	}
	// Stale budget projection does not report budget_tokens degraded loss
	for _, l := range losses2 {
		if l.Field == "budget_tokens" && l.Reason == LossDegraded {
			t.Fatalf("stale budget degraded loss should not be emitted, got %+v", losses2)
		}
	}
	// Thinking mode unmapped-field is reported
	foundType := false
	for _, l := range losses2 {
		if l.Field == "type" && l.Reason == LossUnmappedField {
			foundType = true
		}
	}
	if !foundType {
		t.Fatalf("expected type unmapped-field loss when budget projection is invalidated, got %+v", losses2)
	}
}

func TestNativeRequestOnly(t *testing.T) {
	// MarshalResponse with a native-annotated block MUST fail
	resp := &Response{
		ID:    "resp_1",
		Model: "m",
		Content: []Block{
			TextBlock{
				Text: "hi",
				Native: []NativeAnnotation{
					{Source: "anthropic", Kind: "cache_control", Value: "{}"},
				},
			},
		},
		StopReason: StopEndTurn,
		Usage:      Usage{InputTokens: 1, OutputTokens: 1},
	}

	if _, err := MarshalResponse(resp); err == nil {
		t.Fatalf("MarshalResponse(response_with_native_block) expected error, got nil")
	}

	// Event with native-annotated block MUST fail
	event := ContentBlockStart{
		Index: 0,
		Block: TextBlock{
			Text: "hi",
			Native: []NativeAnnotation{
				{Source: "anthropic", Kind: "cache_control", Value: "{}"},
			},
		},
	}
	if _, err := MarshalEvent(event); err == nil {
		t.Fatalf("MarshalEvent(event_with_native_block) expected error, got nil")
	}
}

func TestFingerprintLosses(t *testing.T) {
	losses := []Loss{
		{Path: "tools[0]", Field: "eager_input_streaming", Reason: LossDegraded, Detail: "sensitive prompt details"},
		{Path: "native[1]", Field: "store", Reason: LossUnsupportedSemantic, Detail: "sensitive user key"},
		{Path: "stream_options", Field: "extra", Reason: LossUnmappedField, Detail: "extra payload"},
	}

	// Limit <= 0 returns all
	fpsAll := FingerprintLosses(losses, 0)
	if len(fpsAll) != 3 {
		t.Fatalf("expected 3 fingerprints, got %d", len(fpsAll))
	}
	if fpsAll[0].Path != "tools[0]" || fpsAll[0].Field != "eager_input_streaming" || fpsAll[0].Reason != LossDegraded {
		t.Fatalf("unexpected fingerprint values: %+v", fpsAll[0])
	}

	// Limit > 0 truncates
	fpsTrunc := FingerprintLosses(losses, 2)
	if len(fpsTrunc) != 2 {
		t.Fatalf("expected 2 fingerprints, got %d", len(fpsTrunc))
	}
	if fpsTrunc[1].Field != "store" {
		t.Fatalf("unexpected truncated second element: %+v", fpsTrunc[1])
	}
}

func TestValidateNativeRequestNewKinds(t *testing.T) {
	// eager_input_streaming on tool
	req := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Tools: []Tool{
			{
				Name:        "t1",
				InputSchema: []byte(`{"type":"object"}`),
				Native: []NativeAnnotation{
					{Source: NativeSourceAnthropic, Kind: NativeKindEagerInputStreaming, Value: "true"},
				},
			},
		},
	}
	if err := ValidateNativeRequest(req); err != nil {
		t.Fatalf("ValidateNativeRequest failed for eager_input_streaming true: %v", err)
	}

	// eager_input_streaming non-boolean fails
	reqInvalid := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Tools: []Tool{
			{
				Name:        "t1",
				InputSchema: []byte(`{"type":"object"}`),
				Native: []NativeAnnotation{
					{Source: NativeSourceAnthropic, Kind: NativeKindEagerInputStreaming, Value: `"not-bool"`},
				},
			},
		},
	}
	if err := ValidateNativeRequest(reqInvalid); err == nil {
		t.Fatalf("expected ValidateNativeRequest to fail for non-boolean eager_input_streaming")
	}

	// OpenAI request controls on Request
	reqOpenAI := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Native: []NativeAnnotation{
			{Source: NativeSourceOpenAI, Kind: NativeKindMaxCompletionTokens, Value: "true"},
			{Source: NativeSourceOpenAI, Kind: NativeKindStore, Value: "false"},
			{Source: NativeSourceOpenAI, Kind: NativeKindStream, Value: "true"},
			{Source: NativeSourceOpenAI, Kind: NativeKindStreamOptions, Value: `{"include_usage":true}`},
			{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheKey, Value: `"k1"`},
			{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheOptions, Value: `{"mode":"explicit"}`},
		},
	}
	if err := ValidateNativeRequest(reqOpenAI); err != nil {
		t.Fatalf("ValidateNativeRequest failed for OpenAI request controls: %v", err)
	}

	reqInvalidPCK := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Native: []NativeAnnotation{
			{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheKey, Value: `123`},
		},
	}
	if err := ValidateNativeRequest(reqInvalidPCK); err == nil {
		t.Fatalf("expected error for non-string prompt_cache_key")
	}

	reqNullPCK := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Native: []NativeAnnotation{
			{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheKey, Value: `null`},
		},
	}
	if err := ValidateNativeRequest(reqNullPCK); err == nil {
		t.Fatalf("expected error for null prompt_cache_key")
	}

	reqInvalidPCO := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{Text: "hi"}}},
		},
		Native: []NativeAnnotation{
			{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheOptions, Value: `"not-object"`},
		},
	}
	if err := ValidateNativeRequest(reqInvalidPCO); err == nil {
		t.Fatalf("expected error for non-object prompt_cache_options")
	}

	reqValidPCB := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{
				Text: "hi",
				Native: []NativeAnnotation{
					{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheBreakpoint, Value: `{"mode":"explicit"}`},
				},
			}}},
		},
	}
	if err := ValidateNativeRequest(reqValidPCB); err != nil {
		t.Fatalf("unexpected error for valid prompt_cache_breakpoint: %v", err)
	}

	reqInvalidPCB := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{
				Text: "hi",
				Native: []NativeAnnotation{
					{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheBreakpoint, Value: `123`},
				},
			}}},
		},
	}
	if err := ValidateNativeRequest(reqInvalidPCB); err == nil {
		t.Fatalf("expected error for non-object prompt_cache_breakpoint")
	}

	reqNullPCB := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock{
				Text: "hi",
				Native: []NativeAnnotation{
					{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheBreakpoint, Value: `null`},
				},
			}}},
		},
	}
	if err := ValidateNativeRequest(reqNullPCB); err == nil {
		t.Fatalf("expected error for null prompt_cache_breakpoint")
	}

	reqPCBOnThinking := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: []Block{ThinkingBlock{
				Thinking: "hmm",
				Native: []NativeAnnotation{
					{Source: NativeSourceOpenAI, Kind: NativeKindPromptCacheBreakpoint, Value: `{"mode":"explicit"}`},
				},
			}}},
		},
	}
	if err := ValidateNativeRequest(reqPCBOnThinking); err == nil {
		t.Fatalf("expected error for prompt_cache_breakpoint on ThinkingBlock")
	}
}

func TestChangeNativeMutualExclusion(t *testing.T) {
	conflict := []NativeAnnotation{{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{"type":"ephemeral"}`}, {Source: NativeSourceAnthropic, Kind: NativeKindDeferLoading, Value: `true`}}
	cases := []struct {
		name string
		req  *Request
		path string
	}{
		{"group", &Request{ToolChangeGroups: []ToolChangeGroup{{Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange, Change: &ToolChange{Native: conflict}}}}}}, "tool_change_groups[0].parts[0].change"},
		{"compaction", &Request{Messages: []Message{{Content: []Block{CompactionBlock{ToolChanges: []ToolChange{{Native: conflict}}}}}}}, "messages[0].content[0].tool_changes[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNativeRequest(tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("expected conflict at %s, got %v", tc.path, err)
			}
		})
	}
}

func TestPositionalNativeHosts(t *testing.T) {
	bad := []NativeAnnotation{{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{"type":"bad"}`}}
	good := []NativeAnnotation{{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{"type":"ephemeral"}`}}
	for _, tc := range []struct {
		name string
		req  *Request
		path string
	}{
		{"text", &Request{ToolChangeGroups: []ToolChangeGroup{{Parts: []ToolChangePart{{Type: ToolChangePartTypeText, Native: bad}}}}}, "tool_change_groups[0].parts[0].native[0]"},
		{"change", &Request{ToolChangeGroups: []ToolChangeGroup{{Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange, Change: &ToolChange{Native: bad}}}}}}, "tool_change_groups[0].parts[0].change.native[0]"},
		{"compaction change", &Request{Messages: []Message{{Content: []Block{CompactionBlock{ToolChanges: []ToolChange{{Native: bad}}}}}}}, "messages[0].content[0].tool_changes[0].native[0]"},
		{"duplicate tool", &Request{ToolChangeGroups: []ToolChangeGroup{{Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange, Change: &ToolChange{Tool: &Tool{Native: append(good[:1:1], good[0])}}}}}}}, "tool_change_groups[0].parts[0].change.tool.native[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNativeRequest(tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("expected %s, got %v", tc.path, err)
			}
		})
	}
}

func TestPositionalNativeErrorDoesNotExposeValue(t *testing.T) {
	tool := &Tool{Name: "read", Native: []NativeAnnotation{{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{"type":"secret-payload"}`}}}
	req := &Request{ToolChangeGroups: []ToolChangeGroup{{Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange, Change: &ToolChange{Tool: tool}}}}}}
	err := ValidateNativeRequest(req)
	if err == nil || strings.Contains(err.Error(), "secret-payload") || !strings.Contains(err.Error(), "tool_change_groups[0].parts[0].change.tool") {
		t.Fatalf("expected a value-free positional path error, got %v", err)
	}
}

func TestValidateNativeRequestPositionalAndCompaction(t *testing.T) {
	badTool := func() *Tool {
		return &Tool{
			Name:        "read",
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Native: []NativeAnnotation{{
				Source: NativeSourceAnthropic, Kind: NativeKindCacheControl,
				Value: `{"type":"bad"}`,
			}},
		}
	}
	base := func() *Request {
		return &Request{
			Model:    "m",
			Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock{Text: "go"}}}},
		}
	}

	// 1. Invalid cache_control on change.tool
	req := base()
	req.ToolChangeGroups = []ToolChangeGroup{{
		MessageIndex: 1, ContentIndex: -1,
		Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange,
			Change: &ToolChange{Op: ToolChangeOpAdd, Tool: badTool()}}},
	}}
	if err := ValidateNativeRequest(req); err == nil {
		t.Fatal("expected error for invalid cache_control on positional change tool")
	}

	// 2. defer_loading + cache_control mutual exclusion on positional tool
	req = base()
	excl := badTool()
	excl.Native[0].Value = `{"type":"ephemeral"}`
	excl.Native = append(excl.Native, NativeAnnotation{Source: NativeSourceAnthropic, Kind: NativeKindDeferLoading, Value: "true"})
	req.ToolChangeGroups = []ToolChangeGroup{{
		MessageIndex: 1, ContentIndex: -1,
		Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange,
			Change: &ToolChange{Op: ToolChangeOpAdd, Tool: excl}}},
	}}
	if err := ValidateNativeRequest(req); err == nil {
		t.Fatal("expected defer_loading+cache_control exclusion error on positional tool")
	}

	// 3. Text part native with invalid annotation (bad JSON value)
	req = base()
	req.ToolChangeGroups = []ToolChangeGroup{{
		MessageIndex: 1, ContentIndex: -1,
		Parts: []ToolChangePart{{Type: ToolChangePartTypeText, Text: "note",
			Native: []NativeAnnotation{{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{bad`}}}},
	}}
	if err := ValidateNativeRequest(req); err == nil {
		t.Fatal("expected error for invalid JSON on text part native")
	}

	// 4. Compaction tool_changes with invalid annotation
	req = base()
	compaction := CompactionBlock{ToolChanges: []ToolChange{{Op: ToolChangeOpAdd, Tool: badTool()}}}
	req.Messages[0].Content = []Block{compaction}
	if err := ValidateNativeRequest(req); err == nil {
		t.Fatal("expected error for invalid cache_control in compaction tool_changes")
	}

	// 5. Valid case passes: valid cache_control + unknown non-empty source stay accepted
	req = base()
	okTool := &Tool{Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`),
		Native: []NativeAnnotation{
			{Source: NativeSourceAnthropic, Kind: NativeKindCacheControl, Value: `{"type":"ephemeral"}`},
			{Source: "future_provider", Kind: "future_kind", Value: `{}`},
		}}
	req.ToolChangeGroups = []ToolChangeGroup{{
		MessageIndex: 1, ContentIndex: -1,
		Parts: []ToolChangePart{{Type: ToolChangePartTypeToolChange,
			Change: &ToolChange{Op: ToolChangeOpAdd, Tool: okTool}}},
	}}
	if err := ValidateNativeRequest(req); err != nil {
		t.Fatalf("expected valid positional native to pass, got %v", err)
	}
}

func TestGoogleNativeKindLosses(t *testing.T) {
	req := &Request{Native: []NativeAnnotation{
		{Source: NativeSourceGoogle, Kind: NativeKindSafetySettings, Value: `[{"category":"X"}]`},
		{Source: NativeSourceGoogle, Kind: NativeKindThinkingIncludeThoughts, Value: "true"},
		{Source: NativeSourceGoogle, Kind: NativeKindTopK, Value: "40"},
		{Source: NativeSourceGoogle, Kind: NativeKindThinkingBudget, Value: "2048"},
		{Source: NativeSourceGoogle, Kind: NativeKindFunctionResponse, Value: `{"output":"x"}`},
	}}
	budgetProjected := &Request{Native: []NativeAnnotation{{
		Source: NativeSourceGoogle, Kind: NativeKindThinkingBudget, Value: "2048",
		Projection: &NativeProjection{Origin: "budget", Effort: ReasoningEffortLow},
	}}}

	cases := []struct {
		name   string
		req    *Request
		target string
		want   map[string]string
	}{
		{"cc", req, "chatcompletions", map[string]string{
			"native[0]|safety_settings":           "unsupported-semantic",
			"native[1]|thinking_include_thoughts": "unmapped-field",
			"native[2]|top_k":                     "unmapped-field",
			"native[3]|thinking_budget":           "unmapped-field",
		}},
		{"responses", req, "responses", map[string]string{
			"native[0]|safety_settings":           "unsupported-semantic",
			"native[1]|thinking_include_thoughts": "unmapped-field",
			"native[2]|top_k":                     "unmapped-field",
			"native[3]|thinking_budget":           "unmapped-field",
		}},
		{"anthropic", req, "anthropic", map[string]string{
			"native[0]|safety_settings":           "unsupported-semantic",
			"native[1]|thinking_include_thoughts": "unmapped-field",
			"native[3]|thinking_budget":           "unmapped-field",
		}},
		{"projected", budgetProjected, "chatcompletions", map[string]string{
			"native[0]|thinking_budget": "degraded",
		}},
	}
	for _, tc := range cases {
		losses, err := OmittedNativeRequestLosses(tc.req, tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := map[string]string{}
		for _, l := range losses {
			got[l.Path+"|"+l.Field] = string(l.Reason)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("%s: losses = %+v", tc.name, losses)
		}
		for key, reason := range tc.want {
			if got[key] != reason {
				t.Fatalf("%s: %s = %q, want %q", tc.name, key, got[key], reason)
			}
		}
	}
}

func TestDroppedDocumentAltSourcesSuppressAnnotationLosses(t *testing.T) {
	annotation := NativeAnnotation{Source: "future_provider", Kind: "marker", Value: "true"}
	cases := []struct {
		name   string
		block  DocumentBlock
		target string
		want   int
	}{
		{"responses plain text", DocumentBlock{MediaType: "text/plain", Text: "notes", Native: []NativeAnnotation{annotation}}, "responses", 0},
		{"responses content string", DocumentBlock{ContentText: "body", Native: []NativeAnnotation{annotation}}, "responses", 0},
		{"chat content blocks", DocumentBlock{Content: []Block{TextBlock{Text: "figure"}}, Native: []NativeAnnotation{annotation}}, "chatcompletions", 0},
		{"responses pdf still reports", DocumentBlock{MediaType: "application/pdf", Data: "QQ==", Native: []NativeAnnotation{annotation}}, "responses", 1},
	}
	for _, tc := range cases {
		req := &Request{Messages: []Message{{Role: RoleUser, Content: []Block{tc.block}}}}
		losses, err := OmittedNativeRequestLosses(req, tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(losses) != tc.want {
			t.Fatalf("%s: losses = %+v", tc.name, losses)
		}
	}
}

func TestAudioNativeOmissionLossesFollowTargetSupport(t *testing.T) {
	annotation := NativeAnnotation{Source: "future_provider", Kind: "marker", Value: "true"}
	inlineWav := AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}
	inlineOgg := AudioSource{Type: "inline", MediaType: "audio/ogg", Data: "QQ=="}
	googleRef := AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: "fixture", MediaType: "audio/wav"}
	openaiRef := AudioSource{Type: "reference", Provider: "openai", ReferenceType: "file_id", Value: "file_1"}
	cases := []struct {
		name   string
		source AudioSource
		target string
		want   int
	}{
		{"responses inline", inlineWav, "responses", 1},
		{"responses google reference", googleRef, "responses", 0},
		{"responses openai reference", openaiRef, "responses", 1},
		{"chatcompletions wav", inlineWav, "chatcompletions", 1},
		{"chatcompletions ogg", inlineOgg, "chatcompletions", 0},
		{"chatcompletions reference", openaiRef, "chatcompletions", 0},
		{"gemini inline", inlineWav, "gemini", 1},
		{"gemini google reference", googleRef, "gemini", 1},
		{"interactions inline", inlineWav, "interactions", 1},
		{"interactions reference", openaiRef, "interactions", 0},
		{"anthropic", inlineWav, "anthropic", 0},
	}
	for _, tc := range cases {
		req := &Request{Messages: []Message{{
			Role: RoleUser,
			Content: []Block{AudioBlock{
				Source: tc.source,
				Native: []NativeAnnotation{annotation},
			}},
		}}}
		losses, err := OmittedNativeRequestLosses(req, tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(losses) != tc.want {
			t.Fatalf("%s: losses = %+v", tc.name, losses)
		}
		if tc.want == 1 && (losses[0].Path != "messages[0].content[0].native[0]" || losses[0].Field != "source") {
			t.Fatalf("%s: loss = %+v", tc.name, losses[0])
		}
	}
}

func TestAudioBlockRejectsPromptCacheBreakpoint(t *testing.T) {
	req := &Request{Messages: []Message{{
		Role: RoleUser,
		Content: []Block{AudioBlock{
			Source: AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="},
			Native: []NativeAnnotation{{
				Source: NativeSourceOpenAI,
				Kind:   NativeKindPromptCacheBreakpoint,
				Value:  "{}",
			}},
		}},
	}}}
	if err := ValidateNativeRequest(req); err == nil {
		t.Fatal("accepted prompt_cache_breakpoint on an audio block")
	}
}
