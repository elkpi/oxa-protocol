package chatcompletions

import (
	"math"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestChatEncodeRejectsTotalOverflow(t *testing.T) {
	resp := &ir.Response{
		ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "x"}},
		Usage:   ir.Usage{InputTokens: math.MaxInt64, OutputTokens: 1},
	}
	if _, _, err := EncodeResponse(resp); err == nil {
		t.Fatal("want derived total overflow error")
	}
}
