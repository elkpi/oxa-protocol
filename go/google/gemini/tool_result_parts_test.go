package gemini

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func findToolResult(t *testing.T, req *ir.Request) ir.ToolResultBlock {
	t.Helper()
	for _, message := range req.Messages {
		for _, block := range message.Content {
			if result, ok := block.(ir.ToolResultBlock); ok {
				return result
			}
		}
	}
	t.Fatal("no ToolResultBlock decoded")
	return ir.ToolResultBlock{}
}

func TestDecodeFunctionResponseParts(t *testing.T) {
	const raw = `{"contents":[
		{"role":"model","parts":[{"functionCall":{"id":"c1","name":"weather","args":{}},"thoughtSignature":"SIG"}]},
		{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"weather","response":{"output":"18 C"},"parts":[
			{"text":"detail"},{"inlineData":{"mimeType":"image/png","data":"QQ=="}}
		]}}]}
	]}`
	req, losses, err := DecodeRequestJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	result := findToolResult(t, req)
	if len(result.Content) != 3 {
		t.Fatalf("content = %+v, want response text plus two parts", result.Content)
	}
	if text, ok := result.Content[0].(ir.TextBlock); !ok || text.Text != "18 C" {
		t.Fatalf("content[0] = %+v, want the response-derived text", result.Content[0])
	}
	if text, ok := result.Content[1].(ir.TextBlock); !ok || text.Text != "detail" {
		t.Fatalf("content[1] = %+v, want the first part text", result.Content[1])
	}
	image, ok := result.Content[2].(ir.ImageBlock)
	if !ok || image.MediaType != "image/png" || image.Data != "QQ==" {
		t.Fatalf("content[2] = %+v, want the inline image", result.Content[2])
	}
}

func TestDecodeFunctionResponsePartsDropsEmptyResponseText(t *testing.T) {
	const raw = `{"contents":[
		{"role":"model","parts":[{"functionCall":{"id":"c1","name":"weather","args":{}},"thoughtSignature":"SIG"}]},
		{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"weather","response":{"output":""},"parts":[
			{"inlineData":{"mimeType":"image/png","data":"QQ=="}}
		]}}]}
	]}`
	req, _, err := DecodeRequestJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	result := findToolResult(t, req)
	if len(result.Content) != 1 {
		t.Fatalf("content = %+v, want only the image part", result.Content)
	}
	if _, ok := result.Content[0].(ir.ImageBlock); !ok {
		t.Fatalf("content[0] = %+v, want an image block", result.Content[0])
	}
}

func toolResultRequest(content []ir.Block) *ir.Request {
	return &ir.Request{
		Model: "gemini-3-pro",
		Messages: []ir.Message{
			{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: "Weather in Paris?"}}},
			{Role: ir.RoleAssistant, Content: []ir.Block{
				ir.ToolUseBlock{ID: "c1", Name: "weather", Input: json.RawMessage(`"{\"city\":\"Paris\"}"`), Signature: "SIG"},
			}},
			{Role: ir.RoleUser, Content: []ir.Block{
				ir.ToolResultBlock{ToolUseID: "c1", Content: content},
			}},
		},
	}
}

func findFunctionResponsePart(t *testing.T, encoded []byte) Part {
	t.Helper()
	var wire Request
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	for _, content := range wire.Contents {
		for _, part := range content.Parts {
			if part.FunctionResponse != nil {
				return part
			}
		}
	}
	t.Fatal("no functionResponse encoded")
	return Part{}
}

func TestEncodeFunctionResponseParts(t *testing.T) {
	req := toolResultRequest([]ir.Block{
		ir.TextBlock{Text: "18 C"},
		ir.ImageBlock{MediaType: "image/png", Data: "QQ=="},
	})
	encoded, losses, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	part := findFunctionResponsePart(t, encoded)
	if got := string(part.FunctionResponse.Response); got != `{"output":""}` {
		t.Fatalf("response = %s, want an empty output object", got)
	}
	if len(part.FunctionResponse.Parts) != 2 {
		t.Fatalf("parts = %+v, want two", part.FunctionResponse.Parts)
	}
	if text := part.FunctionResponse.Parts[0].Text; text == nil || *text != "18 C" {
		t.Fatalf("parts[0] = %+v", part.FunctionResponse.Parts[0])
	}
	if image := part.FunctionResponse.Parts[1].InlineData; image == nil || image.MimeType != "image/png" || image.Data != "QQ==" {
		t.Fatalf("parts[1] = %+v", part.FunctionResponse.Parts[1])
	}
	if !strings.Contains(string(encoded), `"functionResponse"`) {
		t.Fatalf("wire lost the functionResponse: %s", encoded)
	}
}

func TestEncodeFunctionResponseMultiTextParts(t *testing.T) {
	req := toolResultRequest([]ir.Block{
		ir.TextBlock{Text: "first"},
		ir.TextBlock{Text: "second"},
	})
	encoded, _, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	part := findFunctionResponsePart(t, encoded)
	if len(part.FunctionResponse.Parts) != 2 {
		t.Fatalf("parts = %+v, want two text parts", part.FunctionResponse.Parts)
	}
	if got := string(part.FunctionResponse.Response); got != `{"output":""}` {
		t.Fatalf("response = %s", got)
	}
}

func TestEncodeFunctionResponseRawProjectionReportsPhaseLoss(t *testing.T) {
	req := toolResultRequest([]ir.Block{ir.TextBlock{Text: "18 C", Phase: ir.MessagePhaseCommentary}})
	result := req.Messages[2].Content[0].(ir.ToolResultBlock)
	result.Native = []ir.NativeAnnotation{{
		Source: "google", Kind: "function_response", Value: `{"output":"18 C"}`,
	}}
	req.Messages[2].Content[0] = result

	encoded, losses, err := EncodeRequestJSON(req)
	if err != nil {
		t.Fatal(err)
	}
	part := findFunctionResponsePart(t, encoded)
	if got := string(part.FunctionResponse.Response); got != `{"output":"18 C"}` {
		t.Fatalf("response = %s, want raw projection preserved", got)
	}
	if len(losses) != 1 || losses[0].Path != "messages[2].content[0].content[0].phase" ||
		losses[0].Field != "phase" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
}
