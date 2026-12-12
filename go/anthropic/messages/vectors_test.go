package messages

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/internal/vectest"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// vectorConverter adapts the package-level conversion functions to the
// vectest.Converter surface: wire JSON is decoded into the face's wire types,
// IR results are marshaled through the canonical ir codec.
type vectorConverter struct {
	decoder        *StreamDecoder
	decoderFlushed bool
	encoder        *StreamEncoder
	encoderDone    bool
}

func (vectorConverter) Face() string { return "anthropic" }

func (vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw)
}

func (vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
	return DecodeResponseJSON(raw)
}

func (vectorConverter) EncodeRequestIR(req *ir.Request) (json.RawMessage, []ir.Loss, error) {
	wire, losses, err := EncodeRequest(req)
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(wire)
	if err != nil {
		return nil, nil, err
	}
	return out, losses, nil
}

func (vectorConverter) EncodeResponseIR(resp *ir.Response) (json.RawMessage, []ir.Loss, error) {
	wire, losses, err := EncodeResponse(resp)
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(wire)
	if err != nil {
		return nil, nil, err
	}
	return out, losses, nil
}

func newVectorStreamConverter() *vectorConverter {
	return &vectorConverter{
		decoder: NewStreamDecoder(),
		encoder: NewStreamEncoder(),
	}
}

func (c *vectorConverter) ResetStreamVector() {
	c.decoder = NewStreamDecoder()
	c.decoderFlushed = false
	c.encoder = NewStreamEncoder()
	c.encoderDone = false
}

func (c *vectorConverter) DecodeNativeEvent(raw json.RawMessage) ([]ir.Event, error) {
	if c.decoder == nil || c.decoderFlushed {
		c.decoder = NewStreamDecoder()
		c.decoderFlushed = false
	}
	return c.decoder.FeedJSON(raw)
}

func (c *vectorConverter) FlushDecoder() ([]ir.Event, error) {
	events, err := c.decoder.Flush()
	if err == nil {
		c.decoderFlushed = true
	}
	return events, err
}

func (c *vectorConverter) DecoderLosses() []ir.Loss {
	return c.decoder.Losses()
}

func (c *vectorConverter) ApplyIREvent(ev ir.Event) ([]json.RawMessage, []ir.Loss, error) {
	if c.encoder == nil || c.encoderDone {
		c.encoder = NewStreamEncoder()
		c.encoderDone = false
	}
	events, losses, err := c.encoder.Apply(ev)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := ev.(ir.MessageDone); ok {
		c.encoderDone = true
	}
	out := make([]json.RawMessage, 0, len(events))
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, raw)
	}
	return out, losses, nil
}

func TestVectors(t *testing.T) {
	vectest.Run(t, vectorConverter{})
	vectest.RunStream(t, newVectorStreamConverter())
}
