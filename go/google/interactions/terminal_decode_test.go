package interactions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestDecodeResponseJSONWithTerminalMapsStatuses(t *testing.T) {
	cases := []struct {
		status   string
		steps    string
		category ir.TerminalCategory
		native   string
	}{
		{"completed", "[]", ir.TerminalCompleted, "completed"},
		{"requires_action", `[{"type":"function_call","id":"c","name":"f","arguments":{}}]`, ir.TerminalRequiresAction, "requires_action"},
		{"failed", "[]", ir.TerminalFailed, "failed"},
		{"cancelled", "[]", ir.TerminalCancelled, "cancelled"},
		{"budget_exceeded", "[]", ir.TerminalBudgetExceeded, "budget_exceeded"},
		{"incomplete", "[]", ir.TerminalIncomplete, "incomplete"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			raw := []byte(`{"id":"r","model":"m","status":"` + tc.status + `","steps":` + tc.steps + `}`)
			resp, terminal, losses, err := DecodeResponseJSONWithTerminal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StopReason == "" {
				t.Fatal("missing stop reason")
			}
			if terminal == nil || terminal.Category != tc.category || terminal.Native != tc.native {
				t.Fatalf("terminal = %+v, want %q/%q", terminal, tc.category, tc.native)
			}
			// failed/cancelled/budget_exceeded/incomplete keep their existing
			// unmapped-value loss; the companion is additive.
			if tc.status == "failed" || tc.status == "cancelled" || tc.status == "budget_exceeded" || tc.status == "incomplete" {
				if len(losses) != 1 {
					t.Fatalf("losses = %+v, want one", losses)
				}
			}
		})
	}
}

func TestDecodeResponseJSONWithTerminalLeavesUnknownStatusNil(t *testing.T) {
	raw := []byte(`{"id":"r","model":"m","status":"future_state","steps":[]}`)
	resp, terminal, losses, err := DecodeResponseJSONWithTerminal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != ir.StopOther || terminal != nil {
		t.Fatalf("resp = %+v terminal = %+v", resp, terminal)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestDecodeResponseJSONLegacyEntryLeavesTerminalNil(t *testing.T) {
	raw := []byte(`{"id":"r","model":"m","status":"failed","steps":[]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil || len(losses) != 1 {
		t.Fatalf("decode: %v %+v", err, losses)
	}
	if resp.Terminal != nil {
		t.Fatalf("legacy entry returned terminal %+v", resp.Terminal)
	}
}

func TestStreamDecoderWithTerminalFactsAttachesFailed(t *testing.T) {
	d := NewStreamDecoder(WithTerminalFacts())
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"failed"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		delta, ok := event.(ir.MessageDelta)
		if !ok {
			continue
		}
		if delta.Terminal == nil || delta.Terminal.Category != ir.TerminalFailed || delta.Terminal.Native != "failed" {
			t.Fatalf("terminal = %+v", delta.Terminal)
		}
		return
	}
	t.Fatal("no message delta")
}

func TestStreamDecoderLegacyLeavesTerminalNil(t *testing.T) {
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	events, err := d.FeedJSON([]byte(`{"event_type":"interaction.completed","interaction":{"status":"failed"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if delta, ok := event.(ir.MessageDelta); ok {
			if delta.Terminal != nil {
				t.Fatalf("legacy decoder returned terminal %+v", delta.Terminal)
			}
			return
		}
	}
	t.Fatal("no message delta")
}

func TestStreamDecoderEarlyEOFIRemainsError(t *testing.T) {
	d := NewStreamDecoder(WithTerminalFacts())
	if _, err := d.FeedJSON([]byte(`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err == nil {
		t.Fatal("early EOF must stay a structural error")
	}
}

func TestDecodeResponseJSONWithTerminalIgnoresCaseVariants(t *testing.T) {
	// The companion must come from the same exact-name status the decoder
	// validated, not from a case-variant member that the second parse sees.
	for _, raw := range []string{
		`{"id":"r","model":"m","status":"failed","STATUS":"cancelled","steps":[]}`,
		`{"id":"r","model":"m","status":"future","Status":"failed","steps":[]}`,
	} {
		_, terminal, _, err := DecodeResponseJSONWithTerminal([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if raw[28] == 'f' && terminal != nil && terminal.Category != ir.TerminalFailed {
			t.Fatalf("exact status failed but terminal = %+v", terminal)
		}
		if strings.Contains(raw, `"status":"future"`) && terminal != nil {
			t.Fatalf("unknown status must have nil terminal, got %+v", terminal)
		}
	}
}
