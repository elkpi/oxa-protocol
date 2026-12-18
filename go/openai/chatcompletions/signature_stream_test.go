package chatcompletions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func collectLosses(t *testing.T, e *StreamEncoder, events ...ir.Event) []ir.Loss {
	t.Helper()
	var out []ir.Loss
	for _, ev := range events {
		_, losses, err := e.Apply(ev)
		if err != nil {
			t.Fatalf("apply %T: %v", ev, err)
		}
		out = append(out, losses...)
	}
	return out
}

func TestThinkingSignatureOnStartLossUsesEventOrdinal(t *testing.T) {
	e := NewStreamEncoder()
	losses := collectLosses(t, e,
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Signature: "SIG"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "think"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "SIG2"}},
		ir.ContentBlockStop{Index: 0},
		ir.MessageDelta{StopReason: ir.StopEndTurn},
		ir.MessageDone{},
	)
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want exactly the start-carried signature loss", losses)
	}
	if losses[0].Path != "events[1].block" || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("start loss = %+v, want path events[1].block field signature", losses[0])
	}
}

func TestThinkingSignatureDeltaLossUsesEventOrdinal(t *testing.T) {
	e := NewStreamEncoder()
	losses := collectLosses(t, e,
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "think"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "SIG"}},
		ir.ContentBlockStop{Index: 0},
		ir.MessageDelta{StopReason: ir.StopEndTurn},
		ir.MessageDone{},
	)
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want exactly one signature loss", losses)
	}
	if losses[0].Path != "events[3].delta" || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("delta loss = %+v, want path events[3].delta field signature", losses[0])
	}
}

func chatSignedStream(t *testing.T, feed func(raw string) error) {
	t.Helper()
	if err := feed(`{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}`); err != nil {
		t.Fatal(err)
	}
}

func TestChatFailedBatchCommitsNothing(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent))
	chatSignedStream(t, func(raw string) error {
		_, err := d.FeedJSON([]byte(raw))
		return err
	})
	_, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}},{"index":0,"id":"other"}]}}]}`))
	if err == nil || !strings.Contains(err.Error(), "conflicting IDs") {
		t.Fatal("expected conflicting id error:", err)
	}
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.Flush()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if start, ok := event.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok && tool.Signature != "" {
				t.Fatal("failed batch replayed a signed call")
			}
		}
	}
	if bs := d.SignatureBindings(); len(bs) != 0 {
		t.Fatal("binding published after rollback")
	}
	if len(d.Losses()) != 0 {
		t.Fatal("failed batch committed losses")
	}
}

func TestChatFailedBatchCanBeRetried(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent))
	chatSignedStream(t, func(raw string) error {
		_, err := d.FeedJSON([]byte(raw))
		return err
	})
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}}]}}]}`)); err == nil {
		t.Fatal("expected duplicate finish_reason error")
	}
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}}]}}]}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.Flush()
	if err != nil {
		t.Fatal(err)
	}
	signed := 0
	for _, event := range events {
		if start, ok := event.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok && tool.Signature == "T" {
				signed++
			}
		}
	}
	if signed != 1 {
		t.Fatal("expected exactly one signed replay, got", signed)
	}
	if bs := d.SignatureBindings(); len(bs) != 1 {
		t.Fatal("expected one binding after retry")
	}
	if len(d.Losses()) != 0 {
		t.Fatal("unexpected losses")
	}
}

func TestChatDuplicateFinishCommitsNothing(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent))
	chatSignedStream(t, func(raw string) error {
		_, err := d.FeedJSON([]byte(raw))
		return err
	})
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"id":"m","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"T"}}}]}}]}`)); err == nil {
		t.Fatal("expected duplicate finish_reason error")
	}
	events, err := d.Flush()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if start, ok := event.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok && tool.Signature != "" {
				t.Fatal("failed batch replayed a signed call")
			}
		}
	}
	if bs := d.SignatureBindings(); len(bs) != 0 {
		t.Fatal("binding published after rollback")
	}
	if len(d.Losses()) != 0 {
		t.Fatal("failed batch committed losses")
	}
}
