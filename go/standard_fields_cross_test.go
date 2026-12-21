package oxa_test

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

type lossKey struct {
	path, field string
	reason      ir.LossReason
}

func collectLossKeys(losses []ir.Loss) map[lossKey]bool {
	out := make(map[lossKey]bool, len(losses))
	for _, l := range losses {
		out[lossKey{l.Path, l.Field, l.Reason}] = true
	}
	return out
}

func crossFieldResponse(text string, includeThinking bool) *ir.Response {
	cached, cacheWrite, ttl30, ttl12 := int64(2), int64(3), int64(0), int64(3)
	resp := &ir.Response{
		ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			ir.TextBlock{Text: text, Phase: ir.MessagePhaseFinalAnswer},
		},
		Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 5,
			InputTokensDetails: &ir.InputTokensDetails{
				CachedTokens:     &cached,
				CacheWriteTokens: &cacheWrite,
				CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{
					TTL30mTokens: &ttl30,
					TTL12hTokens: &ttl12,
				},
			},
		},
	}
	if includeThinking {
		resp.Content = append([]ir.Block{
			ir.ThinkingBlock{Thinking: "step", Kind: ir.ThinkingKindReasoningText},
		}, resp.Content...)
	}
	return resp
}

func TestCrossFaceStandardFieldOmissions(t *testing.T) {
	cases := []struct {
		name   string
		encode func(*ir.Response) ([]ir.Loss, error)
		want   []lossKey
	}{
		{
			name: "chatcompletions",
			encode: func(resp *ir.Response) ([]ir.Loss, error) {
				_, losses, err := chatcompletions.EncodeResponse(resp)
				return losses, err
			},
			want: []lossKey{
				{"content[0].kind", "kind", ir.LossUnmappedField},
				{"content[1].phase", "phase", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "anthropic",
			encode: func(resp *ir.Response) ([]ir.Loss, error) {
				_, losses, err := messages.EncodeResponse(resp)
				return losses, err
			},
			want: []lossKey{
				{"content[0].kind", "kind", ir.LossUnmappedField},
				{"content[1].phase", "phase", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "gemini",
			encode: func(resp *ir.Response) ([]ir.Loss, error) {
				_, losses, err := gemini.EncodeResponse(resp)
				return losses, err
			},
			want: []lossKey{
				{"content[0].kind", "kind", ir.LossUnmappedField},
				{"content[1].phase", "phase", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "interactions",
			encode: func(resp *ir.Response) ([]ir.Loss, error) {
				_, losses, err := interactions.EncodeResponseJSON(resp)
				return losses, err
			},
			want: []lossKey{
				{"content[0].kind", "kind", ir.LossUnmappedField},
				{"content[1].phase", "phase", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			losses, err := tc.encode(crossFieldResponse("answer", true))
			if err != nil {
				t.Fatal(err)
			}
			got := collectLossKeys(losses)
			for _, want := range tc.want {
				if !got[want] {
					t.Errorf("missing loss %+v; got %+v", want, losses)
				}
			}
		})
	}

	// Jev already rejects the whole ThinkingBlock and reports the whole
	// input_tokens_details object; the TextBlock phase keeps its own loss.
	_, jevLosses, err := jev.EncodeResponse(crossFieldResponse(`{"a":1}`, false))
	if err != nil {
		t.Fatal(err)
	}
	got := collectLossKeys(jevLosses)
	for _, want := range []lossKey{
		{"content[0].phase", "phase", ir.LossUnmappedField},
		{"usage", "input_tokens_details", ir.LossUnmappedField},
	} {
		if !got[want] {
			t.Errorf("jev missing loss %+v; got %+v", want, jevLosses)
		}
	}
}

func crossFieldRequest() *ir.Request {
	return &ir.Request{
		Model: "m",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				ir.ThinkingBlock{Thinking: "step", Kind: ir.ThinkingKindReasoningText},
				ir.TextBlock{Text: "answer", Phase: ir.MessagePhaseFinalAnswer},
			}},
		},
	}
}

func TestCrossFaceRequestStandardFieldOmissions(t *testing.T) {
	cases := []struct {
		name   string
		encode func(*ir.Request) ([]ir.Loss, error)
	}{
		{
			name: "chatcompletions",
			encode: func(req *ir.Request) ([]ir.Loss, error) {
				_, losses, err := chatcompletions.EncodeRequest(req)
				return losses, err
			},
		},
		{
			name: "anthropic",
			encode: func(req *ir.Request) ([]ir.Loss, error) {
				_, losses, err := messages.EncodeRequest(req)
				return losses, err
			},
		},
		{
			name: "gemini",
			encode: func(req *ir.Request) ([]ir.Loss, error) {
				_, losses, err := gemini.EncodeRequest(req)
				return losses, err
			},
		},
		{
			name: "interactions",
			encode: func(req *ir.Request) ([]ir.Loss, error) {
				_, losses, err := interactions.EncodeRequestJSON(req)
				return losses, err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			losses, err := tc.encode(crossFieldRequest())
			if err != nil {
				t.Fatal(err)
			}
			got := collectLossKeys(losses)
			for _, want := range []lossKey{
				{"messages[1].content[0].kind", "kind", ir.LossUnmappedField},
				{"messages[1].content[1].phase", "phase", ir.LossUnmappedField},
			} {
				if !got[want] {
					t.Errorf("missing loss %+v; got %+v", want, losses)
				}
			}
		})
	}
}

func TestCrossFaceStreamStandardFieldOmissions(t *testing.T) {
	cached, cacheWrite, ttl := int64(2), int64(3), int64(3)
	events := []ir.Event{
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Thinking: "", Kind: ir.ThinkingKindReasoningText}},
		ir.ContentBlockStop{Index: 0},
		ir.ContentBlockStart{Index: 1, Block: ir.TextBlock{Text: "", Phase: ir.MessagePhaseFinalAnswer}},
		ir.ContentBlockStop{Index: 1},
		ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 5,
			InputTokensDetails: &ir.InputTokensDetails{
				CachedTokens:            &cached,
				CacheWriteTokens:        &cacheWrite,
				CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL12hTokens: &ttl},
			},
		}},
		ir.MessageDone{},
	}
	cases := []struct {
		name        string
		makeApplier func() func(ir.Event) ([]ir.Loss, error)
		usageLosses []lossKey
	}{
		{
			name: "chatcompletions",
			makeApplier: func() func(ir.Event) ([]ir.Loss, error) {
				encoder := chatcompletions.NewStreamEncoder()
				return func(ev ir.Event) ([]ir.Loss, error) {
					_, losses, err := encoder.Apply(ev)
					return losses, err
				}
			},
			usageLosses: []lossKey{
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "anthropic",
			makeApplier: func() func(ir.Event) ([]ir.Loss, error) {
				encoder := messages.NewStreamEncoder()
				return func(ev ir.Event) ([]ir.Loss, error) {
					_, losses, err := encoder.Apply(ev)
					return losses, err
				}
			},
			usageLosses: []lossKey{
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "gemini",
			makeApplier: func() func(ir.Event) ([]ir.Loss, error) {
				encoder := gemini.NewStreamEncoder()
				return func(ev ir.Event) ([]ir.Loss, error) {
					_, losses, err := encoder.Apply(ev)
					return losses, err
				}
			},
			usageLosses: []lossKey{
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
		{
			name: "interactions",
			makeApplier: func() func(ir.Event) ([]ir.Loss, error) {
				encoder := interactions.NewStreamEncoder()
				return func(ev ir.Event) ([]ir.Loss, error) {
					_, losses, err := encoder.Apply(ev)
					return losses, err
				}
			},
			usageLosses: []lossKey{
				{"usage.cached_tokens", "cached_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens", "cache_write_tokens", ir.LossUnmappedField},
				{"usage.input_tokens_details.cache_write_tokens_details", "cache_write_tokens_details", ir.LossUnmappedField},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apply := tc.makeApplier()
			var all []ir.Loss
			for _, ev := range events {
				losses, err := apply(ev)
				if err != nil {
					t.Fatalf("apply %T: %v", ev, err)
				}
				all = append(all, losses...)
			}
			got := collectLossKeys(all)
			want := append([]lossKey{
				{"events[1].block.kind", "kind", ir.LossUnmappedField},
				{"events[3].block.phase", "phase", ir.LossUnmappedField},
			}, tc.usageLosses...)
			for _, key := range want {
				if !got[key] {
					t.Errorf("missing loss %+v; got %+v", key, all)
				}
			}
		})
	}
}

func TestInvalidStandardBlockFieldsAreStructuralErrors(t *testing.T) {
	invalidPhase := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "x", Phase: "vendor"}}}
	invalidKind := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.ThinkingBlock{Thinking: "x", Kind: "vendor"}}}
	invalidRefusal := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.RefusalBlock{Refusal: "x", Phase: "vendor"}}}

	encodeResponse := []struct {
		name string
		fn   func(*ir.Response) error
	}{
		{"chatcompletions", func(resp *ir.Response) error {
			_, _, err := chatcompletions.EncodeResponse(resp)
			return err
		}},
		{"anthropic", func(resp *ir.Response) error {
			_, _, err := messages.EncodeResponse(resp)
			return err
		}},
		{"gemini", func(resp *ir.Response) error {
			_, _, err := gemini.EncodeResponse(resp)
			return err
		}},
		{"interactions", func(resp *ir.Response) error {
			_, _, err := interactions.EncodeResponseJSON(resp)
			return err
		}},
		{"jev", func(resp *ir.Response) error {
			_, _, err := jev.EncodeResponse(resp)
			return err
		}},
	}
	for _, tc := range encodeResponse {
		t.Run(tc.name+"/response-phase", func(t *testing.T) {
			if err := tc.fn(invalidPhase); err == nil {
				t.Fatal("invalid phase accepted")
			}
			if err := tc.fn(invalidRefusal); err == nil {
				t.Fatal("invalid refusal phase accepted")
			}
		})
		t.Run(tc.name+"/response-kind", func(t *testing.T) {
			if err := tc.fn(invalidKind); err == nil {
				t.Fatal("invalid thinking kind accepted")
			}
		})
	}

	invalidReq := &ir.Request{Model: "m", Messages: []ir.Message{{
		Role: ir.RoleAssistant, Content: []ir.Block{ir.TextBlock{Text: "x", Phase: "vendor"}},
	}}}
	encodeRequest := []struct {
		name string
		fn   func(*ir.Request) error
	}{
		{"chatcompletions", func(req *ir.Request) error {
			_, _, err := chatcompletions.EncodeRequest(req)
			return err
		}},
		{"anthropic", func(req *ir.Request) error {
			_, _, err := messages.EncodeRequest(req)
			return err
		}},
		{"gemini", func(req *ir.Request) error {
			_, _, err := gemini.EncodeRequest(req)
			return err
		}},
		{"interactions", func(req *ir.Request) error {
			_, _, err := interactions.EncodeRequestJSON(req)
			return err
		}},
	}
	for _, tc := range encodeRequest {
		t.Run(tc.name+"/request-phase", func(t *testing.T) {
			if err := tc.fn(invalidReq); err == nil {
				t.Fatal("invalid request phase accepted")
			}
		})
	}

	streamCases := []struct {
		name string
		init func() func(ir.Event) error
	}{
		{"chatcompletions", func() func(ir.Event) error {
			encoder := chatcompletions.NewStreamEncoder()
			return func(ev ir.Event) error {
				_, _, err := encoder.Apply(ev)
				return err
			}
		}},
		{"anthropic", func() func(ir.Event) error {
			encoder := messages.NewStreamEncoder()
			return func(ev ir.Event) error {
				_, _, err := encoder.Apply(ev)
				return err
			}
		}},
		{"gemini", func() func(ir.Event) error {
			encoder := gemini.NewStreamEncoder()
			return func(ev ir.Event) error {
				_, _, err := encoder.Apply(ev)
				return err
			}
		}},
		{"interactions", func() func(ir.Event) error {
			encoder := interactions.NewStreamEncoder()
			return func(ev ir.Event) error {
				_, _, err := encoder.Apply(ev)
				return err
			}
		}},
	}
	for _, tc := range streamCases {
		t.Run(tc.name+"/stream-phase", func(t *testing.T) {
			apply := tc.init()
			if err := apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				t.Fatal(err)
			}
			if err := apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{Text: "x", Phase: "vendor"}}); err == nil {
				t.Fatal("invalid stream phase accepted")
			}
		})
		t.Run(tc.name+"/stream-kind", func(t *testing.T) {
			apply := tc.init()
			if err := apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				t.Fatal(err)
			}
			if err := apply(ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Thinking: "x", Kind: "vendor"}}); err == nil {
				t.Fatal("invalid stream kind accepted")
			}
		})
	}
}

