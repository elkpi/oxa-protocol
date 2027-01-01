package chatcompletions

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeRequest converts an IR request to a Chat Completions wire request
// (IR -> face). System content renders as one leading system message; text
// content remains a string while image input renders as content parts.
func getSystemContent(system ir.SystemBlock) any {
	if pcb := ir.OpenAIBreakpointWire(system.Native); len(pcb) > 0 {
		return []ContentPart{{
			Type:                  ContentPartTypeText,
			Text:                  system.Text,
			PromptCacheBreakpoint: pcb,
		}}
	}
	return system.Text
}

func EncodeRequest(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil request")
	}
	if ir.HasRunningToolResults(req) {
		return nil, nil, fmt.Errorf("chatcompletions: async tool result %q has no equivalent on the target face (spec/12 N-AN-24)", ir.ToolResultStatusRunning)
	}
	if err := ir.ValidateToolChangeAvailability(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateToolStrict(req); err != nil {
		return nil, nil, err
	}
	var losses []ir.Loss
	for i := range req.CompactionItems {
		losses = append(losses, loss(fmt.Sprintf("compaction_items[%d]", i), "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail))
	}
	for i, group := range req.ToolChangeGroups {
		if len(group.Parts) == 0 {
			losses = append(losses, loss(fmt.Sprintf("tool_change_groups[%d]", i), "tools", ir.LossUnsupportedSemantic, "empty positional tool group cannot be represented on the target face"))
		}
		for j, part := range group.Parts {
			field, detail := "op", "positional tool availability change cannot be represented on the target face"
			if part.Type == ir.ToolChangePartTypeText {
				field, detail = "type", "positional system text has no equivalent on the target face"
			}
			losses = append(losses, loss(fmt.Sprintf("tool_change_groups[%d].parts[%d]", i, j), field, ir.LossUnsupportedSemantic, detail))
		}
	}
	o := newOptions(opts...)
	gate, err := o.signatures.RequestGate(req, ir.SignatureOriginGenerateContent, "chatcompletions")
	if err != nil {
		return nil, nil, err
	}
	out := &Request{Model: o.models.Map(req.Model)}
	if req.Params.Logprobs != nil {
		out.Logprobs = *req.Params.Logprobs
	} else if req.Params.TopLogprobs != nil {
		out.Logprobs = true
	}
	if req.Params.TopLogprobs != nil {
		v := *req.Params.TopLogprobs
		out.TopLogprobs = v
	}
	if len(req.Metadata) > 0 {
		for key := range req.Metadata {
			if key == "" {
				return nil, nil, fmt.Errorf("chatcompletions: metadata key cannot be empty")
			}
		}
		copied := make(map[string]string, len(req.Metadata))
		for key, value := range req.Metadata {
			copied[key] = value
		}
		out.Metadata = copied
	}
	if len(req.Tools) > 0 {
		out.Tools = make([]ToolWire, 0, len(req.Tools))
		for i, tool := range req.Tools {
			if tool.Type == ir.ToolTypeNative {
				losses = append(losses, ir.NativeToolLoss(tool, fmt.Sprintf("tools[%d]", i)))
				continue
			}
			if tool.Type == ir.ToolTypeCustom {
				out.Tools = append(out.Tools, ToolWire{
					Type: ir.ToolTypeCustom,
					Custom: &CustomToolWire{
						Name:        tool.Name,
						Description: tool.Description,
						Format:      tool.Format,
					},
				})
				continue
			}
			if tool.Type == ir.ToolTypeApplyPatch {
				losses = append(losses, loss(fmt.Sprintf("tools[%d]", i), "type", ir.LossUnsupportedSemantic, "apply_patch tool declarations are not implemented by this Chat Completions profile"))
				continue
			}
			out.Tools = append(out.Tools, ToolWire{
				Type: ToolTypeFunction,
				Function: FunctionWire{
					Name:        tool.Name,
					Description: tool.Description,
					Parameters:  tool.InputSchema,
					Strict:      tool.Strict,
				},
			})
		}
	}
	if req.ToolChoice != nil && req.ToolChoice.Mode == ir.ToolChoiceTool && ir.IsNativeToolChoice(req) {
		out.ToolChoice = nil
		losses = append(losses, ir.NativeToolChoiceLoss(req.ToolChoice))
	} else {
		choice, choiceLoss := encodeToolChoice(req.ToolChoice)
		out.ToolChoice = choice
		if choiceLoss != nil {
			losses = append(losses, *choiceLoss)
		}
	}
	if req.ToolChoice != nil && req.ToolChoice.Mode == ir.ToolChoiceAny && len(req.Tools) > 0 && len(out.Tools) == 0 {
		out.ToolChoice = nil
		losses = append(losses, loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic, "all tool declarations were dropped"))
	}
	if len(out.Tools) == 0 {
		out.Tools = nil
	}
	if req.ToolChoice != nil && req.ToolChoice.DisableParallel != nil {
		ptc := !*req.ToolChoice.DisableParallel
		out.ParallelToolCalls = &ptc
	}
	if len(req.System) > 0 {
		hasDeveloper := false
		for _, system := range req.System {
			if system.Role == ir.SystemRoleDeveloper {
				hasDeveloper = true
				break
			}
		}
		if !hasDeveloper {
			hasBreakpoint := false
			for _, system := range req.System {
				if ir.HasOpenAIBreakpoint(system.Native) {
					hasBreakpoint = true
					break
				}
			}
			if !hasBreakpoint {
				text := ""
				for _, system := range req.System {
					text += system.Text
				}
				out.Messages = append(out.Messages, Message{Role: RoleSystem, Content: text})
			} else {
				for _, system := range req.System {
					out.Messages = append(out.Messages, Message{Role: RoleSystem, Content: getSystemContent(system)})
				}
			}
		} else {
			for _, system := range req.System {
				role := RoleSystem
				if system.Role == ir.SystemRoleDeveloper {
					role = RoleDeveloper
				}
				out.Messages = append(out.Messages, Message{Role: role, Content: getSystemContent(system)})
			}
		}
	}
	for i, message := range req.Messages {
		switch message.Role {
		case ir.RoleAssistant:
			assistant, messageLosses, err := encodeAssistantMessage(message.Content, i, o.geminiCompatOutput, gate)
			if err != nil {
				return nil, nil, err
			}
			out.Messages = append(out.Messages, assistant)
			losses = append(losses, messageLosses...)
		case ir.RoleUser:
			var normal []ir.Block
			var normalIndexes []int
			var toolMessages []Message
			// N-CC-9: tool messages are hoisted ahead of the trailing user
			// content. When ordinary content precedes a tool result in the
			// source turn, that hoisting does not preserve the source order.
			lastResult, firstNormal := -1, -1
			for k, block := range message.Content {
				blockPath := fmt.Sprintf("messages[%d].content[%d]", i, k)
				if err := ir.ValidateBlockStandardFields(block, blockPath); err != nil {
					return nil, nil, fmt.Errorf("chatcompletions: %w", err)
				}
				if customResult, ok := block.(ir.CustomToolResultBlock); ok {
					var content any
					if customResult.Output.Text != nil {
						content = *customResult.Output.Text
					} else {
						parts := make([]ContentPart, 0, len(customResult.Output.Content))
						for pIdx, b := range customResult.Output.Content {
							partPath := fmt.Sprintf("messages[%d].content[%d].output[%d]", i, k, pIdx)
							switch pb := b.(type) {
							case ir.TextBlock:
								parts = append(parts, ContentPart{Type: ContentPartTypeText, Text: pb.Text})
								losses = append(losses, ir.PhaseOmissions(partPath+".phase", pb.Phase)...)
							case ir.ImageBlock:
								part, l := encodeImageBlock(pb, partPath)
								if l != nil {
									losses = append(losses, *l)
								}
								parts = append(parts, part)
							case ir.AudioBlock:
								losses = append(losses, loss(partPath, "type", ir.LossUnsupportedSemantic, "audio input has no representation on the target face"))
							}
						}
						content = parts
					}
					if customResult.Status == ir.ToolResultStatusFailed {
						losses = append(losses, loss(blockPath+".status", "status", ir.LossUnmappedField,
							"Chat Completions tool messages have no status field"))
					}
					toolMessages = append(toolMessages, Message{
						Role:       RoleTool,
						ToolCallID: customResult.ToolUseID,
						Content:    content,
					})
					lastResult = k
					continue
				}
				if _, patch := block.(ir.ApplyPatchToolResultBlock); patch {
					losses = append(losses, loss(fmt.Sprintf("messages[%d].content[%d]", i, k), "content", ir.LossUnsupportedSemantic, "apply_patch tool results are not implemented by this profile"))
					continue
				}
				if result, ok := block.(ir.ToolResultBlock); ok {
					toolMessage, resultLosses := encodeToolResult(result, blockPath)
					toolMessages = append(toolMessages, toolMessage)
					losses = append(losses, resultLosses...)
					lastResult = k
					continue
				}
				if firstNormal < 0 {
					firstNormal = k
				}
				normal = append(normal, block)
				normalIndexes = append(normalIndexes, k)
			}
			if firstNormal >= 0 && firstNormal < lastResult {
				losses = append(losses, loss(
					fmt.Sprintf("messages[%d]", i), "ordering", ir.LossDegraded,
					"N-CC-9: tool messages are hoisted ahead of the trailing user content; source order is not preserved",
				))
			}
			// Tool messages must follow the assistant invocation immediately. If
			// the IR user turn also carries normal content, render it after the
			// tool-result run as a separate user message.
			out.Messages = append(out.Messages, toolMessages...)
			if len(normal) > 0 || len(toolMessages) == 0 {
				content, contentLosses := encodeUserContent(normal, normalIndexes, fmt.Sprintf("messages[%d].content", i))
				out.Messages = append(out.Messages, Message{Role: RoleUser, Content: content})
				losses = append(losses, contentLosses...)
			}
		default:
			return nil, nil, fmt.Errorf("chatcompletions: messages[%d]: unknown role %q", i, message.Role)
		}
	}
	if len(req.Params.StopSequences) > 0 {
		out.Stop = req.Params.StopSequences
	}
	out.Temperature = req.Params.Temperature
	out.TopP = req.Params.TopP
	out.MaxTokens = req.Params.MaxTokens
	out.ReasoningEffort = req.Params.ReasoningEffort
	if req.Params.Verbosity != "" {
		v := req.Params.Verbosity
		out.Verbosity = &v
	}
	if rf := req.Params.ResponseFormat; rf != nil {
		if rf.Type == ir.ResponseFormatJSONSchema && rf.Name == "" {
			losses = append(losses, ir.Loss{Path: "params.response_format", Field: "name", Reason: ir.LossUnsupportedSemantic, Detail: "Chat Completions requires a non-empty schema name"})
		} else {
			out.ResponseFormat = encodeResponseFormat(rf)
		}
	}
	for _, ann := range req.Native {
		if ann.Source == ir.NativeSourceOpenAI {
			switch ann.Kind {
			case ir.NativeKindMaxCompletionTokens:
				if out.MaxTokens != nil {
					out.MaxCompletionTokens = out.MaxTokens
					out.MaxTokens = nil
				}
			case ir.NativeKindStore:
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed == "null" {
					out.rawStore = json.RawMessage("null")
				} else {
					var b bool
					if err := json.Unmarshal([]byte(ann.Value), &b); err == nil {
						out.Store = &b
					}
				}
			case ir.NativeKindStream:
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed == "null" {
					out.rawStream = json.RawMessage("null")
				} else {
					var b bool
					if err := json.Unmarshal([]byte(ann.Value), &b); err == nil {
						out.Stream = &b
					}
				}
			case ir.NativeKindStreamOptions:
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed == "null" {
					out.rawStreamOptions = json.RawMessage("null")
				} else {
					var opts StreamOptionsWire
					if err := json.Unmarshal([]byte(ann.Value), &opts); err == nil {
						out.StreamOptions = &opts
					}
				}
			case ir.NativeKindPromptCacheKey:
				var str *string
				if err := json.Unmarshal([]byte(ann.Value), &str); err == nil && str != nil {
					out.PromptCacheKey = str
				}
			case ir.NativeKindPromptCacheOptions:
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed == "null" {
					out.rawPromptCacheOptions = json.RawMessage("null")
				} else {
					out.rawPromptCacheOptions = json.RawMessage(ann.Value)
				}
			}
		}
	}
	if out.ParallelToolCalls == nil {
		for _, ann := range req.Native {
			if ann.Kind == ir.NativeKindDisableParallelToolUse && ann.Source == ir.NativeSourceAnthropic {
				var b bool
				if err := json.Unmarshal([]byte(ann.Value), &b); err == nil {
					ptc := !b
					out.ParallelToolCalls = &ptc
					break
				}
			}
		}
	}
	omissionLosses, err := ir.OmittedNativeRequestLosses(req, "chatcompletions")
	if err != nil {
		return nil, nil, err
	}
	for _, l := range omissionLosses {
		if l.Field == "disable_parallel_tool_use" && out.ParallelToolCalls != nil {
			continue
		}
		losses = append(losses, l)
	}
	return out, losses, nil
}

// EncodeRequestStrictSchema is EncodeRequest with strict schema handling
// (spec/24 N-SC-2): every schema is carried verbatim, rewritten by a
// documented equivalence, or the request is refused. A refusal returns no
// request and only its refusal losses; err is reserved for structural errors.
func EncodeRequestStrictSchema(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil request")
	}
	// N-SC-12: a structural error from the default encoder outranks a schema refusal.
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetJSONSchema, ir.StrictOptions{
		ResponseFormatNameRequired: true,
		SchemaFallbackName:         newOptions(opts...).schemaFallbackName,
		AnonymousNameLossDetail:    "Chat Completions requires a non-empty schema name",
		HostSchema:                 hostSchemaValue(opts),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: %w", err)
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return EncodeRequest(plan.Request, opts...)
}

func encodeResponseFormat(rf *ir.ResponseFormat) *ResponseFormatWire {
	if rf == nil {
		return nil
	}
	switch rf.Type {
	case ir.ResponseFormatText:
		return &ResponseFormatWire{Type: "text"}
	case ir.ResponseFormatJSONObject:
		return &ResponseFormatWire{Type: "json_object"}
	case ir.ResponseFormatJSONSchema:
		return &ResponseFormatWire{
			Type: "json_schema",
			JSONSchema: &JSONSchemaWire{
				Name:        rf.Name,
				Description: rf.Description,
				Schema:      rf.Schema,
				Strict:      rf.Strict,
			},
		}
	default:
		return &ResponseFormatWire{Type: rf.Type}
	}
}

// EncodeResponse converts an IR response to a Chat Completions wire response
// (IR -> face). Envelope fields absent from the IR are rendered with the
// documented defaults (object "chat.completion", created 0, single choice
// index 0, message role assistant) and record no loss. usage.total_tokens is
// derived and recomputed.
func EncodeResponse(resp *ir.Response, opts ...Option) (*Response, []ir.Loss, error) {
	return encodeResponse(resp, nil, opts...)
}

func encodeResponse(resp *ir.Response, citations []ir.WebCitation, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil response")
	}
	o := newOptions(opts...)
	message, losses, err := encodeAssistantMessage(resp.Content, -1, o.geminiCompatOutput, nil)
	if err != nil {
		return nil, nil, err
	}
	if len(citations) > 0 {
		message.Annotations = encodeWebCitationAnnotations(resp.Content, citations)
	}
	finish := ""
	switch resp.StopReason {
	case ir.StopEndTurn:
		finish = FinishReasonStop
	case ir.StopMaxTokens:
		finish = FinishReasonLength
	case ir.StopRefusal:
		finish = FinishReasonContentFilter
	case ir.StopToolUse:
		finish = FinishReasonToolCalls
		hasPatch, hasCall := false, false
		for _, b := range resp.Content {
			switch b.(type) {
			case ir.ApplyPatchToolUseBlock:
				hasPatch = true
			case ir.ToolUseBlock, ir.CustomToolUseBlock:
				hasCall = true
			}
		}
		if hasPatch && !hasCall {
			finish = FinishReasonStop
			losses = append(losses, loss("stop_reason", "stop_reason", ir.LossDegraded, "tool calls were dropped; tool_use normalized to end_turn"))
		}
	case ir.StopSequence:
		// Chat Completions reports only finish_reason "stop" without
		// identifying which stop sequence matched, so the sequence value is
		// lost (spec/01 s4.1 note).
		finish = FinishReasonStop
		losses = append(losses, loss(
			"", "stop_sequence", ir.LossUnmappedValue,
			"Chat Completions finish_reason \"stop\" does not identify the matched stop sequence",
		))
	default:
		return nil, nil, fmt.Errorf("chatcompletions: stop reason %q has no Chat Completions equivalent", resp.StopReason)
	}
	if err := ir.ValidateUsage(resp.Usage); err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: %w", err)
	}
	total, err := ir.DerivedUsageTotal(resp.Usage.InputTokens, resp.Usage.OutputTokens)
	if err != nil {
		return nil, nil, err
	}
	usage := &UsageWire{
		PromptTokens:     resp.Usage.InputTokens,
		CompletionTokens: resp.Usage.OutputTokens,
		TotalTokens:      total,
	}
	promptDetails, detailLosses := encodePromptTokensDetails(resp.Usage)
	usage.PromptTokensDetails = promptDetails
	losses = append(losses, detailLosses...)
	if resp.Usage.OutputTokensDetails != nil && resp.Usage.OutputTokensDetails.ReasoningTokens != nil {
		usage.CompletionTokensDetails = &CompletionTokensDetailsWire{
			ReasoningTokens: *resp.Usage.OutputTokensDetails.ReasoningTokens,
		}
	}
	if resp.Resumption != nil {
		losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
	}

	return &Response{
		ID:      resp.ID,
		Object:  ObjectChatCompletion,
		Created: 0,
		Model:   o.models.Map(resp.Model),
		Choices: []Choice{{
			Index:        0,
			Message:      message,
			FinishReason: finish,
		}},
		Usage: usage,
	}, losses, nil
}

// hostSchemaValue maps the caller option to the host profile of spec/24
// N-SC-18: the OpenAI faces check Table O.
func hostSchemaValue(opts []Option) string {
	if newOptions(opts...).hostSchemaValidation {
		return ir.SchemaHostOpenAIStrict
	}
	return ""
}
