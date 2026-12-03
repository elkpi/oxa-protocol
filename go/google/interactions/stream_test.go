package interactions

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func streamStart() ir.Event     { return ir.MessageStart{ID: "s", Model: "m"} }
func streamText(i int) ir.Event { return ir.ContentBlockStart{Index: i, Block: ir.TextBlock{}} }
func streamTool(i int) ir.Event {
	return ir.ContentBlockStart{Index: i, Block: ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"{}"`)}}
}
func streamDelta(i int, d ir.Delta) ir.Event { return ir.ContentBlockDelta{Index: i, Delta: d} }
func streamStop(i int) ir.Event              { return ir.ContentBlockStop{Index: i} }
func streamMessageDelta() ir.Event           { return ir.MessageDelta{StopReason: ir.StopEndTurn} }
func streamDone() ir.Event                   { return ir.MessageDone{} }

func TestStreamEncoderRejectsOutOfGrammarIR(t *testing.T) {
	cases := []struct {
		name   string
		events []ir.Event
	}{
		{"delta before message_start", []ir.Event{streamDelta(0, ir.TextDelta{Text: "a"}), streamMessageDelta(), streamDone()}},
		{"block before message_start", []ir.Event{streamText(0), streamStop(0), streamMessageDelta(), streamDone()}},
		{"duplicate message_start", []ir.Event{streamStart(), streamStart(), streamMessageDelta(), streamDone()}},
		{"non-contiguous block index", []ir.Event{streamStart(), streamText(1), streamMessageDelta(), streamDone()}},
		{"delta before block start", []ir.Event{streamStart(), streamDelta(0, ir.TextDelta{Text: "a"}), streamMessageDelta(), streamDone()}},
		{"input delta on a text block", []ir.Event{streamStart(), streamText(0), streamDelta(0, ir.InputJSONDelta{PartialJSON: []byte(`"{}"`)}), streamStop(0), streamMessageDelta(), streamDone()}},
		{"text delta on a tool block", []ir.Event{streamStart(), streamTool(0), streamDelta(0, ir.TextDelta{Text: "a"}), streamStop(0), streamMessageDelta(), streamDone()}},
		{"delta with a foreign index", []ir.Event{streamStart(), streamText(0), streamDelta(1, ir.TextDelta{Text: "a"}), streamStop(0), streamMessageDelta(), streamDone()}},
		{"stop with a foreign index", []ir.Event{streamStart(), streamText(0), streamStop(1), streamMessageDelta(), streamDone()}},
		{"message_delta with an open block", []ir.Event{streamStart(), streamText(0), streamMessageDelta()}},
		{"message_done before message_delta", []ir.Event{streamStart(), streamDone()}},
		{"second message_delta", []ir.Event{streamStart(), streamMessageDelta(), streamMessageDelta(), streamDone()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoder := NewStreamEncoder()
			for _, event := range tc.events {
				if _, _, err := encoder.Apply(event); err != nil {
					return
				}
			}
			t.Fatal("expected a structural error")
		})
	}
}

func TestStreamEncoderRejectsMismatchedAndMalformedArguments(t *testing.T) {
	for _, fragment := range []string{`"{\"other\":1}"`, `[`} {
		t.Run(fragment, func(t *testing.T) {
			encoder := NewStreamEncoder()
			for _, event := range []ir.Event{streamStart(), streamTool(0), streamDelta(0, ir.InputJSONDelta{PartialJSON: []byte(fragment)}), streamStop(0)} {
				if _, _, err := encoder.Apply(event); err != nil {
					return
				}
			}
			t.Fatal("expected invalid argument fragments to be rejected")
		})
	}
}

func TestStreamDecoderRejectsMismatchedNativeIndex(t *testing.T) {
	for _, kind := range []string{"model_output", "google_search_call"} {
		for _, event := range []string{`{"event_type":"step.delta","index":8,"delta":{"type":"text","text":"wrong"}}`, `{"event_type":"step.stop","index":8}`} {
			d := NewStreamDecoder()
			for _, raw := range []string{`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`, `{"event_type":"step.start","index":0,"step":{"type":"` + kind + `"}}`} {
				if _, err := d.FeedJSON([]byte(raw)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.FeedJSON([]byte(event)); err == nil {
				t.Fatalf("%s: accepted %s", kind, event)
			}
		}
	}
}

func TestStreamEncoderAcceptsWellFormedIR(t *testing.T) {
	encoder := NewStreamEncoder()
	for _, event := range []ir.Event{
		streamStart(),
		streamText(0),
		streamDelta(0, ir.TextDelta{Text: "a"}),
		streamStop(0),
		streamTool(1),
		streamDelta(1, ir.InputJSONDelta{PartialJSON: []byte(`"{}"`)}),
		streamStop(1),
		streamMessageDelta(),
		streamDone(),
	} {
		if _, _, err := encoder.Apply(event); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}
