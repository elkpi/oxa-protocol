package interactions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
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
		{"delta on a dropped block", []ir.Event{streamStart(), ir.ContentBlockStart{Index: 0, Block: ir.ImageBlock{MediaType: "image/png", Data: "QQ=="}}, streamDelta(0, ir.TextDelta{Text: "a"}), streamStop(0), streamMessageDelta(), streamDone()}},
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
		ir.MessageDelta{StopReason: ir.StopToolUse},
		streamDone(),
	} {
		if _, _, err := encoder.Apply(event); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestStreamDecoderRequiresDeltaFields(t *testing.T) {
	created := `{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`
	completed := `{"event_type":"interaction.completed","interaction":{"status":"completed"}}`
	cases := map[string][]string{
		"text without text": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text"}}`,
			`{"event_type":"step.stop","index":0}`, completed},
		"text null": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":null}}`,
			`{"event_type":"step.stop","index":0}`, completed},
		"thought summary without content": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary"}}`,
			`{"event_type":"step.stop","index":0}`, completed},
		"arguments null": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":null}}`,
			`{"event_type":"step.stop","index":0}`,
			`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`},
		"signature missing": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature"}}`,
			`{"event_type":"step.stop","index":0}`, completed},
		"usage null": {created,
			`{"event_type":"interaction.completed","interaction":{"status":"completed","usage":null}}`},
	}
	for name, events := range cases {
		t.Run(name, func(t *testing.T) {
			decoder := NewStreamDecoder()
			for _, raw := range events {
				if _, err := decoder.FeedJSON([]byte(raw)); err != nil {
					return
				}
			}
			if _, err := decoder.Flush(); err != nil {
				return
			}
			t.Fatal("expected a structural error")
		})
	}
}

func TestStreamDecoderStatusMatchesRetainedCalls(t *testing.T) {
	created := `{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`
	textSequence := []string{created,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}}`,
		`{"event_type":"step.stop","index":0}`}
	toolSequence := []string{created,
		`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}`,
		`{"event_type":"step.stop","index":0}`}
	rejected := map[string][]string{
		"requires_action without a call": append(textSequence,
			`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`),
		"completed with a call": append(toolSequence,
			`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`),
	}
	for name, events := range rejected {
		t.Run(name, func(t *testing.T) {
			decoder := NewStreamDecoder()
			for _, raw := range events {
				if _, err := decoder.FeedJSON([]byte(raw)); err != nil {
					return
				}
			}
			t.Fatal("expected a structural error")
		})
	}
	accepted := map[string][]string{
		"completed without a call": append(textSequence,
			`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`),
		"requires_action with a call": append(toolSequence,
			`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`),
	}
	for name, events := range accepted {
		t.Run(name, func(t *testing.T) {
			decoder := NewStreamDecoder()
			for _, raw := range events {
				if _, err := decoder.FeedJSON([]byte(raw)); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			}
			if _, err := decoder.Flush(); err != nil {
				t.Fatalf("unexpected flush error: %v", err)
			}
		})
	}
}

func TestStreamEncoderValidatesIdentityAndToolBlocks(t *testing.T) {
	cases := map[string][]ir.Event{
		"empty message_start id":    {ir.MessageStart{ID: "", Model: "m"}},
		"empty message_start model": {ir.MessageStart{ID: "i", Model: ""}},
		"empty tool id": {streamStart(),
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "", Name: "f", Input: []byte(`"{}"`)}}},
		"empty tool name": {streamStart(),
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "c", Name: "", Input: []byte(`"{}"`)}}},
		"tool input null": {streamStart(),
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"null"`)}}},
		"tool input invalid json": {streamStart(),
			ir.ContentBlockStart{Index: 0, Block: ir.ToolUseBlock{ID: "c", Name: "f", Input: []byte(`"{a:}"`)}}},
	}
	for name, events := range cases {
		t.Run(name, func(t *testing.T) {
			encoder := NewStreamEncoder()
			for _, event := range events {
				if _, _, err := encoder.Apply(event); err != nil {
					return
				}
			}
			t.Fatal("expected a structural error")
		})
	}
}

