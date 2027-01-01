package interactions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeRequestJSONStrictSchema is EncodeRequestJSON with strict schema
// handling (spec/24 N-SC-2): every schema is carried verbatim, rewritten by a
// documented equivalence, or the request is refused. A refusal returns no
// bytes and only its refusal losses; err is reserved for structural errors.
// Interactions needs no response format name.
func EncodeRequestJSONStrictSchema(req *ir.Request, opts ...Option) (json.RawMessage, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("interactions: request model is required")
	}
	if _, _, err := EncodeRequestJSON(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetJSONSchema, ir.StrictOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("interactions: %w", err)
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return EncodeRequestJSON(plan.Request, opts...)
}

// EncodeRequestJSON converts an IR request into an Interactions request.
func EncodeRequestJSON(req *ir.Request, opts ...Option) (json.RawMessage, []ir.Loss, error) {
	if req == nil || req.Model == "" {
		return nil, nil, fmt.Errorf("interactions: request model is required")
	}
	if ir.HasRunningToolResults(req) {
		return nil, nil, fmt.Errorf("interactions: async tool result %q has no equivalent on the target face (spec/12 N-AN-24)", ir.ToolResultStatusRunning)
	}
	if err := ir.ValidateToolChangeAvailability(req); err != nil {
		return nil, nil, err
	}
	o := newOptions(opts...)
	gate, err := o.signatures.RequestGate(req, ir.SignatureOriginInteractions, "interactions")
	if err != nil {
		return nil, nil, err
	}
	enc := &encoder{inputAudio: o.inputAudio}
	if len(req.Metadata) > 0 {
		enc.loss("metadata", "metadata", ir.LossUnmappedField, "Interactions has no metadata field")
	}
	for i := range req.CompactionItems {
		enc.loss(fmt.Sprintf("compaction_items[%d]", i), "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail)
	}
	out := map[string]any{"model": o.models.Map(req.Model)}
	if len(req.System) > 0 {
		parts := make([]string, len(req.System))
		for i, block := range req.System {
			if block.Role == ir.SystemRoleDeveloper {
				enc.loss(fmt.Sprintf("system[%d]", i), "role", ir.LossDegraded, "Interactions has no developer system tier")
			}
			parts[i] = block.Text
			enc.nativeAnnotationLosses(block.Native, fmt.Sprintf("system[%d].native", i))
		}
		out["system_instruction"] = strings.Join(parts, "\n\n")
	}
	steps, err := enc.requestSteps(req.Messages, req.ToolChangeGroups, gate)
	if err != nil {
		return nil, enc.losses, err
	}
	if len(steps) == 0 {
		return nil, enc.losses, fmt.Errorf("interactions: request has no encodable input")
	}
	if first, ok := steps[0].(map[string]any); !ok || first["type"] != "user_input" {
		return nil, enc.losses, fmt.Errorf("interactions: request must begin with a user message (INV-2)")
	}
	out["input"] = steps
	if len(req.Tools) > 0 {
		tools, err := enc.tools(req.Tools)
		if err != nil {
			return nil, enc.losses, err
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if gen := enc.generation(req); len(gen) > 0 {
		out["generation_config"] = gen
	}
	if req.Params.ResponseFormat != nil {
		if req.Params.ResponseFormat.Name != "" {
			enc.loss("params.response_format.name", "name", ir.LossUnmappedField, "Interactions response format has no name field")
		}
		if req.Params.ResponseFormat.Description != "" {
			enc.loss("params.response_format.description", "description", ir.LossUnmappedField, "Interactions response format has no description field")
		}
		if req.Params.ResponseFormat.Strict != nil {
			enc.loss("params.response_format.strict", "strict", ir.LossUnmappedField, "Interactions has no strict field")
		}
		format, err := responseFormat(req.Params.ResponseFormat)
		if err != nil {
			return nil, enc.losses, err
		}
		out["response_format"] = format
	}
	for i, ann := range req.Native {
		if ann.Source == "google" && ann.Kind == "previous_interaction_id" {
			var previous string
			if err := json.Unmarshal([]byte(ann.Value), &previous); err != nil || previous == "" {
				return nil, enc.losses, fmt.Errorf("interactions: previous_interaction_id annotation is invalid")
			}
			out["previous_interaction_id"] = previous
			continue
		}
		if req.ToolChoice != nil && req.ToolChoice.DisableParallel != nil && ann.Source == "anthropic" &&
			ann.Kind == "disable_parallel_tool_use" {
			continue
		}
		if ann.Omission != nil {
			enc.loss(fmt.Sprintf("native[%d]", i), ann.Omission.Field, ann.Omission.Reason, ann.Omission.Detail)
			continue
		}
		enc.loss(fmt.Sprintf("native[%d]", i), ann.Kind, ir.LossUnsupportedSemantic, "Interactions has no destination for native annotation "+ann.Kind)
	}
	raw, err := marshalWire(out)
	return raw, enc.losses, err
}

// EncodeResponseJSON converts an IR response into an Interactions resource.
func EncodeResponseJSON(resp *ir.Response, opts ...Option) (json.RawMessage, []ir.Loss, error) {
	return encodeResponseJSONWithStatus(resp, "", opts...)
}

// encodeResponseJSONWithStatus converts an IR response into an Interactions
// resource. When statusOverride is non-empty it replaces the status derived
// from resp.StopReason, so callers can write a non-default terminal token
// without re-serializing the already-encoded wire (INV-1).
func encodeResponseJSONWithStatus(resp *ir.Response, statusOverride string, opts ...Option) (json.RawMessage, []ir.Loss, error) {
	if resp == nil || resp.ID == "" || resp.Model == "" {
		return nil, nil, fmt.Errorf("interactions: response id and model are required")
	}
	if err := ir.ValidateUsage(resp.Usage); err != nil {
		return nil, nil, fmt.Errorf("interactions: %w", err)
	}
	o := newOptions(opts...)
	status, err := encodeStatus(resp.StopReason)
	if err != nil {
		return nil, nil, err
	}
	if statusOverride != "" {
		status = statusOverride
	}
	enc := &encoder{}
	steps, err := enc.responseSteps(resp.Content)
	if err != nil {
		return nil, enc.losses, err
	}
	calls := 0
	for _, step := range steps {
		if m, ok := step.(map[string]any); ok && m["type"] == "function_call" {
			calls++
		}
	}
	switch resp.StopReason {
	case ir.StopToolUse:
		if calls == 0 {
			return nil, enc.losses, fmt.Errorf("interactions: tool_use response has no retained function call")
		}
	case ir.StopEndTurn:
		if calls > 0 {
			return nil, enc.losses, fmt.Errorf("interactions: end_turn response contains a function call")
		}
	}
	enc.losses = append(enc.losses, usageLosses(resp.Usage)...)
	if resp.Resumption != nil {
		enc.loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail)
	}
	raw, err := marshalWire(map[string]any{
		"id": resp.ID, "model": o.models.Map(resp.Model), "status": status, "steps": steps,
		"usage": map[string]any{"total_input_tokens": resp.Usage.InputTokens, "total_output_tokens": resp.Usage.OutputTokens},
	})
	return raw, enc.losses, err
}

// usageLosses reports IR usage details the Interactions resource cannot carry.
// The non-streaming response encoder and the streaming encoder share it so the
// two paths report identical losses.
func usageLosses(usage ir.Usage) []ir.Loss {
	var losses []ir.Loss
	for _, l := range []struct {
		present             bool
		path, field, detail string
	}{
		{usage.OutputTokensDetails != nil && usage.OutputTokensDetails.ReasoningTokens != nil, "usage.reasoning_tokens", "reasoning_tokens", "Interactions reasoning token detail has no confirmed wire field"},
		{usage.CacheReadInputTokens != nil, "usage.cache_read_input_tokens", "cache_read_input_tokens", "Interactions has no cache read token field"},
		{usage.CacheCreationInputTokens != nil, "usage.cache_creation_input_tokens", "cache_creation_input_tokens", "Interactions has no cache creation token field"},
		{usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens != nil, "usage.cached_tokens", "cached_tokens", "Interactions has no cached token detail field"},
	} {
		if l.present {
			losses = append(losses, ir.Loss{Path: l.path, Field: l.field, Reason: ir.LossUnmappedField, Detail: l.detail})
		}
	}
	return append(losses, ir.CacheWriteUsageOmissions(usage)...)
}

// marshalWire preserves opaque JSON members while serializing the surrounding wire object.
func marshalWire(value any) ([]byte, error) {
	switch value := value.(type) {
	case json.RawMessage:
		if !json.Valid(value) {
			return nil, fmt.Errorf("interactions: invalid raw JSON")
		}
		return value, nil
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var out bytes.Buffer
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			keyJSON, err := json.Marshal(key)
			if err != nil {
				return nil, err
			}
			itemJSON, err := marshalWire(value[key])
			if err != nil {
				return nil, err
			}
			out.Write(keyJSON)
			out.WriteByte(':')
			out.Write(itemJSON)
		}
		out.WriteByte('}')
		return out.Bytes(), nil
	case []any:
		var out bytes.Buffer
		out.WriteByte('[')
		for i, item := range value {
			if i > 0 {
				out.WriteByte(',')
			}
			itemJSON, err := marshalWire(item)
			if err != nil {
				return nil, err
			}
			out.Write(itemJSON)
		}
		out.WriteByte(']')
		return out.Bytes(), nil
	default:
		return json.Marshal(value)
	}
}

type encoder struct {
	losses     []ir.Loss
	inputAudio bool
}

func (e *encoder) loss(path, field string, reason ir.LossReason, detail string) {
	e.losses = append(e.losses, ir.Loss{Path: path, Field: field, Reason: reason, Detail: detail})
}

func (e *encoder) citationLoss(path string) {
	e.loss(path, "citations", ir.LossUnsupportedSemantic, "Interactions has no text citation representation")
}

func (e *encoder) requestSteps(msgs []ir.Message, groups []ir.ToolChangeGroup, gate *ir.SignatureGate) ([]any, error) {
	groupSteps, err := e.toolChangeSteps(msgs, groups)
	if err != nil {
		return nil, err
	}
	var steps []any
	for i, msg := range msgs {
		if msg.Role == ir.RoleUser {
			if pending := groupSteps[i]; len(pending) > 0 {
				steps = append(steps, pending...)
			}
			var content []any
			for j, block := range msg.Content {
				path := fmt.Sprintf("messages[%d].content[%d]", i, j)
				if err := ir.ValidateBlockStandardFields(block, path); err != nil {
					return nil, fmt.Errorf("interactions: %w", err)
				}
				if result, ok := block.(ir.ToolResultBlock); ok {
					if len(content) > 0 {
						steps = append(steps, map[string]any{"type": "user_input", "content": content})
						content = nil
					}
					step, err := functionResult(result, path, e)
					if err != nil {
						return nil, fmt.Errorf("interactions: %s: %w", path, err)
					}
					steps = append(steps, step)
					continue
				}
				item, ok, err := e.item(block, path)
				if err != nil {
					return nil, err
				}
				if ok {
					content = append(content, item)
				}
			}
			if len(content) > 0 {
				steps = append(steps, map[string]any{"type": "user_input", "content": content})
			}
			continue
		}
		for j, block := range msg.Content {
			path := fmt.Sprintf("messages[%d].content[%d]", i, j)
			if err := ir.ValidateBlockStandardFields(block, path); err != nil {
				return nil, fmt.Errorf("interactions: %w", err)
			}
			switch block := block.(type) {
			case ir.TextBlock:
				e.nativeAnnotationLosses(block.Native, path+".native")
				if block.Signature != "" {
					e.loss(path, "signature", ir.LossUnmappedField, "Interactions model_output steps have no signature field")
				}
				e.losses = append(e.losses, ir.PhaseOmissions(path+".phase", block.Phase)...)
				if len(block.Citations) > 0 {
					e.citationLoss(path)
				}
				steps = append(steps, map[string]any{"type": "model_output", "content": []any{map[string]any{"type": "text", "text": block.Text}}})
			case ir.ThinkingBlock:
				sig, rejected := gate.Resolve(ir.RequestSignatureRef(i, j), block, path)
				if rejected != nil {
					e.losses = append(e.losses, *rejected)
					if block.Thinking == "" {
						continue
					}
				}
				block.Signature = sig
				e.nativeAnnotationLosses(block.Native, path+".native")
				e.losses = append(e.losses, ir.ThinkingKindOmissions(path+".kind", block.Kind)...)
				step, err := thoughtStep(block, path)
				if err != nil {
					return nil, err
				}
				steps = append(steps, step)
			case ir.ToolUseBlock:
				if block.ID == "" || block.Name == "" {
					return nil, fmt.Errorf("interactions: %s tool_use requires id and name", path)
				}
				args, err := objectText(block.Input)
				if err != nil {
					return nil, fmt.Errorf("interactions: %s: %w", path, err)
				}
				e.nativeAnnotationLosses(block.Native, path+".native")
				if block.Signature != "" {
					e.loss(path, "signature", ir.LossUnmappedField, "Interactions function_call steps have no signature field")
				}
				steps = append(steps, map[string]any{"type": "function_call", "id": block.ID, "name": block.Name, "arguments": json.RawMessage(args)})
			case ir.AudioBlock:
				if e.inputAudio {
					e.loss(path, "type", ir.LossUnsupportedSemantic, audioUnsupportedDetail)
				} else {
					e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this block")
				}
			case ir.CompactionBlock:
				e.loss(path, "type", ir.LossUnsupportedSemantic, "Anthropic compaction block cannot be represented on the target face")
			default:
				e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this block")
			}
		}
	}
	if pending := groupSteps[len(msgs)]; len(pending) > 0 {
		steps = append(steps, pending...)
	}
	return steps, nil
}

func (e *encoder) toolChangeSteps(msgs []ir.Message, groups []ir.ToolChangeGroup) (map[int][]any, error) {
	byIndex := make(map[int][]any)
	for i, group := range groups {
		valid := group.ContentIndex == -1 && group.MessageIndex > 0 && group.MessageIndex <= len(msgs) &&
			(group.MessageIndex == len(msgs) || msgs[group.MessageIndex].Role == ir.RoleUser)
		if len(group.Parts) == 0 {
			e.loss(fmt.Sprintf("tool_change_groups[%d]", i), "tools", ir.LossUnsupportedSemantic, "empty positional tool group cannot be represented on the target face")
			continue
		}
		if !valid {
			for j, part := range group.Parts {
				field, detail := "op", "positional tool availability change cannot be represented on the target face"
				if part.Type == ir.ToolChangePartTypeText {
					field, detail = "type", "positional system text has no equivalent on the target face"
				}
				e.loss(fmt.Sprintf("tool_change_groups[%d].parts[%d]", i, j), field, ir.LossUnsupportedSemantic, detail)
			}
			continue
		}
		var content, removedTools, addedTools []any
		for j, part := range group.Parts {
			partPath := fmt.Sprintf("tool_change_groups[%d].parts[%d]", i, j)
			switch part.Type {
			case ir.ToolChangePartTypeText:
				e.nativeAnnotationLosses(part.Native, partPath+".native")
				content = append(content, map[string]any{"type": "text", "text": part.Text})
			case ir.ToolChangePartTypeToolChange:
				if part.Change == nil {
					return nil, fmt.Errorf("interactions: %s is invalid", partPath)
				}
				change := part.Change
				switch change.Op {
				case ir.ToolChangeOpAdd:
					if change.Tool != nil && (change.Tool.Type == "" || change.Tool.Type == ir.ToolTypeFunction) {
						if change.Tool.Name == "" {
							return nil, fmt.Errorf("interactions: %s.change.tool requires a name", partPath)
						}
						schema := bytes.TrimSpace(change.Tool.InputSchema)
						if len(schema) == 0 || schema[0] != '{' || !json.Valid(schema) {
							return nil, fmt.Errorf("interactions: %s.change.tool parameters must be an object", partPath)
						}
						if change.Tool.Strict != nil {
							e.loss(partPath+".change.tool.strict", "strict", ir.LossUnmappedField, "Interactions has no strict field")
						}
						e.changeMemberLosses(change, partPath)
						tool := map[string]any{"type": "function", "name": change.Tool.Name, "parameters": json.RawMessage(schema)}
						if change.Tool.Description != "" {
							tool["description"] = change.Tool.Description
						}
						addedTools = append(addedTools, tool)
					} else {
						e.loss(partPath, "op", ir.LossUnsupportedSemantic, "positional tool availability change cannot be represented on the target face")
					}
				case ir.ToolChangeOpRemove:
					if change.Ref != nil && change.Ref.Type == ir.ToolChangeRefTypeToolReference {
						if change.Ref.Name == "" {
							return nil, fmt.Errorf("interactions: %s.change.ref requires a name", partPath)
						}
						e.changeMemberLosses(change, partPath)
						removedTools = append(removedTools, map[string]any{"type": "function", "name": change.Ref.Name})
					} else {
						e.loss(partPath, "op", ir.LossUnsupportedSemantic, "positional tool availability change cannot be represented on the target face")
					}
				default:
					return nil, fmt.Errorf("interactions: %s.change op is invalid", partPath)
				}
			default:
				return nil, fmt.Errorf("interactions: %s part type is invalid", partPath)
			}
		}
		if len(content) == 0 && len(removedTools) == 0 && len(addedTools) == 0 {
			continue
		}
		step := map[string]any{}
		for key, value := range group.Extra {
			step[key] = value
		}
		step["type"] = "system_input"
		if len(content) > 0 {
			step["content"] = content
		}
		if len(removedTools) > 0 {
			step["removed_tools"] = removedTools
		}
		if len(addedTools) > 0 {
			step["added_tools"] = addedTools
		}
		if group.ID != "" {
			step["id"] = group.ID
		}
		byIndex[group.MessageIndex] = append(byIndex[group.MessageIndex], step)
	}
	return byIndex, nil
}

// nativeAnnotationLosses reports annotations on a retained positional host.
func (e *encoder) nativeAnnotationLosses(native []ir.NativeAnnotation, basePath string) {
	for k, ann := range native {
		e.loss(fmt.Sprintf("%s[%d]", basePath, k), ann.Kind, ir.LossUnmappedField, "Interactions has no native annotation representation")
	}
}

// changeMemberLosses reports the native annotations and non-empty extension
// members a representable tool change carries (N-IX-23). An unrepresentable
// part is one unsupported-semantic unit and never reaches this helper.
func (e *encoder) changeMemberLosses(change *ir.ToolChange, partPath string) {
	if change.Tool != nil {
		e.nativeAnnotationLosses(change.Tool.Native, partPath+".change.tool.native")
	}
	if change.Ref != nil && len(change.Ref.Extra) > 0 {
		e.loss(partPath+".change.ref.extra", "extra", ir.LossUnmappedField, "source-native tool change extension cannot be represented on the target face")
	}
	e.nativeAnnotationLosses(change.Native, partPath+".change.native")
	for _, ext := range []struct {
		field  string
		fields map[string]json.RawMessage
	}{
		{"extra", change.Extra},
		{"tool_extra", change.ToolExtra},
		{"definition_extra", change.DefinitionExtra},
	} {
		if len(ext.fields) > 0 {
			e.loss(partPath+".change."+ext.field, ext.field, ir.LossUnmappedField, "source-native tool change extension cannot be represented on the target face")
		}
	}
}

func (e *encoder) responseSteps(blocks []ir.Block) ([]any, error) {
	var steps, content []any
	flush := func() {
		if len(content) > 0 {
			steps = append(steps, map[string]any{"type": "model_output", "content": content})
			content = nil
		}
	}
	for i, block := range blocks {
		path := fmt.Sprintf("content[%d]", i)
		if err := ir.ValidateBlockStandardFields(block, path); err != nil {
			return nil, fmt.Errorf("interactions: %w", err)
		}
		switch block := block.(type) {
		case ir.TextBlock:
			if block.Signature != "" {
				e.loss(path, "signature", ir.LossUnmappedField, "Interactions model_output steps have no signature field")
			}
			e.losses = append(e.losses, ir.PhaseOmissions(path+".phase", block.Phase)...)
			if len(block.Citations) > 0 {
				e.citationLoss(path)
			}
			if block.Logprobs != "" {
				e.loss(path, "logprobs", ir.LossUnmappedField, "Interactions has no logprobs field")
			}
			content = append(content, map[string]any{"type": "text", "text": block.Text})
		case ir.ThinkingBlock:
			e.losses = append(e.losses, ir.ThinkingKindOmissions(path+".kind", block.Kind)...)
			flush()
			step, err := thoughtStep(block, path)
			if err != nil {
				return nil, err
			}
			steps = append(steps, step)
		case ir.ToolUseBlock:
			flush()
			if block.ID == "" || block.Name == "" {
				return nil, fmt.Errorf("interactions: %s tool_use requires id and name", path)
			}
			args, err := objectText(block.Input)
			if err != nil {
				return nil, fmt.Errorf("interactions: %s: %w", path, err)
			}
			if block.Signature != "" {
				e.loss(path, "signature", ir.LossUnmappedField, "Interactions function_call steps have no signature field")
			}
			steps = append(steps, map[string]any{"type": "function_call", "id": block.ID, "name": block.Name, "arguments": json.RawMessage(args)})
		case ir.CompactionItemBlock:
			e.loss(path, "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail)
		default:
			e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this block")
		}
	}
	flush()
	return steps, nil
}

func (e *encoder) item(block ir.Block, path string) (any, bool, error) {
	switch block := block.(type) {
	case ir.TextBlock:
		e.nativeAnnotationLosses(block.Native, path+".native")
		if block.Signature != "" {
			e.loss(path, "signature", ir.LossUnmappedField, "Interactions text content has no signature field")
		}
		e.losses = append(e.losses, ir.PhaseOmissions(path+".phase", block.Phase)...)
		if len(block.Citations) > 0 {
			e.citationLoss(path)
		}
		return map[string]any{"type": "text", "text": block.Text}, true, nil
	case ir.ImageBlock:
		if block.URL != "" || block.Data == "" || block.MediaType == "" {
			e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions image has no supported representation")
			return nil, false, nil
		}
		e.nativeAnnotationLosses(block.Native, path+".native")
		return map[string]any{"type": "image", "mime_type": block.MediaType, "data": block.Data}, true, nil
	case ir.DocumentBlock:
		if block.URL != "" || block.FileID != "" || block.MediaType != "application/pdf" || block.Data == "" {
			e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions document has no supported representation")
			return nil, false, nil
		}
		e.nativeAnnotationLosses(block.Native, path+".native")
		return map[string]any{"type": "document", "mime_type": block.MediaType, "data": block.Data}, true, nil
	case ir.AudioBlock:
		if !e.inputAudio {
			e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this block")
			return nil, false, nil
		}
		if block.Source.Type != "inline" || block.Source.Data == "" || !audioMIMEValue(block.Source.MediaType) {
			e.loss(path, "type", ir.LossUnsupportedSemantic, audioUnsupportedDetail)
			return nil, false, nil
		}
		e.losses = append(e.losses, ir.AudioNativeOmissionLosses(block, path, "interactions")...)
		return map[string]any{"type": "audio", "mime_type": block.Source.MediaType, "data": block.Source.Data}, true, nil
	case ir.CompactionBlock:
		e.loss(path, "type", ir.LossUnsupportedSemantic, "Anthropic compaction block cannot be represented on the target face")
		return nil, false, nil
	default:
		e.loss(path, "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this block")
		return nil, false, nil
	}
}

func (e *encoder) tools(tools []ir.Tool) ([]any, error) {
	var out []any
	for i, tool := range tools {
		if tool.Type != "" && tool.Type != ir.ToolTypeFunction {
			e.loss(fmt.Sprintf("tools[%d]", i), "type", ir.LossUnsupportedSemantic, "Interactions has no representation for this tool")
			continue
		}
		if tool.Name == "" {
			return nil, fmt.Errorf("interactions: tools[%d] requires a name", i)
		}
		item := map[string]any{"type": "function", "name": tool.Name}
		if tool.Description != "" {
			item["description"] = tool.Description
		}
		if tool.Strict != nil {
			e.loss(fmt.Sprintf("tools[%d].strict", i), "strict", ir.LossUnmappedField, "Interactions has no strict field")
		}
		for k, ann := range tool.Native {
			if ann.Source != ir.NativeSourceGoogle {
				e.loss(fmt.Sprintf("tools[%d].native[%d]", i, k), ann.Kind, ir.LossUnmappedField, "Interactions has no native annotation representation")
			}
		}
		schema := bytes.TrimSpace(tool.InputSchema)
		if len(schema) == 0 || schema[0] != '{' || !json.Valid(schema) {
			return nil, fmt.Errorf("interactions: tools[%d] requires an object input_schema", i)
		}
		item["parameters"] = json.RawMessage(schema)
		out = append(out, item)
	}
	return out, nil
}

func (e *encoder) generation(req *ir.Request) map[string]any {
	gen := map[string]any{}
	if req.Params.Temperature != nil {
		gen["temperature"] = *req.Params.Temperature
	}
	if req.Params.TopP != nil {
		gen["top_p"] = *req.Params.TopP
	}
	if req.Params.MaxTokens != nil {
		gen["max_output_tokens"] = *req.Params.MaxTokens
	}
	if len(req.Params.StopSequences) > 0 {
		gen["stop_sequences"] = req.Params.StopSequences
	}
	if req.ToolChoice != nil {
		switch req.ToolChoice.Mode {
		case ir.ToolChoiceAuto, ir.ToolChoiceAny, ir.ToolChoiceNone:
			gen["tool_choice"] = req.ToolChoice.Mode
		default:
			e.loss("tool_choice", "tool_choice", ir.LossUnmappedField, "Interactions has no equivalent tool choice")
		}
		if req.ToolChoice.DisableParallel != nil {
			e.loss("tool_choice", "disable_parallel", ir.LossUnmappedField, "Interactions has no parallel tool control")
		}
	}
	for _, l := range []struct {
		present             bool
		path, field, detail string
	}{
		{req.Params.ReasoningEffort != "", "params.reasoning_effort", "reasoning_effort", "Interactions has no reasoning_effort field"},
		{req.Params.Verbosity != "", "params.verbosity", "verbosity", "Interactions has no verbosity field"},
		{req.Params.Logprobs != nil, "params.logprobs", "logprobs", "Interactions has no logprobs field"},
		{req.Params.TopLogprobs != nil, "params.top_logprobs", "top_logprobs", "Interactions has no top_logprobs field"},
	} {
		if l.present {
			e.loss(l.path, l.field, ir.LossUnmappedField, l.detail)
		}
	}
	return gen
}

func responseFormat(format *ir.ResponseFormat) (map[string]any, error) {
	switch format.Type {
	case ir.ResponseFormatJSONSchema:
		schema := bytes.TrimSpace(format.Schema)
		if len(schema) == 0 || schema[0] != '{' || !json.Valid(schema) {
			return nil, fmt.Errorf("interactions: json_schema response format requires an object schema")
		}
		return map[string]any{"type": "text", "mime_type": "application/json", "schema": json.RawMessage(schema)}, nil
	case ir.ResponseFormatJSONObject:
		return map[string]any{"type": "text", "mime_type": "application/json"}, nil
	case ir.ResponseFormatText, "":
		return map[string]any{"type": "text", "mime_type": "text/plain"}, nil
	default:
		return nil, fmt.Errorf("interactions: response format %q is not supported", format.Type)
	}
}

func functionResult(result ir.ToolResultBlock, path string, e *encoder) (map[string]any, error) {
	if result.ToolUseID == "" || len(result.Content) == 0 {
		return nil, fmt.Errorf("function result requires one content block")
	}
	var text strings.Builder
	kept := 0
	for k, ann := range result.Native {
		if ann.Source == ir.NativeSourceGoogle && ann.Kind == ir.NativeKindFunctionResponse {
			continue // This annotation is fully projected into the tool result.
		}
		e.loss(fmt.Sprintf("%s.native[%d]", path, k), ann.Kind, ir.LossUnmappedField, "Interactions has no native annotation representation")
	}
	for index, block := range result.Content {
		switch value := block.(type) {
		case ir.TextBlock:
			e.nativeAnnotationLosses(value.Native, fmt.Sprintf("%s.content[%d].native", path, index))
			if len(value.Citations) > 0 {
				e.citationLoss(fmt.Sprintf("%s.content[%d]", path, index))
			}
			e.losses = append(e.losses, ir.PhaseOmissions(fmt.Sprintf("%s.content[%d].phase", path, index), value.Phase)...)
			text.WriteString(value.Text)
			kept++
		case ir.AudioBlock:
			if !e.inputAudio {
				return nil, fmt.Errorf("function result content must be text")
			}
			e.loss(fmt.Sprintf("%s.content[%d]", path, index), "type", ir.LossUnsupportedSemantic, audioUnsupportedDetail)
		default:
			return nil, fmt.Errorf("function result content must be text")
		}
	}
	if kept == 0 {
		return nil, fmt.Errorf("function result requires one content block")
	}
	out := map[string]any{"type": "function_result", "call_id": result.ToolUseID, "result": text.String()}
	if result.IsError {
		out["is_error"] = true
	}
	return out, nil
}

func thoughtStep(block ir.ThinkingBlock, path string) (map[string]any, error) {
	if block.Thinking == "" && block.Signature == "" {
		return nil, fmt.Errorf("interactions: %s thought is empty", path)
	}
	step := map[string]any{"type": "thought"}
	if block.Thinking != "" {
		step["summary"] = []any{map[string]any{"type": "text", "text": block.Thinking}}
	}
	if block.Signature != "" {
		step["signature"] = block.Signature
	}
	return step, nil
}

func objectText(raw json.RawMessage) (string, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", fmt.Errorf("tool arguments are not a JSON string")
	}
	trimmed := bytes.TrimSpace([]byte(text))
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return "", fmt.Errorf("tool arguments must be a JSON object")
	}
	return string(trimmed), nil
}

func encodeStatus(stop ir.StopReason) (string, error) {
	switch stop {
	case ir.StopEndTurn:
		return "completed", nil
	case ir.StopToolUse:
		return "requires_action", nil
	default:
		return "", fmt.Errorf("interactions: stop reason %s cannot be encoded", stop)
	}
}
