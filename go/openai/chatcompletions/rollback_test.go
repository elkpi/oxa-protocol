package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func mustMarshalChunk(t *testing.T, chunk *Chunk) []byte {
	t.Helper()
	raw, err := json.Marshal(chunk)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestChatSnapshotRecordsOnlyTouchedToolCalls(t *testing.T) {
	d := NewStreamDecoder()
	// Three recorded tool calls, as if earlier chunks created them.
	chunk := &Chunk{Choices: []ChoiceDelta{{Delta: DeltaPayload{ToolCalls: []ToolCallDelta{
		{Index: 0, ID: strPtr("call_0"), Type: strPtr("function"), Function: &FunctionDelta{Name: strPtr("f")}},
		{Index: 1, ID: strPtr("call_1"), Type: strPtr("function"), Function: &FunctionDelta{Name: strPtr("g")}},
		{Index: 2, ID: strPtr("call_2"), Type: strPtr("function"), Function: &FunctionDelta{Name: strPtr("h")}},
	}}}}}
	if _, err := d.FeedJSON(mustMarshalChunk(t, chunk)); err != nil {
		t.Fatal(err)
	}
	// A chunk touching only index 1.
	touched := &Chunk{Choices: []ChoiceDelta{{Delta: DeltaPayload{ToolCalls: []ToolCallDelta{
		{Index: 1, Function: &FunctionDelta{Arguments: strPtr("{}")}},
	}}}}}
	s := d.snapshot(touched)
	if len(s.records) != 1 || s.records[0].record != d.toolCalls[1] {
		t.Fatalf("snapshot captured %d records, want only the touched index 1", len(s.records))
	}
	if s.toolCallsLen != 3 {
		t.Fatalf("toolCallsLen = %d, want 3", s.toolCallsLen)
	}
	// Simulate the feed mutating the touched record and appending a new one,
	// then rolling back.
	d.toolCalls[1].fragments = append(d.toolCalls[1].fragments, "{}")
	d.toolCalls[1].name = "changed"
	d.toolCalls = append(d.toolCalls, &streamToolCall{index: 3, id: "call_3"})
	d.restore(s)
	if len(d.toolCalls) != 3 {
		t.Fatalf("toolCalls after rollback = %d, want 3", len(d.toolCalls))
	}
	if d.toolCalls[1].name != "g" || len(d.toolCalls[1].fragments) != 0 {
		t.Fatalf("touched record not restored: %+v", d.toolCalls[1])
	}
}

func TestChatRollbackAfterConflictAcrossMultipleToolCalls(t *testing.T) {
	d := NewStreamDecoder()
	first := `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"{\"a\":"}}]},"finish_reason":null}]}`
	if _, err := d.FeedJSON([]byte(first)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(first)); err != nil {
		t.Fatal(err)
	}
	// The chunk mutates index 0 (appends arguments), appends index 1, then
	// conflicts on index 0's ID later in the same chunk.
	bad := `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1"}},{"index":1,"id":"call_1","type":"function","function":{"name":"g"}},{"index":0,"id":"other"}]},"finish_reason":null}]}`
	if _, err := d.FeedJSON([]byte(bad)); err == nil || !strings.Contains(err.Error(), "conflicting IDs") {
		t.Fatalf("want conflicting IDs error, got %v", err)
	}
	// After rollback: record 0 changed only by the first call's arguments must
	// be restored and record 1 must be gone.
	if len(d.toolCalls) != 1 || strings.Join(d.toolCalls[0].fragments, "") != `{"a":{"a":` {
		t.Fatalf("state after rollback: toolCalls=%d fragments=%q", len(d.toolCalls), strings.Join(d.toolCalls[0].fragments, ""))
	}
}
