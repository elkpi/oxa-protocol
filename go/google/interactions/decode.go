// Package interactions converts the Gemini Interactions API to and from the IR.
package interactions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

const audioUnsupportedDetail = "audio input has no representation on the target face"

type decoder struct {
	losses     []ir.Loss
	inputAudio bool
}

func (d *decoder) loss(path, field string, reason ir.LossReason, detail string) {
	d.losses = append(d.losses, ir.Loss{Path: path, Field: field, Reason: reason, Detail: detail})
}

// DecodeRequestJSON converts an Interactions request into an IR request.
func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error) {
	if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
		return nil, nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, nil, fmt.Errorf("interactions: request: %w", err)
	}
	o := newOptions(opts...)
	d := &decoder{inputAudio: o.inputAudio}
	model, ok, err := jsonString(obj["model"])
	if err != nil || !ok || model == "" {
		return nil, nil, fmt.Errorf("interactions: request model is required")
	}
	req := &ir.Request{Model: o.models.Map(model)}
	if rawSys, ok := obj["system_instruction"]; ok {
		sys, present, err := jsonString(rawSys)
		if err != nil || !present {
			return nil, nil, fmt.Errorf("interactions: system_instruction must be a string")
		}
		req.System = []ir.SystemBlock{{Text: sys}}
	}
	input, ok := obj["input"]
	if !ok {
		return nil, nil, fmt.Errorf("interactions: input is required")
	}
	msgs, groups, err := d.input(input)
	if err != nil {
		return nil, d.losses, err
	}
	// INV-2: the projection must start with a user message. Interactions has no
	// web-search history exception, so an assistant-first projection is invalid.
	if len(msgs) == 0 || msgs[0].Role != ir.RoleUser {
		return nil, d.losses, fmt.Errorf("interactions: input must begin with a user message (INV-2)")
	}
	if err := validatePairs(msgs); err != nil {
		return nil, d.losses, err
	}
	req.Messages = msgs
	req.ToolChangeGroups = groups
	if rawTools, ok := obj["tools"]; ok {
		if !isJSONArray(rawTools) {
			return nil, nil, fmt.Errorf("interactions: tools must be an array")
		}
		tools, err := d.tools(rawTools)
		if err != nil {
			return nil, d.losses, err
		}
		req.Tools = tools
	}
	if rawGen, ok := obj["generation_config"]; ok {
		params, choice, err := d.generation(rawGen)
		if err != nil {
			return nil, d.losses, err
		}
		req.Params = params
		req.ToolChoice = choice
	}
	if rawFmt, ok := obj["response_format"]; ok {
		format, err := d.format(rawFmt)
		if err != nil {
			return nil, d.losses, err
		}
		if format != nil {
			req.Params.ResponseFormat = format
		}
	}
	if rawPrev, ok := obj["previous_interaction_id"]; ok {
		id, _, err := jsonString(rawPrev)
		if err != nil || id == "" {
			return nil, nil, fmt.Errorf("interactions: previous_interaction_id must be a non-empty string")
		}
		encoded, err := json.Marshal(id)
		if err != nil {
			return nil, nil, err
		}
		req.Native = append(req.Native, ir.NativeAnnotation{
			Source: "google", Kind: "previous_interaction_id", Value: string(encoded),
			Omission: &ir.NativeOmission{Field: "previous_interaction_id", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions previous_interaction_id has no target equivalent"},
		})
		d.loss("previous_interaction_id", "previous_interaction_id", ir.LossUnsupportedSemantic, "Interactions previous_interaction_id does not include conversation history")
	}
	if _, ok := obj["store"]; ok {
		d.loss("store", "store", ir.LossUnmappedField, "Interactions store has no IR equivalent")
	}
	if _, ok := obj["response_mime_type"]; ok {
		d.loss("response_mime_type", "response_mime_type", ir.LossUnmappedField, "Interactions response_mime_type is deprecated and has no IR equivalent")
	}
	if _, ok := obj["response_modalities"]; ok {
		d.loss("response_modalities", "response_modalities", ir.LossUnmappedField, "Interactions response_modalities is deprecated and has no IR equivalent")
	}
	for _, key := range sortedKeys(obj) {
		switch key {
		case "model", "system_instruction", "input", "tools", "generation_config", "response_format", "previous_interaction_id", "store", "response_mime_type", "response_modalities":
		default:
			d.loss(key, key, ir.LossUnmappedField, "Interactions "+key+" has no IR equivalent")
		}
	}
	ir.OrderJSONLosses(raw, d.losses)
	return req, d.losses, nil
}

// DecodeResponseJSON converts an Interactions resource into an IR response.
func DecodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, []ir.Loss, error) {
	resp, _, losses, err := decodeResponseJSON(raw, opts...)
	return resp, losses, err
}

// DecodeResponseJSONWithTerminal is DecodeResponseJSON with the native
// terminal companion (spec/22 N-IX-13 extension). The companion comes from
// the same exact-name status the decoder validated.
func DecodeResponseJSONWithTerminal(raw []byte, opts ...Option) (*ir.Response, *ir.Terminal, []ir.Loss, error) {
	return decodeResponseJSON(raw, opts...)
}

func decodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, *ir.Terminal, []ir.Loss, error) {
	if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
		return nil, nil, nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, nil, nil, fmt.Errorf("interactions: response: %w", err)
	}
	d := &decoder{}
	o := newOptions(opts...)
	id, ok, err := jsonString(obj["id"])
	if err != nil || !ok || id == "" {
		return nil, nil, nil, fmt.Errorf("interactions: response id is required")
	}
	model, ok, err := jsonString(obj["model"])
	if err != nil || !ok || model == "" {
		return nil, nil, nil, fmt.Errorf("interactions: response model is required")
	}
	status, ok, err := jsonString(obj["status"])
	if err != nil || !ok || status == "" {
		return nil, nil, nil, fmt.Errorf("interactions: response status is required")
	}
	var steps []json.RawMessage
	if rawSteps, ok := obj["steps"]; ok {
		if err := json.Unmarshal(rawSteps, &steps); err != nil {
			return nil, nil, nil, fmt.Errorf("interactions: steps must be an array")
		}
	}
	var content []ir.Block
	calls := 0
	for i, step := range steps {
		blocks, n, err := d.responseStep(step, fmt.Sprintf("steps[%d]", i))
		if err != nil {
			return nil, nil, d.losses, err
		}
		content = append(content, blocks...)
		calls += n
	}
	stop, err := d.status(status, calls)
	if err != nil {
		return nil, nil, d.losses, err
	}
	usage, err := d.usage(obj["usage"])
	if err != nil {
		return nil, nil, d.losses, err
	}
	if err := ir.ValidateUsage(usage); err != nil {
		return nil, nil, d.losses, err
	}
	for _, key := range sortedKeys(obj) {
		switch key {
		case "id", "model", "status", "steps", "usage", "output_text", "output_image", "output_audio", "output_video":
		default:
			d.loss(key, key, ir.LossUnmappedField, "Interactions "+key+" has no IR equivalent")
		}
	}
	ir.OrderJSONLosses(raw, d.losses)
	return &ir.Response{ID: id, Model: o.models.Map(model), Content: content, StopReason: stop, Usage: usage}, decodeTerminalStatus(status), d.losses, nil
}

func (d *decoder) input(raw json.RawMessage) ([]ir.Message, []ir.ToolChangeGroup, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil, fmt.Errorf("interactions: input is required")
	}
	switch raw[0] {
	case '"':
		text, _, err := jsonString(raw)
		if err != nil {
			return nil, nil, err
		}
		return []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: text}}}}, nil, nil
	case '{':
		if stepLike(raw) {
			var msgs []ir.Message
			var groups []ir.ToolChangeGroup
			kind, obj, err := step(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("interactions: input: %w", err)
			}
			if kind == "system_input" {
				return nil, nil, fmt.Errorf("interactions: input cannot begin with a system_input step")
			}
			if _, err := d.requestStep(kind, obj, "input", &msgs, &groups, ""); err != nil {
				return nil, nil, err
			}
			if len(msgs) == 0 {
				return nil, nil, fmt.Errorf("interactions: input has no representable content")
			}
			return msgs, groups, nil
		}
		block, ok, err := d.content(raw, "input")
		if err != nil || !ok {
			if err != nil {
				return nil, nil, err
			}
			return nil, nil, fmt.Errorf("interactions: input has no representable content")
		}
		return []ir.Message{{Role: ir.RoleUser, Content: []ir.Block{block}}}, nil, nil
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
			return nil, nil, fmt.Errorf("interactions: input is empty")
		}
		if stepLike(items[0]) {
			var msgs []ir.Message
			var groups []ir.ToolChangeGroup
			prevKind := ""
			for i, item := range items {
				kind, obj, err := step(item)
				if err != nil {
					return nil, nil, fmt.Errorf("interactions: input[%d]: %w", i, err)
				}
				if i == 0 && kind == "system_input" {
					return nil, nil, fmt.Errorf("interactions: input[0] cannot be a system_input step")
				}
				projected, err := d.requestStep(kind, obj, fmt.Sprintf("input[%d]", i), &msgs, &groups, prevKind)
				if err != nil {
					return nil, nil, err
				}
				// Only a step that projected IR content advances the joining
				// history. Dropped (unknown/server) steps and steps whose content
				// was entirely dropped stay transparent to the same-side run.
				if projected {
					prevKind = kind
				}
			}
			if len(msgs) == 0 {
				return nil, nil, fmt.Errorf("interactions: input has no representable content")
			}
			return msgs, groups, nil
		}
		var blocks []ir.Block
		for i, item := range items {
			block, ok, err := d.content(item, fmt.Sprintf("input[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			if ok {
				blocks = append(blocks, block)
			}
		}
		if len(blocks) == 0 {
			return nil, nil, fmt.Errorf("interactions: input has no representable content")
		}
		return []ir.Message{{Role: ir.RoleUser, Content: blocks}}, nil, nil
	default:
		return nil, nil, fmt.Errorf("interactions: input has an unsupported JSON type")
	}
}

