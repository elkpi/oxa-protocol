package responses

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
	officialAudioOutput bool
}

// vectorStreamConverter adapts the incremental stream converters.
type vectorStreamConverter struct {
	decoder        *StreamDecoder
	decoderFlushed bool
	encoder        *StreamEncoder
	encoderDone    bool
}

func (vectorConverter) Face() string { return "responses" }

// SetVectorTags turns on the per-vector encode options a vector's tags
// imply (spec/19 N-AUD-2 "official-audio-encode").
func (c *vectorConverter) SetVectorTags(tags []string) {
	c.officialAudioOutput = false
	for _, tag := range tags {
		if tag == "official-audio-encode" {
			c.officialAudioOutput = true
		}
	}
}

func (c *vectorConverter) encodeOptions() []Option {
	if c.officialAudioOutput {
		return []Option{WithOfficialAudioOutput()}
	}
	return nil
}

func (vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw)
}

func (vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
	return DecodeResponseJSON(raw)
}

func (c *vectorConverter) EncodeRequestIR(req *ir.Request) (json.RawMessage, []ir.Loss, error) {
	wire, losses, err := EncodeRequest(req, c.encodeOptions()...)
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

func newVectorStreamConverter() *vectorStreamConverter {
	return &vectorStreamConverter{
		decoder: NewStreamDecoder(),
		encoder: NewStreamEncoder(),
	}
}

func (vectorStreamConverter) Face() string { return "responses" }

func (c *vectorStreamConverter) ResetStreamVector() {
	c.decoder = NewStreamDecoder()
	c.decoderFlushed = false
	c.encoder = NewStreamEncoder()
	c.encoderDone = false
}

func (c *vectorStreamConverter) DecodeNativeEvent(raw json.RawMessage) ([]ir.Event, error) {
	if c.decoder == nil || c.decoderFlushed {
		c.decoder = NewStreamDecoder()
		c.decoderFlushed = false
	}
	return c.decoder.FeedJSON(raw)
}

func (c *vectorStreamConverter) FlushDecoder() ([]ir.Event, error) {
	events, err := c.decoder.Flush()
	if err == nil {
		c.decoderFlushed = true
	}
	return events, err
}

func (c *vectorStreamConverter) DecoderLosses() []ir.Loss {
	return c.decoder.Losses()
}

func (c *vectorStreamConverter) ApplyIREvent(ev ir.Event) ([]json.RawMessage, []ir.Loss, error) {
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
	vectest.Run(t, &vectorConverter{})
	vectest.RunStream(t, newVectorStreamConverter())
}
