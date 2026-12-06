package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/internal/vectest"
	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// geminiCompatTag is the vector tag that opts a from-ir or cross vector's
// target encoder into Gemini-compatible tool-signature output (N-CC-18).
const geminiCompatTag = "gemini-compat-encode"

// vectorConverter adapts the package-level conversion functions to the
// vectest.Converter surface: wire JSON is decoded into the face's wire types,
// IR results are marshaled through the canonical ir codec.
type vectorConverter struct {
	decoder        *StreamDecoder
	decoderFlushed bool
	encoder        *StreamEncoder
	encoderDone    bool
	// geminiCompat mirrors the current vector's "gemini-compat-encode" tag
	// (N-CC-18); the tag setter keeps it scoped to one vector.
	geminiCompat bool
}

func (vectorConverter) Face() string { return "chatcompletions" }

func (c *vectorConverter) SetVectorTags(tags []string) {
	c.geminiCompat = false
	for _, tag := range tags {
		if tag == geminiCompatTag {
			c.geminiCompat = true
		}
	}
}

func (c *vectorConverter) encodeOptions() []Option {
	if c.geminiCompat {
		return []Option{WithGeminiCompatOutput()}
	}
	return nil
}

func (c *vectorConverter) DecodeRequestWire(raw json.RawMessage) (*ir.Request, []ir.Loss, error) {
	return DecodeRequestJSON(raw)
}

func (c *vectorConverter) DecodeResponseWire(raw json.RawMessage) (*ir.Response, []ir.Loss, error) {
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

func (c *vectorConverter) EncodeResponseIR(resp *ir.Response) (json.RawMessage, []ir.Loss, error) {
	wire, losses, err := EncodeResponse(resp, c.encodeOptions()...)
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
	c.encoder = NewStreamEncoder(append([]Option{}, c.encodeOptions()...)...)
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
		c.encoder = NewStreamEncoder(append([]Option{}, c.encodeOptions()...)...)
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

func TestVectors(t *testing.T) {
	vectest.Run(t, &vectorConverter{})
	vectest.RunStream(t, newVectorStreamConverter())
}
