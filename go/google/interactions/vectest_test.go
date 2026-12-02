package interactions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/internal/vectest"
	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

type vectorConverter struct{}

func (vectorConverter) Face() string { return "interactions" }

func (vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw)
}

func (vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
	return DecodeResponseJSON(raw)
}

func (vectorConverter) EncodeRequestIR(req *ir.Request) (json.RawMessage, []ir.Loss, error) {
	return EncodeRequestJSON(req)
}

func (vectorConverter) EncodeResponseIR(resp *ir.Response) (json.RawMessage, []ir.Loss, error) {
	return EncodeResponseJSON(resp)
}

func TestInteractionsVectors(t *testing.T) {
	vectest.Run(t, vectorConverter{})
}