func (d *decoder) requestStep(kind string, obj map[string]json.RawMessage, path string, msgs *[]ir.Message, groups *[]ir.ToolChangeGroup, prevKind string) (bool, error) {
	joinAssistant := func(blocks ...ir.Block) {
		if n := len(*msgs); n > 0 && (*msgs)[n-1].Role == ir.RoleAssistant {
			(*msgs)[n-1].Content = append((*msgs)[n-1].Content, blocks...)
			return
		}
		*msgs = append(*msgs, ir.Message{Role: ir.RoleAssistant, Content: blocks})
	}
	joinUser := func(blocks ...ir.Block) {
		if n := len(*msgs); n > 0 && (*msgs)[n-1].Role == ir.RoleUser {
			(*msgs)[n-1].Content = append((*msgs)[n-1].Content, blocks...)
			return
		}
		*msgs = append(*msgs, ir.Message{Role: ir.RoleUser, Content: blocks})
	}
	switch kind {
	case "user_input", "model_output":
		blocks, err := d.contentList(obj["content"], path+".content", true, kind == "user_input")
		if err != nil || len(blocks) == 0 {
			return false, err
		}
		d.auditUnknown(obj, keySet("type", "content"), path)
		if kind == "model_output" {
			joinAssistant(blocks...)
			return true, nil
		}
		// A user_input step joins the open user message only inside a tool turn
		// (the previous step was a function_result). Two plain user messages stay
		// separate so the message boundary survives.
		if prevKind == "function_result" {
			joinUser(blocks...)
			return true, nil
		}
		*msgs = append(*msgs, ir.Message{Role: ir.RoleUser, Content: blocks})
		return true, nil
	case "thought":
		block, ok, err := d.thought(obj, path)
		if err != nil || !ok {
			return false, err
		}
		joinAssistant(block)
		return true, nil
	case "function_call":
		block, err := d.call(obj, path)
		if err != nil {
			return false, err
		}
		joinAssistant(block)
		return true, nil
	case "function_result":
		block, ok, err := d.result(obj, path)
		if err != nil || !ok {
			return false, err
		}
		joinUser(block)
		return true, nil
	case "system_input":
		group, err := d.systemInput(obj, path, len(*msgs))
		if err != nil {
			return false, err
		}
		*groups = append(*groups, group)
		return false, nil
	default:
		detail := "Interactions step has no supported IR representation"
		if serverStep(kind) {
			detail = "Interactions server tool step has no IR equivalent"
		}
		d.loss(path, "type", ir.LossUnsupportedSemantic, detail)
	}
	return false, nil
}

func (d *decoder) responseStep(raw json.RawMessage, path string) ([]ir.Block, int, error) {
	kind, obj, err := step(raw)
	if err != nil {
		return nil, 0, fmt.Errorf("interactions: %s: %w", path, err)
	}
	switch kind {
	case "user_input", "function_result":
		return nil, 0, fmt.Errorf("interactions: %s %s is not response content", path, kind)
	case "model_output":
		blocks, err := d.responseContents(obj["content"], path+".content")
		if err != nil {
			return nil, 0, err
		}
		d.auditUnknown(obj, keySet("type", "content"), path)
		return blocks, 0, nil
	case "thought":
		block, ok, err := d.thought(obj, path)
		if err != nil || !ok {
			return nil, 0, err
		}
		return []ir.Block{block}, 0, nil
	case "function_call":
		block, err := d.call(obj, path)
		if err != nil {
			return nil, 0, err
		}
		return []ir.Block{block}, 1, nil
	default:
		detail := "Interactions step has no supported IR representation"
		if serverStep(kind) {
			detail = "Interactions server tool step has no IR equivalent"
		}
		d.loss(path, "type", ir.LossUnsupportedSemantic, detail)
		return nil, 0, nil
	}
}

// responseContents decodes one step's content items on the response side.
func (d *decoder) responseContents(raw json.RawMessage, path string) ([]ir.Block, error) {
	return d.contentList(raw, path, false, false)
}

// contentList decodes an array of content items. The request side maps media
// into the IR; the response side drops media with a loss (see contentSide).
func (d *decoder) contentList(raw json.RawMessage, path string, request, user bool) ([]ir.Block, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("interactions: %s must be an array", path)
	}
	var blocks []ir.Block
	for i, item := range items {
		block, ok, err := d.contentSide(item, fmt.Sprintf("%s[%d]", path, i), request, user)
		if err != nil {
			return nil, err
		}
		if ok {
			blocks = append(blocks, block)
		}
	}
	return blocks, nil
}

func (d *decoder) content(raw json.RawMessage, path string) (ir.Block, bool, error) {
	return d.contentSide(raw, path, true, true)
}

func audioMIMEValue(value string) bool {
	return len(value) > len("audio/") && strings.EqualFold(value[:len("audio/")], "audio/")
}

// audioContent decodes one request-side user audio content item when the
// input-audio option is enabled (spec/19 N-AUD-5).
func (d *decoder) audioContent(fields map[string]json.RawMessage, path string) (ir.Block, bool, error) {
	_, hasData := fields["data"]
	_, hasURI := fields["uri"]
	if hasData && hasURI {
		return nil, false, fmt.Errorf("interactions: %s audio requires exactly one of data or uri", path)
	}
	if !hasData && !hasURI {
		return nil, false, fmt.Errorf("interactions: %s audio requires data or uri", path)
	}
	if hasData {
		data, present, err := jsonString(fields["data"])
		if err != nil || !present || data == "" {
			return nil, false, fmt.Errorf("interactions: %s audio data must be a non-empty string", path)
		}
		mimeRaw, ok := fields["mime_type"]
		if !ok {
			return nil, false, fmt.Errorf("interactions: %s audio mime_type is required", path)
		}
		mime, present, err := jsonString(mimeRaw)
		if err != nil || !present || !audioMIMEValue(mime) {
			return nil, false, fmt.Errorf("interactions: %s audio mime_type must be a non-empty audio/* string", path)
		}
		d.auditUnknown(fields, keySet("type", "data", "mime_type", "uri"), path)
		return ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: mime, Data: data}}, true, nil
	}
	uri, present, err := jsonString(fields["uri"])
	if err != nil || !present || uri == "" {
		return nil, false, fmt.Errorf("interactions: %s audio uri must be a non-empty string", path)
	}
	if mimeRaw, ok := fields["mime_type"]; ok {
		mime, present, err := jsonString(mimeRaw)
		if err != nil || !present || !audioMIMEValue(mime) {
			return nil, false, fmt.Errorf("interactions: %s audio mime_type must be a non-empty audio/* string", path)
		}
	}
	d.loss(path, "type", ir.LossUnsupportedSemantic, audioUnsupportedDetail)
	return nil, false, nil
}

