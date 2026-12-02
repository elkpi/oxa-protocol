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

func TestMaxTokensResponseIsNotIncomplete(t *testing.T) {
	resp := &ir.Response{ID: "resp_1", Model: "m", StopReason: ir.StopMaxTokens}
	_, _, err := EncodeResponseJSON(resp)
	if err == nil || !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("error = %v", err)
	}
}
