package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestDocumentAltSourcesAreNotFileParts(t *testing.T) {
	req := &ir.Request{
		Model: "m", Params: ir.Params{MaxTokens: ptr(int64(1))},
		Messages: []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{
			ir.TextBlock{Text: "keep"},
			ir.DocumentBlock{MediaType: "text/plain", Text: "notes"},
			ir.DocumentBlock{ContentText: "body"},
			ir.DocumentBlock{Content: []ir.Block{ir.TextBlock{Text: "figure"}}},
			ir.DocumentBlock{Data: "JVBERi0xLjcK", MediaType: "application/pdf", Text: "also"},
		}}},
	}
	wire, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"file"`) {
		t.Fatalf("alt document sources must not render file parts: %s", raw)
	}
	if len(losses) != 4 {
		t.Fatalf("want 4 document losses, got %+v", losses)
	}
	for i, loss := range losses {
		if loss.Reason != ir.LossUnsupportedSemantic || loss.Field != "content" {
			t.Fatalf("loss %d: %+v", i, loss)
		}
	}
	if losses[3].Detail != "IR DocumentBlock carries conflicting file sources" {
		t.Fatalf("mixed source detail: %s", losses[3].Detail)
	}
	for _, loss := range losses[:3] {
		if loss.Detail != "IR DocumentBlock carries no supported file source" {
			t.Fatalf("plain source detail: %s", loss.Detail)
		}
	}
}