// contentSide decodes one content item. Request side maps base64 images and
// PDFs into the IR; response side reports them as unsupported-semantic
// losses, because Interactions media is request-side only in this face.
func (d *decoder) contentSide(raw json.RawMessage, path string, request, user bool) (ir.Block, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false, fmt.Errorf("interactions: %s content type is required", path)
	}
	kind, present, err := jsonString(fields["type"])
	if err != nil || !present || kind == "" {
		return nil, false, fmt.Errorf("interactions: %s content type is required", path)
	}
	if !request {
		switch kind {
		case "image", "document", "audio", "video":
			d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions media is request-side only and has no response representation")
			return nil, false, nil
		}
	}
	if kind == "audio" && request && d.inputAudio {
		if !user {
			d.loss(path, "type", ir.LossUnsupportedSemantic, audioUnsupportedDetail)
			return nil, false, nil
		}
		return d.audioContent(fields, path)
	}
	switch kind {
	case "text":
		if _, present := fields["annotations"]; present {
			d.loss(path+".annotations", "annotations", ir.LossUnmappedField, "Interactions text annotations have no IR equivalent")
		}
		text, present, err := jsonString(fields["text"])
		if err != nil || !present {
			return nil, false, fmt.Errorf("interactions: %s text must be a string", path)
		}
		d.auditUnknown(fields, keySet("type", "text", "annotations"), path)
		return ir.TextBlock{Text: text}, true, nil
	case "image":
		// A uri member counts as present including an explicit null (the same
		// rule as text annotations, spec/22 N-IX-4).
		if _, has := fields["uri"]; has {
			d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions image URI has no supported IR representation")
			return nil, false, nil
		}
		data, _, err := jsonString(fields["data"])
		if err != nil {
			return nil, false, fmt.Errorf("interactions: %s data must be a string", path)
		}
		mime, _, err := jsonString(fields["mime_type"])
		if err != nil {
			return nil, false, fmt.Errorf("interactions: %s mime_type must be a string", path)
		}
		if data == "" || mime == "" {
			return nil, false, fmt.Errorf("interactions: %s image requires data and mime_type", path)
		}
		d.auditUnknown(fields, keySet("type", "data", "mime_type", "uri"), path)
		return ir.ImageBlock{MediaType: mime, Data: data}, true, nil
	case "document":
		if _, has := fields["uri"]; has {
			d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions document has no supported IR representation")
			return nil, false, nil
		}
		data, _, dataErr := jsonString(fields["data"])
		mime, _, mimeErr := jsonString(fields["mime_type"])
		if dataErr != nil || mimeErr != nil || mime != "application/pdf" || data == "" {
			d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions document has no supported IR representation")
			return nil, false, nil
		}
		d.auditUnknown(fields, keySet("type", "data", "mime_type", "uri"), path)
		return ir.DocumentBlock{MediaType: mime, Data: data}, true, nil
	case "audio", "video":
		d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions media has no supported IR representation")
		return nil, false, nil
	default:
		d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions content has no supported IR representation")
		return nil, false, nil
	}
}

func (d *decoder) thought(obj map[string]json.RawMessage, path string) (ir.Block, bool, error) {
	signature, signaturePresent, err := jsonString(obj["signature"])
	if err != nil || (!signaturePresent && len(bytes.TrimSpace(obj["signature"])) > 0) {
		return nil, false, fmt.Errorf("interactions: %s signature must be a string", path)
	}
	var summary []json.RawMessage
	if raw, ok := obj["summary"]; ok {
		if err := json.Unmarshal(raw, &summary); err != nil {
			return nil, false, fmt.Errorf("interactions: %s summary must be an array", path)
		}
	}
	var text string
	for i, item := range summary {
		var entry struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(item, &entry); err != nil {
			return nil, false, err
		}
		if entry.Type != "text" {
			d.loss(fmt.Sprintf("%s.summary[%d]", path, i), "type", ir.LossUnsupportedSemantic, "Interactions thought summary has no supported IR representation")
			continue
		}
		var entryFields map[string]json.RawMessage
		if err := json.Unmarshal(item, &entryFields); err == nil {
			d.auditUnknown(entryFields, keySet("type", "text"), fmt.Sprintf("%s.summary[%d]", path, i))
		}
		text += entry.Text
	}
	if text == "" && signature == "" {
		return nil, false, fmt.Errorf("interactions: %s thought requires summary text or a signature", path)
	}
	d.auditUnknown(obj, keySet("type", "summary", "signature"), path)
	return ir.ThinkingBlock{Thinking: text, Signature: signature}, true, nil
}