func nestedToolPhaseRequest(phase string, kind string) *ir.Request {
	inner := []ir.Block{ir.TextBlock{Text: "ok", Phase: phase}}
	if kind != "" {
		inner = []ir.Block{ir.ThinkingBlock{Thinking: "step", Kind: kind}}
	}
	return &ir.Request{
		Model: "m",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{ir.ToolUseBlock{ID: "call_1", Name: "f", Input: []byte(`"{}"`)}}},
			{Role: ir.RoleUser, Content: []ir.Block{ir.ToolResultBlock{ToolUseID: "call_1", Content: inner}}},
		},
	}
}

func TestNestedToolResultStandardFields(t *testing.T) {
	cases := []struct {
		name   string
		encode func(*ir.Request) ([]ir.Loss, error)
	}{
		{"chatcompletions", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := chatcompletions.EncodeRequest(req)
			return losses, err
		}},
		{"anthropic", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := messages.EncodeRequest(req)
			return losses, err
		}},
		{"gemini", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := gemini.EncodeRequest(req)
			return losses, err
		}},
		{"interactions", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := interactions.EncodeRequestJSON(req)
			return losses, err
		}},
		{"responses", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := responses.EncodeRequest(req)
			return losses, err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			losses, err := tc.encode(nestedToolPhaseRequest(ir.MessagePhaseCommentary, ""))
			if err != nil {
				t.Fatal(err)
			}
			want := lossKey{"messages[2].content[0].content[0].phase", "phase", ir.LossUnmappedField}
			if !collectLossKeys(losses)[want] {
				t.Fatalf("missing loss %+v; got %+v", want, losses)
			}
			if _, err := tc.encode(nestedToolPhaseRequest("vendor", "")); err == nil {
				t.Fatal("invalid nested phase accepted")
			}
			if _, err := tc.encode(nestedToolPhaseRequest("", "vendor")); err == nil {
				t.Fatal("invalid nested thinking kind accepted")
			}
		})
	}
}

