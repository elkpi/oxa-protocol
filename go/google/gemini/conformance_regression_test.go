package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestInvalidToolAnswerTurns(t *testing.T) {
	const prefix = `{"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"}}]}`
	for name, suffix := range map[string]string{
		"terminal call":           `]}`,
		"text instead of result":  `,{"role":"user","parts":[{"text":"next"}]}]}`,
		"result in model content": `,{"role":"model","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"ok"}}}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := DecodeRequestJSON([]byte(prefix + suffix)); err == nil {
				t.Fatal("expected an invalid tool answer turn to fail")
			}
		})
	}
}

func TestCrossTurnFunctionResponseIsRejected(t *testing.T) {
	const wire = `{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"A"}}},{"functionResponse":{"id":"c","name":"f","response":{"output":"C"}}}]}]}`
	if _, _, err := DecodeRequestJSON([]byte(wire)); err == nil {
		t.Fatal("expected cross-turn response to be rejected")
	}
}

func TestNullResponseAnnotationFallsBackToObject(t *testing.T) {
	const wire = `{"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":null}}}]}]}`
	request, _, err := DecodeRequestJSON([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	result := request.Messages[2].Content[0].(ir.ToolResultBlock)
	result.Native[0].Value = "null"
	request.Messages[2].Content[0] = result
	encoded, _, err := EncodeRequestJSON(request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"response":{"output":"null"}`) {
		t.Fatalf("expected object with projected text, got %s", encoded)
	}
}

func TestFunctionResponsePreservesCompactSource(t *testing.T) {
	const body = `{"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }}`
	wire := `{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":` + body + `}}]}]}`
	request, losses, err := DecodeRequestJSON([]byte(wire))
	if err != nil || len(losses) != 0 {
		t.Fatalf("decode: %v, %+v", err, losses)
	}
	result := request.Messages[2].Content[0].(ir.ToolResultBlock)
	if got := result.Content[0].(ir.TextBlock).Text; got != `{"2":1.00,"1":[1e400,{"z":"\u0061"}]}` {
		t.Fatalf("text = %s", got)
	}
	encoded, _, err := EncodeRequestJSON(request)
	if err != nil || !strings.Contains(string(encoded), body) {
		t.Fatalf("encoded: %s, %v", encoded, err)
	}
}

