package interactions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/internal/vectest"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type vectorConverter struct {
	decoder     *StreamDecoder
	decoderDone bool
	encoder     *StreamEncoder
	encoderDone bool
	inputAudio  bool
}

func (vectorConverter) Face() string { return "interactions" }

// SetVectorTags enables spec/19 N-AUD-5 request audio for the
// "input-audio" tag.
func (c *vectorConverter) SetVectorTags(tags []string) {
	c.inputAudio = false
	for _, tag := range tags {
		if tag == "input-audio" {
			c.inputAudio = true
		}
	}
}

func (c vectorConverter) requestOptions() []Option {
	if c.inputAudio {
		return []Option{WithInputAudio()}
	}
	return nil
}

func (c vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw, c.requestOptions()...)
}

func (vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
	return DecodeResponseJSON(raw)
}

func (c vectorConverter) EncodeRequestIR(req *ir.Request) (json.RawMessage, []ir.Loss, error) {
	return EncodeRequestJSON(req, c.requestOptions()...)
}

func (vectorConverter) EncodeResponseIR(resp *ir.Response) (json.RawMessage, []ir.Loss, error) {
	return EncodeResponseJSON(resp)
}

func (c *vectorConverter) ResetStreamVector() {
	c.decoder = NewStreamDecoder()
	c.decoderDone = false
	c.encoder = NewStreamEncoder()
	c.encoderDone = false
}

func (c *vectorConverter) DecodeNativeEvent(raw json.RawMessage) ([]ir.Event, error) {
	if c.decoder == nil || c.decoderDone {
		c.ResetStreamVector()
	}
	events, err := c.decoder.FeedJSON(raw)
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		if _, done := event.(ir.MessageDone); done {
			c.decoderDone = true
		}
	}
	return events, nil
}

func (c *vectorConverter) FlushDecoder() ([]ir.Event, error) {
	if c.decoder == nil {
		c.decoder = NewStreamDecoder()
	}
	return c.decoder.Flush()
}

func (c *vectorConverter) DecoderLosses() []ir.Loss {
	if c.decoder == nil {
		return nil
	}
	return c.decoder.Losses()
}

func (c *vectorConverter) ApplyIREvent(event ir.Event) ([]json.RawMessage, []ir.Loss, error) {
	if c.encoder == nil || c.encoderDone {
		c.ResetStreamVector()
	}
	raws, losses, err := c.encoder.Apply(event)
	if _, done := event.(ir.MessageDone); done {
		c.encoderDone = true
	}
	return raws, losses, err
}

func TestInteractionsVectors(t *testing.T) {
	conv := &vectorConverter{}
	vectest.Run(t, conv)
	vectest.RunStream(t, conv)
}
