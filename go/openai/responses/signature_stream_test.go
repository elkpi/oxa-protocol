package responses

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func collectStreamLosses(t *testing.T, e *StreamEncoder, events ...ir.Event) []ir.Loss {
	t.Helper()
	var out []ir.Loss
	for _, ev := range events {
		_, losses, err := e.Apply(ev)
		if err != nil {
			t.Fatalf("apply %T: %v", ev, err)
		}
		out = append(out, losses...)
	}
	return out
}

func TestThinkingSignatureOnStartLossUsesEventOrdinal(t *testing.T) {
	e := NewStreamEncoder()
	losses := collectStreamLosses(t, e,
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Signature: "SIG"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "think"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "SIG2"}},
		ir.ContentBlockStop{Index: 0},
		ir.MessageDelta{StopReason: ir.StopEndTurn},
		ir.MessageDone{},
	)
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want exactly the start-carried signature loss", losses)
	}
	if losses[0].Path != "events[1].block" || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("start loss = %+v, want path events[1].block field signature", losses[0])
	}
}

func TestThinkingSignatureDeltaLossUsesEventOrdinal(t *testing.T) {
	e := NewStreamEncoder()
	losses := collectStreamLosses(t, e,
		ir.MessageStart{ID: "r", Model: "m"},
		ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "think"}},
		ir.ContentBlockDelta{Index: 0, Delta: ir.SignatureDelta{Signature: "SIG"}},
		ir.ContentBlockStop{Index: 0},
		ir.MessageDelta{StopReason: ir.StopEndTurn},
		ir.MessageDone{},
	)
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want exactly one signature loss", losses)
	}
	if losses[0].Path != "events[3].delta" || losses[0].Field != "signature" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("delta loss = %+v, want path events[3].delta field signature", losses[0])
	}
}
