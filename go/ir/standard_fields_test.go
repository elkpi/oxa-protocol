package ir

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestThinkingBlockKindRoundTrip(t *testing.T) {
	block := ThinkingBlock{Thinking: "reasoning", Kind: ThinkingKindReasoningText}

	req := &Request{
		Model: "m",
		Messages: []Message{{
			Role:    RoleAssistant,
			Content: []Block{block},
		}},
	}
	reqDoc := mustRequestDoc(t, req)
	if !strings.Contains(string(reqDoc), `"kind":"reasoning_text"`) {
		t.Fatalf("request JSON missing reasoning kind: %s", reqDoc)
	}
	gotReq, err := UnmarshalRequest(reqDoc)
	if err != nil {
		t.Fatalf("UnmarshalRequest: %v", err)
	}
	if got := gotReq.Messages[0].Content[0].(ThinkingBlock); got.Kind != ThinkingKindReasoningText {
		t.Fatalf("request kind = %q", got.Kind)
	}

	resp := &Response{
		ID:         "r",
		Model:      "m",
		Content:    []Block{block},
		StopReason: StopEndTurn,
	}
	respDoc := mustResponseDoc(t, resp)
	if !strings.Contains(string(respDoc), `"kind":"reasoning_text"`) {
		t.Fatalf("response JSON missing reasoning kind: %s", respDoc)
	}
	gotResp, err := UnmarshalResponse(respDoc)
	if err != nil {
		t.Fatalf("UnmarshalResponse: %v", err)
	}
	if got := gotResp.Content[0].(ThinkingBlock); got.Kind != ThinkingKindReasoningText {
		t.Fatalf("response kind = %q", got.Kind)
	}

	// The summary kind is accepted explicitly as well.
	for _, kind := range []string{"", ThinkingKindSummary, ThinkingKindReasoningText} {
		doc := []byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"thinking","thinking":"t","kind":"` + kind + `"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}`)
		if kind == "" {
			doc = []byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"thinking","thinking":"t"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}`)
		}
		if _, err := UnmarshalResponse(doc); err != nil {
			t.Errorf("kind %q rejected: %v", kind, err)
		}
	}
}

func TestMessagePhaseRoundTrip(t *testing.T) {
	blocks := []Block{
		TextBlock{Text: "answer", Phase: MessagePhaseFinalAnswer},
		RefusalBlock{Refusal: "no", Phase: MessagePhaseCommentary},
	}

	req := &Request{
		Model: "m",
		Messages: []Message{{
			Role:    RoleAssistant,
			Content: blocks,
		}},
	}
	reqDoc := mustRequestDoc(t, req)
	for _, want := range []string{`"phase":"final_answer"`, `"phase":"commentary"`} {
		if !strings.Contains(string(reqDoc), want) {
			t.Fatalf("request JSON missing %s: %s", want, reqDoc)
		}
	}
	gotReq, err := UnmarshalRequest(reqDoc)
	if err != nil {
		t.Fatalf("UnmarshalRequest: %v", err)
	}
	if got := gotReq.Messages[0].Content[0].(TextBlock).Phase; got != MessagePhaseFinalAnswer {
		t.Fatalf("request text phase = %q", got)
	}
	if got := gotReq.Messages[0].Content[1].(RefusalBlock).Phase; got != MessagePhaseCommentary {
		t.Fatalf("request refusal phase = %q", got)
	}

	resp := &Response{
		ID:         "r",
		Model:      "m",
		Content:    blocks,
		StopReason: StopEndTurn,
	}
	respDoc := mustResponseDoc(t, resp)
	for _, want := range []string{`"phase":"final_answer"`, `"phase":"commentary"`} {
		if !strings.Contains(string(respDoc), want) {
			t.Fatalf("response JSON missing %s: %s", want, respDoc)
		}
	}
	gotResp, err := UnmarshalResponse(respDoc)
	if err != nil {
		t.Fatalf("UnmarshalResponse: %v", err)
	}
	if got := gotResp.Content[0].(TextBlock).Phase; got != MessagePhaseFinalAnswer {
		t.Fatalf("response text phase = %q", got)
	}
	if got := gotResp.Content[1].(RefusalBlock).Phase; got != MessagePhaseCommentary {
		t.Fatalf("response refusal phase = %q", got)
	}
}

