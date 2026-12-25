package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func citationResponse() *ir.Response {
	return &ir.Response{
		ID:         "resp_cite",
		Model:      "m",
		StopReason: ir.StopEndTurn,
		Content: []ir.Block{
			ir.TextBlock{Text: "A🌍"},
			ir.ThinkingBlock{Thinking: "plan"},
			ir.TextBlock{Text: "B"},
		},
	}
}

func TestEncodeResponseWithCitationsNestedAndShifted(t *testing.T) {
	resp := citationResponse()
	citations := []ir.WebCitation{
		{BlockIndex: 2, URL: "https://example.test/b", Title: "", StartIndex: 0, EndIndex: 1},
		{BlockIndex: 0, URL: "https://example.test/a", Title: "A", StartIndex: 1, EndIndex: 2},
	}
	out, losses, err := EncodeResponseWithCitations(resp, citations)
	if err != nil {
		t.Fatalf("EncodeResponseWithCitations: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v, want none", losses)
	}
	if len(out.Choices) != 1 || len(out.Choices[0].Message.Annotations) != 2 {
		t.Fatalf("message annotations = %+v", out.Choices[0].Message.Annotations)
	}
	// Concatenated content is "A🌍B"; UTF-16 offsets are A=0, 🌍=1..3, B=3..4.
	first := out.Choices[0].Message.Annotations[0]
	if first.Type != "url_citation" || first.URLCitation.URL != "https://example.test/b" ||
		first.URLCitation.Title != "" || first.URLCitation.StartIndex != 3 || first.URLCitation.EndIndex != 4 {
		t.Fatalf("first annotation = %+v", first)
	}
	second := out.Choices[0].Message.Annotations[1]
	if second.URLCitation.StartIndex != 1 || second.URLCitation.EndIndex != 3 {
		t.Fatalf("second annotation = %+v", second)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	message := doc["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	annotation := message["annotations"].([]any)[0].(map[string]any)
	nested, ok := annotation["url_citation"].(map[string]any)
	if annotation["type"] != "url_citation" || !ok || nested["title"] != "" || nested["url"] != "https://example.test/b" {
		t.Fatalf("wire annotation = %s", raw)
	}
	if _, present := nested["url_citation"]; present {
		t.Fatalf("nested payload wrapped twice: %s", raw)
	}
}

func TestDefaultEncodeResponseIgnoresCitationsInOutput(t *testing.T) {
	resp := citationResponse()
	resp.Content = []ir.Block{ir.TextBlock{Text: "A", Citations: []ir.TextCitation{
		{Source: ir.CitationSourceOpenAI, Value: `{"type":"url_citation"}`},
	}}}
	out, losses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}
	if len(out.Choices[0].Message.Annotations) != 0 {
		t.Fatalf("default annotations = %+v, want none", out.Choices[0].Message.Annotations)
	}
	if len(losses) != 1 || losses[0].Field != "citations" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v, want one citations loss", losses)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"annotations"`) {
		t.Fatalf("default wire output contains annotations: %s", raw)
	}
}

func TestEncodeResponseWithCitationsKeepsTextBlockCitationLoss(t *testing.T) {
	resp := citationResponse()
	resp.Content[0] = ir.TextBlock{Text: "A🌍", Citations: []ir.TextCitation{
		{Source: ir.CitationSourceAnthropic, Value: `{"type":"char_location"}`},
	}}
	out, losses, err := EncodeResponseWithCitations(resp, []ir.WebCitation{
		{BlockIndex: 0, URL: "https://example.test/a", Title: "A", StartIndex: 0, EndIndex: 1},
	})
	if err != nil {
		t.Fatalf("EncodeResponseWithCitations: %v", err)
	}
	if len(out.Choices[0].Message.Annotations) != 1 {
		t.Fatalf("annotations = %+v", out.Choices[0].Message.Annotations)
	}
	if len(losses) != 1 || losses[0].Field != "citations" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v, want one citations loss", losses)
	}
}

