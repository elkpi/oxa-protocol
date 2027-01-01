package oxa_test

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

func TestCompactionItemResponseUsesCanonicalLossDetail(t *testing.T) {
	response := &ir.Response{
		ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.CompactionItemBlock{EncryptedContent: "cipher"}, ir.TextBlock{Text: `{"q":"yes"}`}},
		Usage:   ir.Usage{InputTokens: 1, OutputTokens: 1},
	}
	for _, tc := range []struct {
		name   string
		encode func(*ir.Response) ([]ir.Loss, error)
	}{
		{"gemini", func(resp *ir.Response) ([]ir.Loss, error) {
			_, losses, err := gemini.EncodeResponse(resp)
			return losses, err
		}},
		{"interactions", func(resp *ir.Response) ([]ir.Loss, error) {
			_, losses, err := interactions.EncodeResponseJSON(resp)
			return losses, err
		}},
		{"jev", func(resp *ir.Response) ([]ir.Loss, error) {
			_, losses, err := jev.EncodeResponse(resp)
			return losses, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			losses, err := tc.encode(response)
			if err != nil {
				t.Fatal(err)
			}
			for _, loss := range losses {
				if loss.Path == "content[0]" {
					if loss.Field != "type" || loss.Reason != ir.LossUnsupportedSemantic || loss.Detail != "Responses compaction item cannot be represented on the target face" {
						t.Fatalf("unexpected compaction loss: %+v", loss)
					}
					return
				}
			}
			t.Fatalf("missing compaction loss: %+v", losses)
		})
	}
}
