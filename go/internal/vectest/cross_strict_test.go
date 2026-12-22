package vectest

import (
	"encoding/json"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	gemini "github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	interactions "github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

// The cross adapters implement StrictRequestEncoder with the face's
// strict-schema entry point (spec/24). The Jev face has none: a strict vector
// cannot target it.

// strictEncode adapts a JSON entry point: no bytes and no error is a refusal.
func strictEncode(raw []byte, losses []ir.Loss, err error) (json.RawMessage, []ir.Loss, bool, error) {
	if err != nil {
		return nil, nil, false, err
	}
	if raw == nil {
		return nil, losses, true, nil
	}
	return json.RawMessage(raw), losses, false, nil
}

func (c *crossChatCompletions) EncodeRequestIRStrictSchema(req *ir.Request, opts StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	options := []chatcompletions.Option{}
	if opts.SchemaFallbackName != "" {
		options = append(options, chatcompletions.WithSchemaFallbackName(opts.SchemaFallbackName))
	}
	if opts.HostSchemaValidation {
		options = append(options, chatcompletions.WithHostSchemaValidation())
	}
	if c.geminiCompat {
		options = append(options, chatcompletions.WithGeminiCompatOutput())
	}
	out, losses, err := chatcompletions.EncodeRequestStrictSchema(req, options...)
	if err != nil {
		return nil, nil, false, err
	}
	if out == nil {
		return nil, losses, true, nil
	}
	raw, err := json.Marshal(out)
	return raw, losses, false, err
}

func (c *crossResponses) EncodeRequestIRStrictSchema(req *ir.Request, opts StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	options := c.encodeOptions()
	if opts.SchemaFallbackName != "" {
		options = append(options, responses.WithSchemaFallbackName(opts.SchemaFallbackName))
	}
	if opts.HostSchemaValidation {
		options = append(options, responses.WithHostSchemaValidation())
	}
	out, losses, err := responses.EncodeRequestStrictSchema(req, options...)
	if err != nil {
		return nil, nil, false, err
	}
	if out == nil {
		return nil, losses, true, nil
	}
	raw, err := json.Marshal(out)
	return raw, losses, false, err
}

func (crossAnthropic) EncodeRequestIRStrictSchema(req *ir.Request, opts StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	var options []messages.Option
	if opts.HostSchemaValidation {
		options = append(options, messages.WithHostSchemaValidation())
	}
	return strictEncode(messages.EncodeRequestJSONStrictSchema(req, options...))
}

func (crossGemini) EncodeRequestIRStrictSchema(req *ir.Request, _ StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	return strictEncode(gemini.EncodeRequestJSONStrictSchema(req))
}

func (c *crossInteractions) EncodeRequestIRStrictSchema(req *ir.Request, _ StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	return strictEncode(interactions.EncodeRequestJSONStrictSchema(req, c.requestOptions()...))
}