func TestStreamDecoderRejectsSignatureOrdering(t *testing.T) {
	created := `{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`
	completed := `{"event_type":"interaction.completed","interaction":{"status":"completed"}}`
	cases := map[string][]string{
		"text after signature": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"late"}}`},
		"second signature": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S1"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S2"}}`},
		"arguments after signature": {created,
			`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{}"}}`},
	}
	for name, events := range cases {
		t.Run(name, func(t *testing.T) {
			d := NewStreamDecoder()
			for _, raw := range events {
				if _, err := d.FeedJSON([]byte(raw)); err != nil {
					return
				}
			}
			t.Fatal("expected a structural error")
		})
	}
	_ = completed
}

func TestStreamEncoderStatusMatchesCalls(t *testing.T) {
	rejected := map[string][]ir.Event{
		"tool block then end_turn": {streamStart(), streamTool(0), streamDelta(0, ir.InputJSONDelta{PartialJSON: []byte(`"{}"`)}), streamStop(0), streamMessageDelta(), streamDone()},
		"tool_use without block":   {streamStart(), ir.MessageDelta{StopReason: ir.StopToolUse}, streamDone()},
	}
	for name, events := range rejected {
		t.Run(name, func(t *testing.T) {
			enc := NewStreamEncoder()
			for _, event := range events {
				if _, _, err := enc.Apply(event); err != nil {
					return
				}
			}
			t.Fatal("expected a structural error")
		})
	}
	accepted := [][]ir.Event{
		{streamStart(), streamMessageDelta(), streamDone()},
		{streamStart(), streamTool(0), ir.ContentBlockStop{Index: 0}, ir.MessageDelta{StopReason: ir.StopToolUse}, streamDone()},
	}
	for i, events := range accepted {
		enc := NewStreamEncoder()
		for _, event := range events {
			if _, _, err := enc.Apply(event); err != nil {
				t.Fatalf("case %d unexpected error: %v", i, err)
			}
		}
	}
}

func TestStreamDecoderRejectsEmptySignature(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":""}}`)); err == nil {
		t.Fatal("expected an error for an empty signature")
	}
}

func TestStreamDecoderEmptySignatureDoesNotPoisonBlock(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":""}}`)); err == nil {
		t.Fatal("expected an error for an empty signature")
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}`)); err != nil {
		t.Fatalf("a valid signature after a rejected one should succeed: %v", err)
	}
}

func TestStreamEventTypeNullDoesNotFallBack(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"event_type":null,"type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err == nil {
		t.Fatal("expected a structural error for a null event_type")
	}
	if _, err := d.FeedJSON([]byte(`{"type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err != nil {
		t.Fatalf("type should be accepted when event_type is absent: %v", err)
	}
}

func TestStreamEncoderRejectsEmptySignatureDelta(t *testing.T) {
	enc := NewStreamEncoder()
	for _, event := range []ir.Event{streamStart(), streamText(0)} {
		if _, _, err := enc.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := enc.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: ""}}); err == nil {
		t.Fatal("expected an encode error for an empty signature delta")
	}
}

func TestStreamCompletionIdentityMismatch(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"id":"other","status":"completed"}}`)); err == nil {
		t.Fatal("expected a structural error for a foreign completion id")
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"id":"r","status":"completed"}}`)); err != nil {
		t.Fatalf("a matching completion id should succeed: %v", err)
	}
}

func TestStreamCompletionFailureKeepsBlockOpen(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`)); err == nil {
		t.Fatal("expected a structural error")
	}
	events, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"completed"}}`))
	if err != nil {
		t.Fatalf("retry should succeed: %v", err)
	}
	sawStop := false
	for _, event := range events {
		if stop, ok := event.(ir.ContentBlockStop); ok && stop.Index == 0 {
			sawStop = true
		}
	}
	if !sawStop {
		t.Fatalf("expected a content_block_stop on the successful completion, got %+v", events)
	}
}

