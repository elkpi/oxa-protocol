package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func applyEvent(t *testing.T, e *StreamEncoder, ev ir.Event) []*Response {
	t.Helper()
	chunks, _, err := e.Apply(ev)
	if err != nil {
		t.Fatalf("Apply(%T): %v", ev, err)
	}
	return chunks
}

func TestStreamEncodeTextAndSignatureDelta(t *testing.T) {
	e := NewStreamEncoder()
	applyEvent(t, e, ir.MessageStart{ID: "r", Model: "m"})
	applyEvent(t, e, ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{}})
	chunks := applyEvent(t, e, ir.ContentBlockDelta{Index: 0, Delta: ir.TextDelta{Text: "hi"}})
	if len(chunks) != 1 || chunks[0].ResponseID != "r" || chunks[0].ModelVersion != "m" {
		t.Fatalf("chunks = %#v", chunks)
	}
	part := chunks[0].Candidates[0].Content.Parts[0]
	if part.Text == nil || *part.Text != "hi" || part.Thought != nil {
		t.Fatalf("part = %+v", part)
	}
	applyEvent(t, e, ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "SIG"}})
	stop := applyEvent(t, e, ir.ContentBlockStop{Index: 0})
	if len(stop) != 1 {
		t.Fatalf("signature chunk = %#v", stop)
	}
	part = stop[0].Candidates[0].Content.Parts[0]
	if part.Text == nil || *part.Text != "" || part.ThoughtSignature == nil || *part.ThoughtSignature != "SIG" {
		t.Fatalf("signature part = %+v", part)
	}
}

func TestStreamEncodeThinkingDelta(t *testing.T) {
	e := NewStreamEncoder()
	applyEvent(t, e, ir.MessageStart{ID: "r", Model: "m"})
	applyEvent(t, e, ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{}})
	chunks := applyEvent(t, e, ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "think"}})
	part := chunks[0].Candidates[0].Content.Parts[0]
	if part.Thought == nil || !*part.Thought || part.Text == nil || *part.Text != "think" {
		t.Fatalf("part = %+v", part)
	}
}

func TestStreamEncodeToolBlockAtStop(t *testing.T) {
	e := NewStreamEncoder()
	applyEvent(t, e, ir.MessageStart{ID: "r", Model: "m"})
	applyEvent(t, e, ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{
		ID: "native_1", Name: "f", Input: json.RawMessage(`"{\"a\":1}"`), Signature: "SIG"}})
	chunks := applyEvent(t, e, ir.ContentBlockStop{Index: 0})
	if len(chunks) != 1 {
		t.Fatalf("chunks = %#v", chunks)
	}
	part := chunks[0].Candidates[0].Content.Parts[0]
	if part.FunctionCall == nil || part.FunctionCall.ID != "native_1" || part.FunctionCall.Name != "f" ||
		part.ThoughtSignature == nil || *part.ThoughtSignature != "SIG" {
		t.Fatalf("part = %+v", part)
	}
}

func TestStreamEncodeOmitsSyntheticID(t *testing.T) {
	e := NewStreamEncoder()
	applyEvent(t, e, ir.MessageStart{ID: "r", Model: "m"})
	applyEvent(t, e, ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{
		ID: "gemini_call_0_0", Name: "f", Input: json.RawMessage(`"{}"`)}})
	chunks := applyEvent(t, e, ir.ContentBlockStop{Index: 0})
	if chunks[0].Candidates[0].Content.Parts[0].FunctionCall.ID != "" {
		t.Fatal("synthetic id must be omitted")
	}
}

func TestStreamEncodeTerminalChunk(t *testing.T) {
	e := NewStreamEncoder()
	applyEvent(t, e, ir.MessageStart{ID: "r", Model: "m"})
	reasoning := int64(2)
	chunks, losses, err := e.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn,
		Usage: ir.Usage{InputTokens: 4, OutputTokens: 5,
			OutputTokensDetails: &ir.OutputTokensDetails{ReasoningTokens: &reasoning}}})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(losses) != 0 || len(chunks) != 1 {
		t.Fatalf("chunks=%#v losses=%+v", chunks, losses)
	}
	chunk := chunks[0]
	if chunk.Candidates[0].FinishReason != "STOP" || chunk.UsageMetadata.CandidatesTokenCount == nil ||
		*chunk.UsageMetadata.CandidatesTokenCount != 3 || chunk.UsageMetadata.ThoughtsTokenCount == nil ||
		*chunk.UsageMetadata.ThoughtsTokenCount != 2 {
		t.Fatalf("terminal = %+v", chunk)
	}
	if _, _, err := e.Apply(ir.MessageDone{}); err != nil {
		t.Fatalf("MessageDone: %v", err)
	}
	if _, _, err := e.Apply(ir.MessageDone{}); err == nil {
		t.Fatal("expected an error after done")
	}
}