func TestInvalidThinkingKindAndMessagePhaseRejected(t *testing.T) {
	invalidKindReq := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"t","kind":"vendor"}]}]}`)
	if _, err := UnmarshalRequest(invalidKindReq); err == nil {
		t.Fatal("request unmarshal accepted unknown thinking kind")
	}
	invalidKindResp := []byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"thinking","thinking":"t","kind":"vendor"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}`)
	if _, err := UnmarshalResponse(invalidKindResp); err == nil {
		t.Fatal("response unmarshal accepted unknown thinking kind")
	}
	invalidPhaseReq := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"text","text":"t","phase":"vendor"}]}]}`)
	if _, err := UnmarshalRequest(invalidPhaseReq); err == nil {
		t.Fatal("request unmarshal accepted unknown message phase")
	}
	invalidPhaseResp := []byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"refusal","refusal":"no","phase":"vendor"}],"stop_reason":"refusal","usage":{"input_tokens":0,"output_tokens":0}}`)
	if _, err := UnmarshalResponse(invalidPhaseResp); err == nil {
		t.Fatal("response unmarshal accepted unknown message phase")
	}
	if _, err := MarshalRequest(&Request{Model: "m", Messages: []Message{{Role: RoleAssistant, Content: []Block{ThinkingBlock{Thinking: "t", Kind: "vendor"}}}}}); err == nil {
		t.Fatal("request marshal accepted unknown thinking kind")
	}
	if _, err := MarshalResponse(&Response{ID: "r", Model: "m", Content: []Block{TextBlock{Text: "t", Phase: "vendor"}}, StopReason: StopEndTurn}); err == nil {
		t.Fatal("response marshal accepted unknown message phase")
	}
}

