package interactions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestObjectFunctionResultIsStructuralError(t *testing.T) {
	raw := []byte(`{
		"model":"m",
		"input":[
			{"type":"user_input","content":[{"type":"text","text":"Weather?"}]},
			{"type":"function_call","id":"fc_1","name":"weather","arguments":{}},
			{"type":"function_result","call_id":"fc_1","result":{"temp":"18 C"}}
		]
	}`)
	_, losses, err := DecodeRequestJSON(raw)
	if err == nil {
		t.Fatal("expected a structural error")
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
}

func TestFunctionArgumentsPreserveRawJSONOnEncode(t *testing.T) {
	arguments := `{ "city": "P\u0061ris", "n": 1e+01 }`
	call := `{"type":"function_call","id":"c1","name":"weather","arguments":` + arguments + `}`
	requestRaw := []byte(`{"model":"m","input":[` + call + `,{"type":"function_result","call_id":"c1","result":"ok"}]}`)
	responseRaw := []byte(`{"id":"r","model":"m","status":"requires_action","steps":[` + call + `]}`)
	request, _, err := DecodeRequestJSON(requestRaw)
	if err != nil {
		t.Fatal(err)
	}
	response, _, err := DecodeResponseJSON(responseRaw)
	if err != nil {
		t.Fatal(err)
	}
	for name, encode := range map[string]func() ([]byte, error){
		"request":  func() ([]byte, error) { raw, _, err := EncodeRequestJSON(request); return raw, err },
		"response": func() ([]byte, error) { raw, _, err := EncodeResponseJSON(response); return raw, err },
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := encode()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), arguments) {
				t.Fatalf("tool arguments lost their source bytes: %s", raw)
			}
		})
	}
}

func TestFunctionToolRequiresParameters(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","tools":[{"type":"function","name":"f"}]}`)
	if _, _, err := DecodeRequestJSON(raw); err == nil {
		t.Fatal("expected a structural error for missing parameters")
	}
}

func TestEmptyThoughtIsEncodeErrorNotPanic(t *testing.T) {
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleAssistant, Content: []ir.Block{ir.ThinkingBlock{}}}},
	}
	if _, _, err := EncodeRequestJSON(req); err == nil {
		t.Fatal("expected an encode error for an empty thought block")
	}
}

func TestMaxTokensResponseIsNotIncomplete(t *testing.T) {
	resp := &ir.Response{ID: "resp_1", Model: "m", StopReason: ir.StopMaxTokens}
	_, _, err := EncodeResponseJSON(resp)
	if err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("error = %v", err)
	}
}