func (d *decoder) call(obj map[string]json.RawMessage, path string) (ir.ToolUseBlock, error) {
	id, _, err := jsonString(obj["id"])
	if err != nil {
		return ir.ToolUseBlock{}, fmt.Errorf("interactions: %s id must be a string", path)
	}
	name, _, err := jsonString(obj["name"])
	if err != nil {
		return ir.ToolUseBlock{}, fmt.Errorf("interactions: %s name must be a string", path)
	}
	if id == "" || name == "" {
		return ir.ToolUseBlock{}, fmt.Errorf("interactions: %s function_call requires id and name", path)
	}
	args := bytes.TrimSpace(obj["arguments"])
	if len(args) == 0 || args[0] != '{' || !json.Valid(args) {
		return ir.ToolUseBlock{}, fmt.Errorf("interactions: %s function_call arguments must be a JSON object", path)
	}
	token, err := json.Marshal(string(args))
	if err != nil {
		return ir.ToolUseBlock{}, err
	}
	d.auditUnknown(obj, keySet("type", "id", "name", "arguments"), path)
	return ir.ToolUseBlock{ID: id, Name: name, Input: token}, nil
}

func (d *decoder) result(obj map[string]json.RawMessage, path string) (ir.ToolResultBlock, bool, error) {
	id, _, err := jsonString(obj["call_id"])
	if err != nil {
		return ir.ToolResultBlock{}, false, fmt.Errorf("interactions: %s call_id must be a string", path)
	}
	if id == "" {
		return ir.ToolResultBlock{}, false, fmt.Errorf("interactions: %s function_result requires call_id", path)
	}
	isError := false
	if raw, ok := obj["is_error"]; ok {
		if isJSONNull(raw) || json.Unmarshal(raw, &isError) != nil {
			return ir.ToolResultBlock{}, false, fmt.Errorf("interactions: %s is_error must be a boolean", path)
		}
	}
	value := bytes.TrimSpace(obj["result"])
	if len(value) == 0 || value[0] != '"' {
		d.loss(path+".result", "result", ir.LossUnsupportedSemantic, "Interactions function result value has no supported IR representation")
		return ir.ToolResultBlock{}, false, nil
	}
	text, _, err := jsonString(value)
	if err != nil {
		return ir.ToolResultBlock{}, false, err
	}
	d.auditUnknown(obj, keySet("type", "call_id", "result", "is_error"), path)
	return ir.ToolResultBlock{ToolUseID: id, IsError: isError, Content: []ir.Block{ir.TextBlock{Text: text}}}, true, nil
}

func (d *decoder) tools(raw json.RawMessage) ([]ir.Tool, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("interactions: tools must be an array")
	}
	var tools []ir.Tool
	for i, item := range items {
		if !isJSONObject(item) {
			return nil, fmt.Errorf("interactions: tools[%d] must be an object", i)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			return nil, fmt.Errorf("interactions: tools[%d] must be an object", i)
		}
		kind, _, _ := jsonString(fields["type"])
		if kind != "function" {
			d.loss(fmt.Sprintf("tools[%d]", i), "type", ir.LossUnsupportedSemantic, "Interactions tool has no supported IR representation")
			continue
		}
		name, present, err := jsonString(fields["name"])
		if err != nil || !present || name == "" {
			return nil, fmt.Errorf("interactions: tools[%d] function requires a name", i)
		}
		params := bytes.TrimSpace(fields["parameters"])
		if len(params) == 0 || params[0] != '{' || !json.Valid(params) {
			return nil, fmt.Errorf("interactions: tools[%d] parameters must be an object", i)
		}
		got := ir.Tool{Name: name, Type: ir.ToolTypeFunction}
		got.InputSchema = append(json.RawMessage(nil), params...)
		if rawDescription, ok := fields["description"]; ok {
			description, present, err := jsonString(rawDescription)
			if err != nil {
				return nil, fmt.Errorf("interactions: tools[%d] description must be a string", i)
			}
			if present {
				got.Description = description
			}
		}
		d.auditUnknown(fields, keySet("type", "name", "description", "parameters"), fmt.Sprintf("tools[%d]", i))
		tools = append(tools, got)
	}
	return tools, nil
}