func TestInputTokensDetailsCacheWriteRoundTrip(t *testing.T) {
	cached, cacheWrite, ttl30, ttl12, reasoning := int64(50), int64(5), int64(0), int64(3), int64(20)
	resp := &Response{
		ID:         "r",
		Model:      "m",
		Content:    []Block{TextBlock{Text: "ok"}},
		StopReason: StopEndTurn,
		Usage: Usage{
			InputTokens:  60,
			OutputTokens: 30,
			InputTokensDetails: &InputTokensDetails{
				CachedTokens:     &cached,
				CacheWriteTokens: &cacheWrite,
				CacheWriteTokensDetails: &CacheWriteTokensDetails{
					TTL30mTokens: &ttl30,
					TTL12hTokens: &ttl12,
				},
			},
			OutputTokensDetails: &OutputTokensDetails{ReasoningTokens: &reasoning},
		},
	}
	doc := mustResponseDoc(t, resp)
	for _, want := range []string{
		`"cached_tokens":50`,
		`"cache_write_tokens":5`,
		`"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":3}`,
	} {
		if !strings.Contains(string(doc), want) {
			t.Fatalf("response JSON missing %s: %s", want, doc)
		}
	}
	got, err := UnmarshalResponse(doc)
	if err != nil {
		t.Fatalf("UnmarshalResponse: %v", err)
	}
	details := got.Usage.InputTokensDetails
	if details == nil || details.CacheWriteTokens == nil || *details.CacheWriteTokens != 5 ||
		details.CacheWriteTokensDetails == nil ||
		details.CacheWriteTokensDetails.TTL30mTokens == nil || *details.CacheWriteTokensDetails.TTL30mTokens != 0 ||
		details.CacheWriteTokensDetails.TTL12hTokens == nil || *details.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("cache write details round-trip = %#v", details)
	}

	// An empty sub-detail and absent fields stay omitted.
	emptyDoc, err := MarshalResponse(&Response{
		ID: "r2", Model: "m", Content: []Block{TextBlock{Text: ""}}, StopReason: StopEndTurn,
		Usage: Usage{InputTokensDetails: &InputTokensDetails{CachedTokens: &cached}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(emptyDoc, []byte("cache_write")) {
		t.Fatalf("absent cache write fields were emitted: %s", emptyDoc)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(emptyDoc, &decoded); err != nil {
		t.Fatal(err)
	}
}

func TestInputTokensDetailsShapeValidationInJSONCodec(t *testing.T) {
	cached, cacheWrite, ttl := int64(0), int64(0), int64(-1)
	invalidDetails := []*InputTokensDetails{
		{CacheWriteTokens: &cacheWrite},
		{CachedTokens: &ttl},
		{CachedTokens: &cached, CacheWriteTokens: &ttl},
		{CachedTokens: &cached, CacheWriteTokensDetails: &CacheWriteTokensDetails{TTL12hTokens: &ttl}},
	}
	for i, details := range invalidDetails {
		if err := ValidateInputTokensDetails(details); err == nil {
			t.Fatalf("case %d: invalid input_tokens_details accepted", i)
		}
		resp := &Response{ID: "r", Model: "m", Content: []Block{TextBlock{Text: "ok"}},
			StopReason: StopEndTurn, Usage: Usage{InputTokensDetails: details}}
		if _, err := MarshalResponse(resp); err == nil {
			t.Fatalf("case %d: MarshalResponse accepted invalid input_tokens_details", i)
		}
		event := MessageDelta{StopReason: StopEndTurn, Usage: Usage{InputTokensDetails: details}}
		if _, err := MarshalEvent(event); err == nil {
			t.Fatalf("case %d: MarshalEvent accepted invalid input_tokens_details", i)
		}
	}

	invalidResponse := []byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cache_write_tokens":1}}}`)
	if _, err := UnmarshalResponse(invalidResponse); err == nil {
		t.Fatal("UnmarshalResponse accepted cache-write-only input_tokens_details")
	}
	invalidEvent := []byte(`{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cached_tokens":-1}}}`)
	if _, err := UnmarshalEvent(invalidEvent); err == nil {
		t.Fatal("UnmarshalEvent accepted negative cached_tokens")
	}
}

func TestValidateUsageCoversAllNonNegativeCounts(t *testing.T) {
	neg := int64(-1)
	zero := int64(0)
	cases := []struct {
		name  string
		usage Usage
	}{
		{"input tokens", Usage{InputTokens: -1}},
		{"output tokens", Usage{OutputTokens: -1}},
		{"cache read", Usage{CacheReadInputTokens: &neg}},
		{"cache creation", Usage{CacheCreationInputTokens: &neg}},
		{"reasoning", Usage{OutputTokensDetails: &OutputTokensDetails{ReasoningTokens: &neg}}},
		{"empty output details", Usage{OutputTokensDetails: &OutputTokensDetails{}}},
		{"cached", Usage{InputTokensDetails: &InputTokensDetails{CachedTokens: &neg}}},
		{"cache write", Usage{InputTokensDetails: &InputTokensDetails{CachedTokens: &zero, CacheWriteTokens: &neg}}},
		{"ttl", Usage{InputTokensDetails: &InputTokensDetails{CachedTokens: &zero, CacheWriteTokensDetails: &CacheWriteTokensDetails{TTL30mTokens: &neg}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateUsage(tc.usage); err == nil {
				t.Fatal("invalid usage accepted by ValidateUsage")
			}
			resp := &Response{ID: "r", Model: "m", Content: []Block{TextBlock{Text: "ok"}},
				StopReason: StopEndTurn, Usage: tc.usage}
			if _, err := MarshalResponse(resp); err == nil {
				t.Fatal("invalid usage accepted by MarshalResponse")
			}
		})
	}
	if _, err := UnmarshalResponse([]byte(`{"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"output_tokens_details":{"reasoning_tokens":-1}}}`)); err == nil {
		t.Fatal("UnmarshalResponse accepted negative reasoning_tokens")
	}
	if _, err := UnmarshalEvent([]byte(`{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":-1}}`)); err == nil {
		t.Fatal("UnmarshalEvent accepted negative cache_read_input_tokens")
	}
}