func TestNestedCustomToolOutputStandardFields(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "go"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				ir.CustomToolUseBlock{ID: "call_1", Name: "custom", Input: []byte(`"{}"`)},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{ir.CustomToolResultBlock{
				ToolUseID: "call_1",
				Output: ir.CustomToolOutput{Content: []ir.Block{
					ir.TextBlock{Text: "ok", Phase: ir.MessagePhaseCommentary},
				}},
			}}},
		},
	}
	cases := []struct {
		name   string
		encode func(*ir.Request) ([]ir.Loss, error)
		want   lossKey
	}{
		{"chatcompletions", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := chatcompletions.EncodeRequest(req)
			return losses, err
		}, lossKey{"messages[2].content[0].output[0].phase", "phase", ir.LossUnmappedField}},
		{"anthropic", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := messages.EncodeRequest(req)
			return losses, err
		}, lossKey{"messages[2].content[0].output[0].phase", "phase", ir.LossUnmappedField}},
		{"responses", func(req *ir.Request) ([]ir.Loss, error) {
			_, losses, err := responses.EncodeRequest(req)
			return losses, err
		}, lossKey{"messages[2].content[0].output[0].phase", "phase", ir.LossUnmappedField}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			losses, err := tc.encode(req)
			if err != nil {
				t.Fatal(err)
			}
			if !collectLossKeys(losses)[tc.want] {
				t.Fatalf("missing loss %+v; got %+v", tc.want, losses)
			}
		})
	}
}

