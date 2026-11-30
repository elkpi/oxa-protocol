package chatcompletions

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestGoogleNativeToolDroppedByChatCompletions(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{ir.TextBlock{Text: "hi"}},
		}},
		Tools: []ir.Tool{{
			Type:       ir.ToolTypeNative,
			Name:       "googleSearch",
			Source:     "google",
			Definition: `{"googleSearch":{}}`,
		}},
	}
	_, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest() error = %v", err)
	}
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want exactly one N-NT-3 loss", losses)
	}
	want := ir.Loss{
		Path:   "tools[0]",
		Field:  "type",
		Reason: ir.LossUnsupportedSemantic,
		Detail: `native tool "googleSearch" from "google" cannot be represented by the target protocol`,
	}
	if losses[0] != want {
		t.Fatalf("loss = %+v, want %+v", losses[0], want)
	}
}