func TestStreamRetryDoesNotDuplicateUsageLoss(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"requires_action","usage":{"total_thought_tokens":5}}}`)); err == nil {
		t.Fatal("expected a structural error")
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"completed","usage":{"total_thought_tokens":5}}}`)); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	count := 0
	for _, loss := range d.Losses() {
		if loss.Path == "interaction.usage.total_thought_tokens" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one usage loss after retry, got %d (%+v)", count, d.Losses())
	}
}

func TestNullNativeStepIndexesAreRejected(t *testing.T) {
	for _, kind := range []string{"start", "delta", "stop"} {
		t.Run(kind, func(t *testing.T) {
			d := NewStreamDecoder()
			if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err != nil {
				t.Fatal(err)
			}
			if kind != "start" {
				if _, err := d.FeedJSON([]byte(`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`)); err != nil {
					t.Fatal(err)
				}
			}
			wire := `{"event_type":"step.` + kind + `","index":null,"step":{"type":"model_output"},"delta":{"type":"text","text":"hi"}}`
			if _, err := d.FeedJSON([]byte(wire)); err == nil {
				t.Fatal("accepted a null index")
			}
		})
	}
}

func TestUsageTypeErrorDoesNotCommitLosses(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m","earlier":0}}`,
		`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	bad := `{"event_type":"interaction.completed","interaction":{"status":"failed","usage":{"extra":1,"total_input_tokens":"bad"}}}`
	if _, err := d.FeedJSON([]byte(bad)); err == nil || len(d.Losses()) != 1 {
		t.Fatalf("malformed event committed a loss: %v, %+v", err, d.Losses())
	}
	good := `{"event_type":"interaction.completed","interaction":{"usage":{"extra":1,"total_input_tokens":1},"status":"failed"}}`
	events, err := d.FeedJSON([]byte(good))
	if err != nil || len(events) != 3 {
		t.Fatalf("successful retry: %v, %+v", err, events)
	}
	if _, ok := events[0].(ir.ContentBlockStop); !ok {
		t.Fatalf("successful retry did not close the block: %+v", events)
	}
	want := []string{"interaction.earlier", "interaction.usage.extra", "interaction.status"}
	if len(d.Losses()) != len(want) {
		t.Fatalf("unexpected losses: %+v", d.Losses())
	}
	for i, path := range want {
		if d.Losses()[i].Path != path {
			t.Fatalf("unexpected loss order: %+v", d.Losses())
		}
	}
}

func TestStreamEncoderEmitsInitialBlockContent(t *testing.T) {
	enc := NewStreamEncoder()
	if _, _, err := enc.Apply(streamStart()); err != nil {
		t.Fatal(err)
	}
	events, losses, err := enc.Apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{Text: "opening"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 || len(events) != 2 {
		t.Fatalf("events=%d losses=%d", len(events), len(losses))
	}
	if !strings.Contains(string(events[1]), `"text":"opening"`) {
		t.Fatalf("initial text not emitted: %s", events[1])
	}

	enc = NewStreamEncoder()
	if _, _, err := enc.Apply(streamStart()); err != nil {
		t.Fatal(err)
	}
	events, _, err = enc.Apply(ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Thinking: "plan"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || !strings.Contains(string(events[1]), `"thought_summary"`) {
		t.Fatalf("initial thinking not emitted: %v", events)
	}
}

func TestStreamEncoderReportsOneCitationLossPerBlock(t *testing.T) {
	enc := NewStreamEncoder()
	if _, _, err := enc.Apply(streamStart()); err != nil {
		t.Fatal(err)
	}
	citation := ir.TextCitation{Source: "anthropic", Value: `{"type":"char_location","cited_text":"x","document_index":0}`}
	_, losses, err := enc.Apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{Text: "a", Citations: []ir.TextCitation{citation}}})
	if err != nil || len(losses) != 1 || losses[0].Path != "block" || losses[0].Field != "citations" {
		t.Fatalf("start losses = %+v, err = %v", losses, err)
	}
	for i := 0; i < 2; i++ {
		_, losses, err = enc.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.CitationDelta{Citation: citation}})
		if err != nil || len(losses) != 0 {
			t.Fatalf("citation delta %d losses = %+v, err = %v", i, losses, err)
		}
	}
}

func TestStreamEncoderReportsGranularUsageLosses(t *testing.T) {
	enc := NewStreamEncoder()
	detail := int64(9)
	if _, _, err := enc.Apply(streamStart()); err != nil {
		t.Fatal(err)
	}
	_, losses, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokens: 1, OutputTokens: 2, CacheReadInputTokens: &detail,
		InputTokensDetails: &ir.InputTokensDetails{CachedTokens: &detail}}})
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, l := range losses {
		paths[l.Path] = true
	}
	if !paths["usage.cache_read_input_tokens"] || !paths["usage.cached_tokens"] || len(losses) != 2 {
		t.Fatalf("usage losses = %+v", losses)
	}
}

func TestStreamEncoderRejectsCustomFragmentMismatch(t *testing.T) {
	mismatch := []ir.Event{
		streamStart(),
		ir.ContentBlockStart{Index: 0, Block: ir.CustomToolUseBlock{ID: "c", Name: "f", Input: []byte(`"abc"`)}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.CustomToolInputDelta{Text: []byte(`"xyz"`)}},
	}
	enc := NewStreamEncoder()
	for _, event := range mismatch {
		if _, _, err := enc.Apply(event); err != nil {
			t.Fatalf("unexpected error before stop: %v", err)
		}
	}
	if _, _, err := enc.Apply(streamStop(0)); err == nil {
		t.Fatal("expected a structural error for a mismatched dropped custom tool block")
	}

	valid := []ir.Event{
		streamStart(),
		ir.ContentBlockStart{Index: 0, Block: ir.CustomToolUseBlock{ID: "c", Name: "f", Input: []byte(`"abc"`)}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.CustomToolInputDelta{Text: []byte(`"ab"`)}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.CustomToolInputDelta{Text: []byte(`"c"`)}},
		streamStop(0),
	}
	enc = NewStreamEncoder()
	for _, event := range valid {
		if _, _, err := enc.Apply(event); err != nil {
			t.Fatalf("valid custom fragments rejected: %v", err)
		}
	}
}

func TestZeroValueStreamConvertersAreUsable(t *testing.T) {
	var encoder StreamEncoder
	if _, _, err := encoder.Apply(streamStart()); err != nil {
		t.Fatalf("zero-value encoder must apply message_start: %v", err)
	}
	var decoder StreamDecoder
	events, err := decoder.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`))
	if err != nil {
		t.Fatalf("zero-value decoder must decode interaction.created: %v", err)
	}
	if start, ok := events[0].(ir.MessageStart); !ok || start.Model != "m" {
		t.Fatalf("zero-value decoder events = %+v", events)
	}
}

func TestStreamEncoderAllowsCustomShorthandButRejectsNullFragment(t *testing.T) {
	startEvents := func() []ir.Event {
		return []ir.Event{
			streamStart(),
			ir.ContentBlockStart{Index: 0, Block: ir.CustomToolUseBlock{ID: "c", Name: "f", Input: []byte(`"abc"`)}},
		}
	}
	enc := NewStreamEncoder()
	for _, event := range startEvents() {
		if _, _, err := enc.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := enc.Apply(streamStop(0)); err != nil {
		t.Fatalf("custom shorthand without fragments must close cleanly: %v", err)
	}
	enc = NewStreamEncoder()
	for _, event := range startEvents() {
		if _, _, err := enc.Apply(event); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := enc.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.CustomToolInputDelta{Text: []byte(`null`)}}); err == nil {
		t.Fatal("expected a structural error for a null custom fragment")
	}
}