func TestInvalidInputTokensDetailsShapeAcrossFaces(t *testing.T) {
	ttl := int64(1)
	usage := ir.Usage{
		InputTokens: 1, OutputTokens: 1,
		InputTokensDetails: &ir.InputTokensDetails{
			CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL12hTokens: &ttl},
		},
	}
	responseCases := []struct {
		name string
		fn   func() error
	}{
		{"chatcompletions", func() error {
			_, _, err := chatcompletions.EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: "ok"}}, Usage: usage})
			return err
		}},
		{"anthropic", func() error {
			_, _, err := messages.EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: "ok"}}, Usage: usage})
			return err
		}},
		{"gemini", func() error {
			_, _, err := gemini.EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: "ok"}}, Usage: usage})
			return err
		}},
		{"interactions", func() error {
			_, _, err := interactions.EncodeResponseJSON(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: "ok"}}, Usage: usage})
			return err
		}},
		{"responses", func() error {
			_, _, err := responses.EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: "ok"}}, Usage: usage})
			return err
		}},
		{"jev", func() error {
			_, _, err := jev.EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
				Content: []ir.Block{ir.TextBlock{Text: `{"a":1}`}}, Usage: usage})
			return err
		}},
	}
	for _, tc := range responseCases {
		t.Run(tc.name+"/nonstream", func(t *testing.T) {
			if err := tc.fn(); err == nil {
				t.Fatal("invalid input_tokens_details shape accepted")
			}
		})
	}
	streamCases := []struct {
		name string
		fn   func() error
	}{
		{"chatcompletions", func() error {
			enc := chatcompletions.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"anthropic", func() error {
			enc := messages.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"gemini", func() error {
			enc := gemini.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"interactions", func() error {
			enc := interactions.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
	}
	for _, tc := range streamCases {
		t.Run(tc.name+"/stream", func(t *testing.T) {
			if err := tc.fn(); err == nil {
				t.Fatal("invalid input_tokens_details shape accepted")
			}
		})
	}
}

func TestNegativeOutputReasoningRejectedAcrossFaces(t *testing.T) {
	neg := int64(-1)
	usage := ir.Usage{
		InputTokens: 1, OutputTokens: 1,
		OutputTokensDetails: &ir.OutputTokensDetails{ReasoningTokens: &neg},
	}
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: `{"a":1}`}}, Usage: usage}
	responseCases := []struct {
		name string
		fn   func() error
	}{
		{"chatcompletions", func() error {
			_, _, err := chatcompletions.EncodeResponse(resp)
			return err
		}},
		{"anthropic", func() error {
			_, _, err := messages.EncodeResponse(resp)
			return err
		}},
		{"gemini", func() error {
			_, _, err := gemini.EncodeResponse(resp)
			return err
		}},
		{"interactions", func() error {
			_, _, err := interactions.EncodeResponseJSON(resp)
			return err
		}},
		{"responses", func() error {
			_, _, err := responses.EncodeResponse(resp)
			return err
		}},
		{"jev", func() error {
			_, _, err := jev.EncodeResponse(resp)
			return err
		}},
	}
	for _, tc := range responseCases {
		t.Run(tc.name+"/nonstream", func(t *testing.T) {
			if err := tc.fn(); err == nil {
				t.Fatal("negative reasoning_tokens accepted")
			}
		})
	}
	streamCases := []struct {
		name string
		fn   func() error
	}{
		{"chatcompletions", func() error {
			enc := chatcompletions.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"anthropic", func() error {
			enc := messages.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"gemini", func() error {
			enc := gemini.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
		{"interactions", func() error {
			enc := interactions.NewStreamEncoder()
			if _, _, err := enc.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
				return err
			}
			_, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: usage})
			return err
		}},
	}
	for _, tc := range streamCases {
		t.Run(tc.name+"/stream", func(t *testing.T) {
			if err := tc.fn(); err == nil {
				t.Fatal("negative reasoning_tokens accepted")
			}
		})
	}
}

func TestDecodersRejectNegativeUsage(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		fn   func([]byte) error
	}{
		{
			name: "anthropic",
			raw:  `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":-1,"output_tokens":0}}`,
			fn: func(raw []byte) error {
				_, _, err := messages.DecodeResponseJSON(raw)
				return err
			},
		},
		{
			name: "gemini",
			raw:  `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":-1,"candidatesTokenCount":0}}`,
			fn: func(raw []byte) error {
				_, _, err := gemini.DecodeResponseJSON(raw)
				return err
			},
		},
		{
			name: "interactions",
			raw:  `{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}],"usage":{"total_input_tokens":-1,"total_output_tokens":0}}`,
			fn: func(raw []byte) error {
				_, _, err := interactions.DecodeResponseJSON(raw)
				return err
			},
		},
		{
			name: "jev",
			raw:  `{"model":"m","answers":{"a":{"type":"noul","noul":1}},"usage":{"input_tokens":-1,"output_tokens":0}}`,
			fn: func(raw []byte) error {
				_, _, err := jev.DecodeResponseJSON(raw)
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn([]byte(tc.raw))
			if err == nil || !strings.Contains(err.Error(), "non-negative") {
				t.Fatalf("err = %v, want non-negative usage error", err)
			}
		})
	}
}
