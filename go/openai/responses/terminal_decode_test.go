package responses

import (
	"bytes"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func terminalResponse(status string) *Response {
	return &Response{ID: "r", Model: "m", Status: status}
}

func TestDecodeResponseWithTerminalMapsNativeStatuses(t *testing.T) {
	cases := []struct {
		name     string
		wire     *Response
		stop     ir.StopReason
		category ir.TerminalCategory
		native   string
		terminal bool
		losses   int
	}{
		{"completed", terminalResponse(StatusCompleted), ir.StopEndTurn, ir.TerminalCompleted, "completed", true, 0},
		{"incomplete max tokens", &Response{ID: "r", Model: "m", Status: StatusIncomplete,
			IncompleteDetails: &IncompleteWire{Reason: IncompleteReasonMaxOutputTokens}},
			ir.StopMaxTokens, ir.TerminalIncomplete, "max_output_tokens", true, 0},
		{"incomplete content filter", &Response{ID: "r", Model: "m", Status: StatusIncomplete,
			IncompleteDetails: &IncompleteWire{Reason: IncompleteReasonContentFilter}},
			ir.StopOther, ir.TerminalIncomplete, "content_filter", true, 1},
		{"incomplete unknown reason", &Response{ID: "r", Model: "m", Status: StatusIncomplete,
			IncompleteDetails: &IncompleteWire{Reason: "future_reason"}},
			ir.StopOther, ir.TerminalIncomplete, "", true, 1},
		{"refusal", &Response{ID: "r", Model: "m", Status: StatusFailed,
			Error: &ErrorWire{Code: ErrorCodeRefusal, Message: "no"}},
			ir.StopRefusal, ir.TerminalRefusal, "refusal", true, 0},
		{"completed with refusal content", &Response{ID: "r", Model: "m", Status: StatusCompleted,
			Output: []OutputItem{{Type: ItemTypeMessage, Content: []OutputContent{{Type: "refusal", Refusal: "no"}}}}},
			ir.StopRefusal, ir.TerminalRefusal, "refusal", true, 0},
		{"failed with error", &Response{ID: "r", Model: "m", Status: StatusFailed,
			Error: &ErrorWire{Code: "server_error", Message: "down"}},
			ir.StopOther, ir.TerminalFailed, "failed", true, 1},
		{"failed without error", terminalResponse(StatusFailed),
			ir.StopOther, ir.TerminalFailed, "failed", true, 1},
		{"unknown status", terminalResponse("queued"),
			ir.StopOther, "", "", false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, terminal, losses, err := DecodeResponseWithTerminal(tc.wire)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StopReason != tc.stop {
				t.Fatalf("stop = %q, want %q", resp.StopReason, tc.stop)
			}
			if len(losses) != tc.losses {
				t.Fatalf("losses = %+v, want %d", losses, tc.losses)
			}
			if tc.terminal {
				if terminal == nil {
					t.Fatal("missing terminal")
				}
				if terminal.Category != tc.category || terminal.Native != tc.native {
					t.Fatalf("terminal = %+v, want %q/%q", terminal, tc.category, tc.native)
				}
			} else if terminal != nil {
				t.Fatalf("terminal = %+v, want nil", terminal)
			}
		})
	}
}

func TestDecodeResponseLegacyEntry(t *testing.T) {
	_, losses, err := DecodeResponse(terminalResponse(StatusFailed))
	if err != nil || len(losses) != 1 {
		t.Fatalf("decode: %v %+v", err, losses)
	}
}

// refusalContentOutput builds an output array carrying one refusal message part.
func refusalContentOutput() []OutputItem {
	return []OutputItem{{Type: ItemTypeMessage, Content: []OutputContent{{Type: "refusal", Refusal: "no"}}}}
}

