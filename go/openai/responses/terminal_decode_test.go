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