func TestEncodeResponseWithCitationsEmptyCompanionOmitsAnnotations(t *testing.T) {
	out, losses, err := EncodeResponseWithCitations(citationResponse(), nil)
	if err != nil {
		t.Fatalf("EncodeResponseWithCitations: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"annotations"`) {
		t.Fatalf("empty companion wrote annotations: %s", raw)
	}
}

func TestEncodeResponseWithCitationsRejectsMalformedCompanion(t *testing.T) {
	resp := citationResponse()
	for name, citations := range map[string][]ir.WebCitation{
		"empty url":           {{BlockIndex: 0, URL: "", Title: "A", StartIndex: 0, EndIndex: 1}},
		"block out of range":  {{BlockIndex: 3, URL: "https://example.test/a", StartIndex: 0, EndIndex: 1}},
		"negative block":      {{BlockIndex: -1, URL: "https://example.test/a", StartIndex: 0, EndIndex: 1}},
		"negative start":      {{BlockIndex: 0, URL: "https://example.test/a", StartIndex: -1, EndIndex: 1}},
		"range out of bounds": {{BlockIndex: 0, URL: "https://example.test/a", StartIndex: 0, EndIndex: 3}},
		"inverted range":      {{BlockIndex: 0, URL: "https://example.test/a", StartIndex: 2, EndIndex: 1}},
		"empty range":         {{BlockIndex: 0, URL: "https://example.test/a", StartIndex: 1, EndIndex: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			if out, _, err := EncodeResponseWithCitations(resp, citations); err == nil || out != nil {
				t.Fatalf("got (%+v, %v), want structural error", out, err)
			}
		})
	}
	nonText := &ir.Response{
		ID: "resp_nontext", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.ThinkingBlock{Thinking: "x"}},
	}
	if _, _, err := EncodeResponseWithCitations(nonText, []ir.WebCitation{
		{BlockIndex: 0, URL: "https://example.test/a", StartIndex: 0, EndIndex: 1},
	}); err == nil {
		t.Fatal("non-TextBlock companion accepted")
	}
}

func TestDecodeResponseStillReportsAnnotationsLoss(t *testing.T) {
	raw := []byte(`{"id":"resp_cite","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"A","annotations":[{"type":"url_citation","url_citation":{"start_index":0,"end_index":1,"title":"A","url":"https://example.test/a"}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	_, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatalf("DecodeResponseJSON: %v", err)
	}
	if len(losses) != 1 || losses[0].Path != "choices[0].message.annotations" ||
		losses[0].Field != "annotations" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one message.annotations unmapped-field loss", losses)
	}
}

func TestDecodeRequestTypedReportsAnnotationsLoss(t *testing.T) {
	wire := &Request{
		Model: "m",
		Messages: []Message{
			{Role: RoleUser, Content: "hi", Annotations: []Annotation{{Type: "url_citation"}}},
			{Role: RoleTool, ToolCallID: "call_1", Content: "ok", Annotations: []Annotation{{Type: "url_citation"}}},
		},
	}
	_, losses, err := DecodeRequest(wire)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if len(losses) != 2 ||
		losses[0].Path != "messages[0].annotations" || losses[0].Field != "annotations" ||
		losses[0].Reason != ir.LossUnmappedField ||
		losses[1].Path != "messages[1].annotations" || losses[1].Field != "annotations" ||
		losses[1].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want two message.annotations unmapped-field losses", losses)
	}
}

func TestDecodeRequestJSONReportsAnnotationsLoss(t *testing.T) {
	_, losses, err := DecodeRequestJSON([]byte(`{"model":"m","messages":[{"role":"user","content":"hi","annotations":[{"type":"url_citation"}]}]}`))
	if err != nil {
		t.Fatalf("DecodeRequestJSON: %v", err)
	}
	if len(losses) != 1 || losses[0].Path != "messages[0].annotations" ||
		losses[0].Field != "annotations" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one request message.annotations unmapped-field loss", losses)
	}
}

func TestDecodeResponseTypedReportsAnnotationsLoss(t *testing.T) {
	wire, _, err := EncodeResponseWithCitations(citationResponse(), []ir.WebCitation{
		{BlockIndex: 0, URL: "https://example.test/a", Title: "A", StartIndex: 0, EndIndex: 1},
	})
	if err != nil {
		t.Fatalf("EncodeResponseWithCitations: %v", err)
	}
	_, losses, err := DecodeResponse(wire)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if len(losses) != 1 || losses[0].Path != "choices[0].message.annotations" ||
		losses[0].Field != "annotations" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one message.annotations unmapped-field loss", losses)
	}
}