func (d *decoder) generation(raw json.RawMessage) (ir.Params, *ir.ToolChoice, error) {
	if !isJSONObject(raw) {
		return ir.Params{}, nil, fmt.Errorf("interactions: generation_config must be an object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ir.Params{}, nil, fmt.Errorf("interactions: generation_config must be an object")
	}
	var params ir.Params
	if raw, ok := obj["temperature"]; ok {
		var value float64
		if !isJSONNumber(raw) || json.Unmarshal(raw, &value) != nil {
			return ir.Params{}, nil, fmt.Errorf("interactions: temperature must be a number")
		}
		params.Temperature = &value
	}
	if raw, ok := obj["top_p"]; ok {
		var value float64
		if !isJSONNumber(raw) || json.Unmarshal(raw, &value) != nil {
			return ir.Params{}, nil, fmt.Errorf("interactions: top_p must be a number")
		}
		params.TopP = &value
	}
	if raw, ok := obj["max_output_tokens"]; ok {
		var value int64
		if !isJSONNumber(raw) || json.Unmarshal(raw, &value) != nil {
			return ir.Params{}, nil, fmt.Errorf("interactions: max_output_tokens must be an integer")
		}
		params.MaxTokens = &value
	}
	if raw, ok := obj["stop_sequences"]; ok {
		if !isJSONArray(raw) {
			return ir.Params{}, nil, fmt.Errorf("interactions: stop_sequences must be an array of strings")
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return ir.Params{}, nil, fmt.Errorf("interactions: stop_sequences must be an array of strings")
		}
		values := make([]string, len(items))
		for i, item := range items {
			value, present, err := jsonString(item)
			if err != nil || !present {
				return ir.Params{}, nil, fmt.Errorf("interactions: stop_sequences must be an array of strings")
			}
			values[i] = value
		}
		params.StopSequences = values
	}
	var choice *ir.ToolChoice
	if raw, ok := obj["tool_choice"]; ok {
		got, err := d.choice(raw)
		if err != nil {
			return ir.Params{}, nil, err
		}
		choice = got
	}
	for _, key := range sortedKeys(obj) {
		switch key {
		case "temperature", "top_p", "max_output_tokens", "stop_sequences", "tool_choice":
		default:
			d.loss("generation_config."+key, key, ir.LossUnmappedField, "Interactions "+key+" has no IR equivalent")
		}
	}
	return params, choice, nil
}

func (d *decoder) choice(raw json.RawMessage) (*ir.ToolChoice, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		mode, _, err := jsonString(raw)
		if err != nil {
			return nil, err
		}
		switch mode {
		case "auto", "any", "none":
			return &ir.ToolChoice{Mode: mode}, nil
		case "validated":
			d.loss("generation_config.tool_choice", "tool_choice", ir.LossDegraded, "validated tool choice degrades to auto")
			return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, nil
		default:
			return nil, fmt.Errorf("interactions: tool_choice %q is not supported", mode)
		}
	}
	if !isJSONObject(raw) {
		return nil, fmt.Errorf("interactions: tool_choice must be a string or an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("interactions: tool_choice must be a string or an object")
	}
	if _, ok := fields["allowed_tools"]; !ok {
		return nil, fmt.Errorf("interactions: tool_choice object requires allowed_tools")
	}
	d.auditUnknown(fields, keySet("allowed_tools"), "generation_config.tool_choice")
	d.loss("generation_config.tool_choice", "tool_choice", ir.LossDegraded, "allowed tools degrade to auto")
	return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, nil
}

func (d *decoder) format(raw json.RawMessage) (*ir.ResponseFormat, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		d.loss("response_format", "type", ir.LossUnsupportedSemantic, "Interactions response format has no supported IR representation")
		return nil, nil
	}
	if !isJSONObject(raw) {
		return nil, fmt.Errorf("interactions: response_format must be an object or an array")
	}
	var format struct {
		Type   string          `json:"type"`
		Mime   string          `json:"mime_type"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := json.Unmarshal(raw, &format); err != nil {
		return nil, fmt.Errorf("interactions: response_format must be an object or an array")
	}
	if format.Type != "text" {
		d.loss("response_format", "type", ir.LossUnsupportedSemantic, "Interactions response format has no supported IR representation")
		return nil, nil
	}
	switch format.Mime {
	case "application/json":
		if fields := map[string]json.RawMessage{}; json.Unmarshal(raw, &fields) == nil {
			d.auditUnknown(fields, keySet("type", "mime_type", "schema"), "response_format")
		}
		schema := bytes.TrimSpace(format.Schema)
		if len(schema) == 0 {
			return &ir.ResponseFormat{Type: ir.ResponseFormatJSONObject}, nil
		}
		if !isJSONObject(schema) {
			return nil, fmt.Errorf("interactions: response_format schema must be an object")
		}
		return &ir.ResponseFormat{Type: ir.ResponseFormatJSONSchema, Schema: append(json.RawMessage(nil), schema...)}, nil
	case "", "text/plain":
		if fields := map[string]json.RawMessage{}; json.Unmarshal(raw, &fields) == nil {
			d.auditUnknown(fields, keySet("type", "mime_type", "schema"), "response_format")
		}
		return &ir.ResponseFormat{Type: ir.ResponseFormatText}, nil
	default:
		d.loss("response_format.mime_type", "mime_type", ir.LossUnmappedValue, "Interactions response MIME type has no IR equivalent")
		return nil, nil
	}
}

// decodeTerminalStatus maps a recognized Interactions status to the
// non-document terminal companion (spec/22 N-IX-13 extension). Unknown
// statuses keep their existing loss and return nil.
func decodeTerminalStatus(status string) *ir.Terminal {
	switch status {
	case "completed":
		return &ir.Terminal{Category: ir.TerminalCompleted, Native: "completed"}
	case "requires_action":
		return &ir.Terminal{Category: ir.TerminalRequiresAction, Native: "requires_action"}
	case "failed":
		return &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
	case "cancelled":
		return &ir.Terminal{Category: ir.TerminalCancelled, Native: "cancelled"}
	case "budget_exceeded":
		return &ir.Terminal{Category: ir.TerminalBudgetExceeded, Native: "budget_exceeded"}
	case "incomplete":
		return &ir.Terminal{Category: ir.TerminalIncomplete, Native: "incomplete"}
	}
	return nil
}

func (d *decoder) status(status string, calls int) (ir.StopReason, error) {
	switch status {
	case "completed":
		if calls > 0 {
			return "", fmt.Errorf("interactions: completed response contains a function call")
		}
		return ir.StopEndTurn, nil
	case "requires_action":
		if calls == 0 {
			return "", fmt.Errorf("interactions: requires_action response has no function call")
		}
		return ir.StopToolUse, nil
	case "in_progress", "queued":
		return "", fmt.Errorf("interactions: status %s is not a completed response", status)
	default:
		d.loss("status", "status", ir.LossUnmappedValue, "unmapped interaction status "+status)
		return ir.StopOther, nil
	}
}

func (d *decoder) usage(raw json.RawMessage) (ir.Usage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ir.Usage{}, nil
	}
	if !isJSONObject(raw) {
		return ir.Usage{}, fmt.Errorf("interactions: usage must be an object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ir.Usage{}, fmt.Errorf("interactions: usage must be an object")
	}
	var usage ir.Usage
	if raw, ok := obj["total_input_tokens"]; ok {
		if !isJSONNumber(raw) || json.Unmarshal(raw, &usage.InputTokens) != nil {
			return ir.Usage{}, fmt.Errorf("interactions: usage total_input_tokens must be an integer")
		}
	}
	if raw, ok := obj["total_output_tokens"]; ok {
		if !isJSONNumber(raw) || json.Unmarshal(raw, &usage.OutputTokens) != nil {
			return ir.Usage{}, fmt.Errorf("interactions: usage total_output_tokens must be an integer")
		}
	}
	for _, key := range sortedKeys(obj) {
		switch key {
		case "total_input_tokens", "total_output_tokens":
		case "total_thought_tokens":
			d.loss("usage.total_thought_tokens", "total_thought_tokens", ir.LossUnmappedField, "Interactions total_thought_tokens has no confirmed IR equivalent")
		default:
			d.loss("usage."+key, key, ir.LossUnmappedField, "Interactions usage field "+key+" has no IR equivalent")
		}
	}
	if err := ir.ValidateUsage(usage); err != nil {
		return ir.Usage{}, fmt.Errorf("interactions: %w", err)
	}
	return usage, nil
}

func (d *decoder) systemInput(obj map[string]json.RawMessage, path string, messageIndex int) (ir.ToolChangeGroup, error) {
	group := ir.ToolChangeGroup{MessageIndex: messageIndex, ContentIndex: -1, Parts: []ir.ToolChangePart{}}
	if raw, ok := obj["content"]; ok {
		if !isJSONArray(raw) {
			return group, fmt.Errorf("interactions: %s content must be an array", path)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return group, fmt.Errorf("interactions: %s content must be an array", path)
		}
		for i, item := range items {
			itemPath := fmt.Sprintf("%s.content[%d]", path, i)
			// A system_input is not user content, so an audio item always takes
			// the N-IX-4 drop detail regardless of the input-audio option.
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(item, &fields); err != nil {
				return group, fmt.Errorf("interactions: %s content type is required", itemPath)
			}
			if kind, _, _ := jsonString(fields["type"]); kind == "audio" {
				d.loss(itemPath, "type", ir.LossUnsupportedSemantic, "Interactions media has no supported IR representation")
				continue
			}
			block, ok, err := d.contentSide(item, itemPath, true, false)
			if err != nil {
				return group, err
			}
			if !ok {
				continue
			}
			if text, ok := block.(ir.TextBlock); ok {
				group.Parts = append(group.Parts, ir.ToolChangePart{Type: ir.ToolChangePartTypeText, Text: text.Text})
				continue
			}
			d.loss(itemPath, "type", ir.LossUnsupportedSemantic, "Interactions system_input content has no supported IR representation")
		}
	}
	if raw, ok := obj["removed_tools"]; ok {
		if !isJSONArray(raw) {
			return group, fmt.Errorf("interactions: %s removed_tools must be an array", path)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return group, fmt.Errorf("interactions: %s removed_tools must be an array", path)
		}
		for i, item := range items {
			itemPath := fmt.Sprintf("%s.removed_tools[%d]", path, i)
			if !isJSONObject(item) {
				return group, fmt.Errorf("interactions: %s must be an object", itemPath)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(item, &fields); err != nil {
				return group, fmt.Errorf("interactions: %s must be an object", itemPath)
			}
			kind, present, err := jsonString(fields["type"])
			if err != nil || !present || kind != "function" {
				return group, fmt.Errorf("interactions: %s requires type function", itemPath)
			}
			name, present, err := jsonString(fields["name"])
			if err != nil || !present || name == "" {
				return group, fmt.Errorf("interactions: %s requires a non-empty name", itemPath)
			}
			d.auditUnknown(fields, keySet("type", "name"), itemPath)
			group.Parts = append(group.Parts, ir.ToolChangePart{
				Type: ir.ToolChangePartTypeToolChange,
				Change: &ir.ToolChange{
					Op:  ir.ToolChangeOpRemove,
					Ref: &ir.ToolChangeRef{Type: ir.ToolChangeRefTypeToolReference, Name: name},
				},
			})
		}
	}
	if raw, ok := obj["added_tools"]; ok {
		if !isJSONArray(raw) {
			return group, fmt.Errorf("interactions: %s added_tools must be an array", path)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return group, fmt.Errorf("interactions: %s added_tools must be an array", path)
		}
		for i, item := range items {
			itemPath := fmt.Sprintf("%s.added_tools[%d]", path, i)
			change, err := d.addedTool(item, itemPath)
			if err != nil {
				return group, err
			}
			if change != nil {
				group.Parts = append(group.Parts, ir.ToolChangePart{Type: ir.ToolChangePartTypeToolChange, Change: change})
			}
		}
	}
	d.auditUnknown(obj, keySet("type", "content", "added_tools", "removed_tools"), path)
	return group, nil
}

func (d *decoder) addedTool(raw json.RawMessage, path string) (*ir.ToolChange, error) {
	if !isJSONObject(raw) {
		return nil, fmt.Errorf("interactions: %s must be an object", path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("interactions: %s must be an object", path)
	}
	kind, _, _ := jsonString(fields["type"])
	if kind != "function" {
		d.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions tool has no supported IR representation")
		return nil, nil
	}
	name, present, err := jsonString(fields["name"])
	if err != nil || !present || name == "" {
		return nil, fmt.Errorf("interactions: %s function requires a name", path)
	}
	params := bytes.TrimSpace(fields["parameters"])
	if len(params) == 0 || params[0] != '{' || !json.Valid(params) {
		return nil, fmt.Errorf("interactions: %s parameters must be an object", path)
	}
	got := ir.Tool{Name: name, Type: ir.ToolTypeFunction}
	got.InputSchema = append(json.RawMessage(nil), params...)
	if rawDescription, ok := fields["description"]; ok {
		description, present, err := jsonString(rawDescription)
		if err != nil {
			return nil, fmt.Errorf("interactions: %s description must be a string", path)
		}
		if present {
			got.Description = description
		}
	}
	d.auditUnknown(fields, keySet("type", "name", "description", "parameters"), path)
	return &ir.ToolChange{Op: ir.ToolChangeOpAdd, Tool: &got}, nil
}

func validatePairs(msgs []ir.Message) error {
	for i := 0; i < len(msgs); i++ {
		var calls []string
		for _, block := range msgs[i].Content {
			if call, ok := block.(ir.ToolUseBlock); ok {
				calls = append(calls, call.ID)
			}
		}
		if len(calls) == 0 {
			for _, block := range msgs[i].Content {
				if _, ok := block.(ir.ToolResultBlock); ok {
					return fmt.Errorf("interactions: tool result does not answer the immediately preceding assistant message")
				}
			}
			continue
		}
		seen := map[string]bool{}
		for _, id := range calls {
			if id == "" || seen[id] {
				return fmt.Errorf("interactions: duplicate or empty function call id")
			}
			seen[id] = true
		}
		if i+1 >= len(msgs) || msgs[i+1].Role != ir.RoleUser {
			return fmt.Errorf("interactions: function call %s has no result", calls[0])
		}
		var results []string
		for _, block := range msgs[i+1].Content {
			if result, ok := block.(ir.ToolResultBlock); ok {
				results = append(results, result.ToolUseID)
			}
		}
		if len(results) != len(calls) {
			return fmt.Errorf("interactions: function results do not match the preceding calls")
		}
		for j := range calls {
			if results[j] != calls[j] {
				return fmt.Errorf("interactions: function result %s does not match call %s", results[j], calls[j])
			}
		}
		i++
	}
	return nil
}
func isStepKind(kind string) bool {
	switch kind {
	case "user_input", "model_output", "thought", "function_call", "function_result", "system_input":
		return true
	}
	return serverStep(kind)
}

// stepLike reports whether raw is an object whose `type` should be projected as
// a step rather than content. Known steps and any string type that is not a
// content kind project as steps, so an unknown step reports one loss and is
// dropped instead of rejecting the whole input as an unknown content type.
func stepLike(raw json.RawMessage) bool {
	if !isJSONObject(raw) {
		return false
	}
	kind, _, err := step(raw)
	if err != nil {
		return false
	}
	return isStepKind(kind) || !contentKind(kind)
}

func contentKind(kind string) bool {
	switch kind {
	case "text", "image", "document", "audio", "video":
		return true
	}
	return false
}

func serverStep(kind string) bool {
	switch kind {
	case "google_search_call", "google_search_result", "code_execution_call", "code_execution_result", "file_search_call", "file_search_result", "url_context_call", "url_context_result", "google_maps_call", "google_maps_result", "mcp_server_tool_call", "mcp_server_tool_result", "retrieval_call", "retrieval_result", "processing_call", "processing_result":
		return true
	default:
		return false
	}
}

func step(raw json.RawMessage) (string, map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &obj); err != nil {
		return "", nil, err
	}
	kind, ok, err := jsonString(obj["type"])
	if err != nil || !ok || kind == "" {
		return "", nil, fmt.Errorf("step type is required")
	}
	return kind, obj, nil
}

func jsonString(raw json.RawMessage) (string, bool, error) {
	if len(bytes.TrimSpace(raw)) == 0 || isJSONNull(raw) {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, err
	}
	return value, true, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func isJSONArray(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '['
}

func isJSONObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

func isJSONNumber(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	default:
		return false
	}
}

func sortedKeys(obj map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// auditUnknown reports one unmapped-field loss for each member of fields that is
// not in known, at the exact source path.
func (d *decoder) auditUnknown(fields map[string]json.RawMessage, known map[string]struct{}, path string) {
	for key := range fields {
		if _, ok := known[key]; ok {
			continue
		}
		p := key
		if path != "" {
			p = path + "." + key
		}
		d.loss(p, key, ir.LossUnmappedField, "Interactions "+key+" has no IR equivalent")
	}
}

func keySet(keys ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		set[key] = struct{}{}
	}
	return set
}

// DecodeResponseJSONWithSignatureBindings returns DecodeResponseJSON's result plus
// non-document bindings at final response block positions.
func DecodeResponseJSONWithSignatureBindings(raw []byte, opts ...Option) (*ir.Response, []ir.SignatureBinding, []ir.Loss, error) {
	resp, losses, err := DecodeResponseJSON(raw, opts...)
	if err != nil {
		return nil, nil, losses, err
	}
	return resp, ir.ResponseSignatureBindings(resp, ir.SignatureOriginInteractions), losses, nil
}