func TestEncodeDropsOrphanResponseSchema(t *testing.T) {
	request, _, err := DecodeRequestJSON([]byte(`{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Params.ResponseFormat = nil
	wire, losses, err := EncodeRequestJSON(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if strings.Contains(string(wire), "responseSchema") || strings.Contains(string(wire), "generationConfig") {
		t.Fatalf("orphan schema annotation leaked into the wire: %s", wire)
	}
}

func TestDecodeRequestJSONLossSourceOrder(t *testing.T) {
	const input = `{"zeta":0,"contents":[{"parts":[{"mystery":true,"text":"hi","other":1}]}],"alpha":0}`
	for i := 0; i < 50; i++ {
		_, losses, err := DecodeRequestJSON([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(losses))
		for _, l := range losses {
			got = append(got, l.Path)
		}
		if strings.Join(got, ",") != "zeta,contents[0].parts[0].mystery,contents[0].parts[0].other,alpha" {
			t.Fatalf("loss order: %v", got)
		}
	}
}

func TestEmptyTextSurvivesNonstreamRoundTrip(t *testing.T) {
	request, _, err := DecodeRequestJSON([]byte(`{"contents":[{"parts":[{"text":""}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	wire, _, err := EncodeRequestJSON(request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"text":""`) {
		t.Fatalf("empty text lost: %s", wire)
	}
}

func TestEncodeRejectsBothResponseSchemaDialects(t *testing.T) {
	request, _, err := DecodeRequestJSON([]byte(`{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Native = append(request.Native, ir.NativeAnnotation{
		Source: "google", Kind: "response_json_schema", Value: `{"type":"STRING"}`,
	})
	for _, order := range [][]ir.NativeAnnotation{
		request.Native,
		{request.Native[1], request.Native[0]},
	} {
		request.Native = order
		if _, _, err := EncodeRequestJSON(request); err == nil {
			t.Fatal("expected both dialect annotations to be rejected")
		}
	}
	// The rule does not depend on params being present.
	request.Params = ir.Params{}
	if _, _, err := EncodeRequestJSON(request); err == nil {
		t.Fatal("expected both dialect annotations to be rejected without params")
	}
}

func TestEncodeRejectsBothToolResponseSchemaDialects(t *testing.T) {
	request, _, err := DecodeRequestJSON([]byte(`{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","response":{"type":"STRING"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	other := ir.NativeAnnotation{Source: "google", Kind: "response_json_schema", Value: `{"type":"STRING"}`}
	original := request.Tools[0].Native[0]
	for _, native := range [][]ir.NativeAnnotation{
		{original, other},
		{other, original},
	} {
		request.Tools[0].Native = native
		if _, _, err := EncodeRequestJSON(request); err == nil {
			t.Fatal("expected both tool response schema annotations to be rejected")
		}
	}
}

func TestEncodeUsesCurrentSchemaNotStaleAnnotation(t *testing.T) {
	request, _, err := DecodeRequestJSON([]byte(`{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"enum":["A"],"type":"STRING"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Params.ResponseFormat.Schema = json.RawMessage(`{"enum":["B"],"type":"STRING"}`)
	wire, losses, err := EncodeRequestJSON(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if strings.Contains(string(wire), `"enum":["A"]`) || !strings.Contains(string(wire), `"enum":["B"]`) {
		t.Fatalf("stale schema text won: %s", wire)
	}
}

func TestDecodeNativeToolsPreservesMemberOrder(t *testing.T) {
	const raw = `{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"urlContext":{},"googleSearch":{},"codeExecution":{}}]}`
	for attempt := 0; attempt < 100; attempt++ {
		req, _, err := DecodeRequestJSON([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Tools) != 3 || req.Tools[0].Name != "urlContext" || req.Tools[1].Name != "googleSearch" || req.Tools[2].Name != "codeExecution" {
			t.Fatalf("native tools out of source order on attempt %d: %+v", attempt, req.Tools)
		}
	}
}

func TestGoogleNativeToolDefinitionRetainsRawValue(t *testing.T) {
	const rawValue = `{ "ttl" : 1e+02 }`
	const request = `{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"googleSearch":` + rawValue + `}]}`
	req, _, err := DecodeRequestJSON([]byte(request))
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Tools[0].Definition; got != `{"googleSearch":`+rawValue+`}` {
		t.Fatalf("definition lost raw value: %s", got)
	}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), rawValue) {
		t.Fatalf("wire lost raw value: %s", wire)
	}
}

func TestEncodeNativeToolsPreservesOrderAndDuplicates(t *testing.T) {
	const raw = `{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"urlContext":{},"googleSearch":{}},{"googleSearch":{"other":true}}]}`
	req, _, err := DecodeRequestJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	wire, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	text := string(wire)
	if strings.Index(text, `"urlContext"`) > strings.Index(text, `"googleSearch"`) || strings.Count(text, `"googleSearch"`) != 2 {
		t.Fatalf("native tools reordered or dropped: %s", wire)
	}
}

func TestToolInputUsesIRStringToken(t *testing.T) {
	req, _, err := DecodeRequestJSON([]byte(`{"contents":[{"role":"model","parts":[{"functionCall":{"name":"f","args":{"x":1}},"thoughtSignature":"sig"}]},{"role":"user","parts":[{"functionResponse":{"name":"f","response":{"output":"ok"}}}]}]}`))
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

func TestRequestJSONRetainsRawFunctionArguments(t *testing.T) {
	const args = `{ "city" : "P\\u0041ris", "n" : 1e+02 }`
	const raw = `{"model":"m","contents":[{"role":"model","parts":[{"functionCall":{"name":"f","args":` + args + `},"thoughtSignature":"sig"}]},{"role":"user","parts":[{"functionResponse":{"name":"f","response":{"output":"ok"}}}]}]}`
	req, _, err := DecodeRequestJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), args) {
		t.Fatalf("function args were rewritten: %s", encoded)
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

// TestStreamChunkJSONRetainsRawFunctionArguments pins INV-1 for the streaming
// encoder: callers marshal the returned Response chunks with encoding/json, so
// the chunk type itself must restore the opaque argument token.
func TestStreamChunkJSONRetainsRawFunctionArguments(t *testing.T) {
	const args = `{ "city" : "P\\u0041ris", "n" : 1e+02 }`
	chunk := &Response{Candidates: []Candidate{{Index: 0, Content: &Content{
		Role:  "model",
		Parts: []Part{{FunctionCall: &FunctionCall{Name: "f", Args: json.RawMessage(args)}}},
	}}}}
	encoded, err := EncodeStreamChunkJSON(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), args) {
		t.Fatalf("stream chunk rewrote function args: %s", encoded)
	}
}