// TestDecodeResponseWithTerminalRefusalContentWinsOverEnvelope covers spec/11's
// rule that a refusal signal takes priority over the envelope status for the
// explicit entry. The returned stop reason must agree with the companion
// category; a default entry keeps its StopOther projection.
func TestDecodeResponseWithTerminalRefusalContentWinsOverEnvelope(t *testing.T) {
	cases := []struct {
		name string
		wire *Response
	}{
		{"failed", &Response{ID: "r", Model: "m", Status: StatusFailed, Output: refusalContentOutput()}},
		{"incomplete content filter", &Response{ID: "r", Model: "m", Status: StatusIncomplete,
			IncompleteDetails: &IncompleteWire{Reason: IncompleteReasonContentFilter}, Output: refusalContentOutput()}},
		{"incomplete max tokens", &Response{ID: "r", Model: "m", Status: StatusIncomplete,
			IncompleteDetails: &IncompleteWire{Reason: IncompleteReasonMaxOutputTokens}, Output: refusalContentOutput()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, terminal, _, err := DecodeResponseWithTerminal(tc.wire)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StopReason != ir.StopRefusal {
				t.Fatalf("stop = %q, want refusal", resp.StopReason)
			}
			if terminal == nil || terminal.Category != ir.TerminalRefusal || terminal.Native != "refusal" {
				t.Fatalf("terminal = %+v, want refusal/refusal", terminal)
			}
			if err := ir.ValidateTerminal(terminal, resp.StopReason); err != nil {
				t.Fatalf("terminal does not agree with stop: %v", err)
			}
			if tc.name == "failed" {
				encoded, _, err := EncodeResponseWithTerminal(resp, terminal)
				if err != nil {
					t.Fatalf("explicit encode rejected a valid pair: %v", err)
				}
				replayed, replayedTerminal, _, err := DecodeResponseWithTerminal(encoded)
				if err != nil {
					t.Fatal(err)
				}
				if replayed.StopReason != ir.StopRefusal || replayedTerminal == nil ||
					replayedTerminal.Category != ir.TerminalRefusal {
					t.Fatalf("replay = %q/%+v, want refusal/refusal", replayed.StopReason, replayedTerminal)
				}
			}
		})
	}
}

// TestDecodeResponseWithTerminalUnknownStatusKeepsNoCompanion pins that an
// unknown status never synthesizes a refusal companion that would disagree
// with its StopOther projection.
func TestDecodeResponseWithTerminalUnknownStatusKeepsNoCompanion(t *testing.T) {
	wire := &Response{ID: "r", Model: "m", Status: "queued", Output: refusalContentOutput()}
	resp, terminal, losses, err := DecodeResponseWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != ir.StopOther || terminal != nil {
		t.Fatalf("resp/terminal = %q/%+v, want other/nil", resp.StopReason, terminal)
	}
	if len(losses) != 1 || losses[0].Path != "status" || losses[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses = %+v, want one status unmapped-value", losses)
	}
}

// TestDecodeResponseDefaultEntryIgnoresRefusalContentExtension pins that the
// default (legacy) entry keeps its StopOther projection and single loss; only the
// explicit companion entry classifies the refusal.
func TestDecodeResponseDefaultEntryIgnoresRefusalContentExtension(t *testing.T) {
	wire := &Response{ID: "r", Model: "m", Status: StatusFailed, Output: refusalContentOutput()}
	resp, losses, err := DecodeResponse(wire)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != ir.StopOther {
		t.Fatalf("stop = %q, want other", resp.StopReason)
	}
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want 1", losses)
	}
}

func TestDecodeResponseJSONWithTerminalOmitsIRField(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[]}`)
	resp, terminal, _, err := DecodeResponseJSONWithTerminal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if terminal == nil || terminal.Category != ir.TerminalCompleted {
		t.Fatalf("terminal = %+v", terminal)
	}
	encoded, err := ir.MarshalResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("terminal")) {
		t.Fatalf("terminal leaked: %s", encoded)
	}
}

func TestDecodeResponseWithTerminalMarksToolUseAsRequiresAction(t *testing.T) {
	wire := &Response{
		ID: "r", Model: "m", Status: StatusCompleted,
		Output: []OutputItem{{
			Type: ItemTypeFunctionCall, ID: "fc", CallID: "c", Name: "f", Arguments: "{}",
		}},
	}
	resp, terminal, _, err := DecodeResponseWithTerminal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != ir.StopToolUse {
		t.Fatalf("stop = %q, want tool_use", resp.StopReason)
	}
	if terminal == nil || terminal.Category != ir.TerminalRequiresAction || terminal.Native != "completed" {
		t.Fatalf("terminal = %+v", terminal)
	}
}
