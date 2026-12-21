package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/internal/vectest"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// vectorConverter adapts the package-level conversion functions to the
// vectest.Converter surface.
type vectorConverter struct {
	decoder          *StreamDecoder
	decoderDone      bool
	decoderCitations []ir.WebCitation
	citations        bool
	encoder          *StreamEncoder
	encoderDone      bool
}

func (vectorConverter) Face() string { return "gemini" }

func (vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw)
}

func (vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
	return DecodeResponseJSON(raw)
}

func (vectorConverter) EncodeRequestIR(req *ir.Request) (json.RawMessage, []ir.Loss, error) {
	return EncodeRequestJSON(req)
}

// EncodeRequestIRStrictSchema binds the strict-schema entry point (spec/24).
func (vectorConverter) EncodeRequestIRStrictSchema(req *ir.Request, _ vectest.StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	raw, losses, err := EncodeRequestJSONStrictSchema(req)
	if err != nil {
		return nil, nil, false, err
	}
	if raw == nil {
		return nil, losses, true, nil
	}
	return json.RawMessage(raw), losses, false, nil
}

func (vectorConverter) EncodeResponseIR(resp *ir.Response) (json.RawMessage, []ir.Loss, error) {
	return EncodeResponseJSON(resp)
}

func newVectorStreamConverter() *vectorConverter {
	return &vectorConverter{decoder: NewStreamDecoder(), encoder: NewStreamEncoder()}
}

func (c *vectorConverter) newDecoder() *StreamDecoder {
	if c.citations {
		return NewStreamDecoder(WithCitations())
	}
	return NewStreamDecoder()
}

func (c *vectorConverter) SetVectorTags(tags []string) {
	c.citations = false
	for _, tag := range tags {
		if tag == "grounding-citations" {
			c.citations = true
		}
	}
}

func (c *vectorConverter) ResetStreamVector() {
	c.decoder = c.newDecoder()
	c.decoderDone = false
	c.decoderCitations = nil
	c.encoder = NewStreamEncoder()
	c.encoderDone = false
}

func (c *vectorConverter) DecodeNativeEvent(raw json.RawMessage) ([]ir.Event, error) {
	if c.decoder == nil || c.decoderDone {
		c.decoder = c.newDecoder()
		c.decoderDone = false
	}
	events, err := c.decoder.FeedJSON(raw)
	if err != nil {
		return nil, err
	}
	for _, ev := range events {
		if delta, ok := ev.(ir.MessageDelta); ok {
			c.decoderCitations = append(c.decoderCitations, delta.Citations...)
		}
		if _, done := ev.(ir.MessageDone); done {
			c.decoderDone = true
		}
	}
	return events, nil
}

func (c *vectorConverter) DecoderCitations() []ir.WebCitation {
	return c.decoderCitations
}

func (c *vectorConverter) FlushDecoder() ([]ir.Event, error) {
	if c.decoder == nil {
		c.decoder = c.newDecoder()
	}
	return c.decoder.Flush()
}

func (c *vectorConverter) DecoderLosses() []ir.Loss {
	if c.decoder == nil {
		return nil
	}
	return c.decoder.Losses()
}

func (c *vectorConverter) ApplyIREvent(ev ir.Event) ([]json.RawMessage, []ir.Loss, error) {
	if c.encoder == nil || c.encoderDone {
		c.encoder = NewStreamEncoder()
		c.encoderDone = false
	}
	chunks, losses, err := c.encoder.Apply(ev)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := ev.(ir.MessageDone); ok {
		c.encoderDone = true
	}
	out := make([]json.RawMessage, 0, len(chunks))
	for _, chunk := range chunks {
		raw, err := json.Marshal(chunk)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, raw)
	}
	return out, losses, nil
}

func TestGeminiVectors(t *testing.T) {
	vectest.Run(t, vectorConverter{})
	vectest.RunStream(t, newVectorStreamConverter())
}
