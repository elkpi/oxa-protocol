package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestToolInputUsesIRStringToken(t *testing.T) {
	req, _, err := DecodeRequestJSON([]byte(`{"contents":[{"role":"model","parts":[{"functionCall":{"name":"f","args":{"x":1}},"thoughtSignature":"sig"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ir.MarshalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Messages []struct {
			Content []struct {
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(doc, &root); err != nil {
		t.Fatal(err)
	}
	var input string
	if err := json.Unmarshal(root.Messages[0].Content[0].Input, &input); err != nil {
		t.Fatalf("IR input is not a string token: %s: %v", root.Messages[0].Content[0].Input, err)
	}
	if input != `{"x":1}` {
		t.Fatalf("input = %q", input)
	}
	wire, _, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(wire.Contents[0].Parts[0].FunctionCall.Args); got != input {
		t.Fatalf("args = %q", got)
	}
}

func TestCustomSyntheticToolIDOmitsFunctionResponseID(t *testing.T) {
	opt := WithToolUseIDGenerator("mine_", func(ToolUseIDContext) string { return "42" })
	req, _, err := DecodeRequestJSON([]byte(`{"contents":[{"role":"model","parts":[{"functionCall":{"name":"f","args":{}},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"name":"f","response":{"output":"ok"}}}]}]}`), opt)
	if err != nil {
		t.Fatal(err)
	}
	wire, _, err := EncodeRequest(req, opt)
	if err != nil {
		t.Fatal(err)
	}
	if got := wire.Contents[1].Parts[0].FunctionResponse.ID; got != "" {
		t.Fatalf("synthetic response id leaked: %q", got)
	}
}

func TestStreamEncoderEnforcesIndexesAndTerminalOrder(t *testing.T) {
	e := NewStreamEncoder()
	if _, _, err := e.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 1, Block: ir.TextBlock{}}); err == nil {
		t.Fatal("accepted non-contiguous block index")
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockDelta{Index: 1, Delta: ir.TextDelta{Text: "x"}}); err == nil {
		t.Fatal("accepted wrong delta index")
	}
	if _, _, err := e.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn}); err == nil {
		t.Fatal("accepted terminal with open block")
	}
	if _, _, err := e.Apply(ir.ContentBlockStop{Index: 1}); err == nil {
		t.Fatal("accepted wrong stop index")
	}
}

func TestStreamEncoderAcceptsStartSignatureAndDelta(t *testing.T) {
	e := NewStreamEncoder()
	if _, _, err := e.Apply(ir.MessageStart{ID: "r", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{Signature: "start"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "end"}}); err != nil {
		t.Fatalf("start signature consumed delta budget: %v", err)
	}
	if _, _, err := e.Apply(ir.ContentBlockDelta{Index: 0, Delta: ir.TextDelta{Text: "late"}}); err == nil {
		t.Fatal("accepted text after signature delta")
	}
}
