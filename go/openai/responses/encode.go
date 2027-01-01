package responses

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// derivedTotalTokens recomputes usage.total_tokens and rejects a value outside
// the signed 64-bit range (spec/11 §5).
func derivedTotalTokens(input, output int64) (int64, error) {
	if input > math.MaxInt64-output {
		return 0, fmt.Errorf("responses: derived total_tokens exceeds int64")
	}
	return input + output, nil
}

// EncodeRequest converts an IR request to a Responses wire request (IR ->
// face). System content renders as the instructions string; a conversation
// of exactly one user text message and no system content renders as the
// input string shorthand (N-R-2).
func EncodeRequest(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("responses: nil request")
	}
	if ir.HasRunningToolResults(req) {
		return nil, nil, fmt.Errorf("responses: async tool result %q has no equivalent on the target face (spec/12 N-AN-24)", ir.ToolResultStatusRunning)
	}
	if err := ir.ValidateToolChangeAvailability(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateToolStrict(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateCustomConversation(req); err != nil {
		return nil, nil, err
	}
	var losses []ir.Loss
	o := newOptions(opts...)
	out := &Request{Model: o.models.Map(req.Model)}
	if len(req.Metadata) > 0 {
		for key := range req.Metadata {
			if key == "" {
				return nil, nil, fmt.Errorf("responses: metadata key cannot be empty")
			}
		}
		md := make(map[string]string, len(req.Metadata))
		for key, value := range req.Metadata {
			md[key] = value
		}
		out.Metadata = md
	}
	var leadingSystemItems []InputItem
	if len(req.System) > 0 {
		instructions, items := encodeSystemInstructions(req.System)
		out.Instructions = instructions
		leadingSystemItems = items
	}
	if len(req.Tools) > 0 {
		groupedTools, toolLosses, err := encodeGroupedTools(req.Tools)
		if err != nil {
			return nil, nil, err
		}
		out.Tools = groupedTools
		losses = append(losses, toolLosses...)
	}
	if req.ToolChoice != nil && req.ToolChoice.Mode == ir.ToolChoiceTool && ir.IsNativeToolChoice(req) {
		nativeFoundAndRepresented := false
		for _, tool := range req.Tools {
			if tool.Type == ir.ToolTypeNative && tool.Name == req.ToolChoice.Name && tool.Source == ir.NativeSourceOpenAI {
				nativeFoundAndRepresented = true
				break
			}
		}
		if !nativeFoundAndRepresented {
			out.ToolChoice = nil
			losses = append(losses, ir.NativeToolChoiceLoss(req.ToolChoice))
		} else {
			choice, choiceLoss := encodeToolChoice(req.ToolChoice)
			out.ToolChoice = choice
			if choiceLoss != nil {
				losses = append(losses, *choiceLoss)
			}
		}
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

	if err := validateCompactionItemPlacement(req.CompactionItems, len(req.Messages)); err != nil {
		return nil, nil, err
	}
	items := append([]InputItem{}, leadingSystemItems...)
	if err := appendCompactionItems(&items, req.CompactionItems, -1); err != nil {
		return nil, nil, err
	}
	for i, message := range req.Messages {
		groupLosses, err := appendAdditionalGroups(&items, req, i, -1)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, groupLosses...)
		if hasInternalAdditionalGroups(req, i) {
			start := 0
			for end := 0; end <= len(message.Content); end++ {
				if !hasAdditionalGroupAt(req, i, end) {
					continue
				}
				if end > start {
					part := ir.Message{Role: message.Role, Content: message.Content[start:end]}
					partLosses, err := encodeAdditionalSegment(&items, part, fmt.Sprintf("messages[%d]", i), o)
					if err != nil {
						return nil, nil, err
					}
					losses = append(losses, partLosses...)
				}
				groupLosses, err := appendAdditionalGroups(&items, req, i, end)
				if err != nil {
					return nil, nil, err
				}
				losses = append(losses, groupLosses...)
				start = end
			}
			if start < len(message.Content) {
				part := ir.Message{Role: message.Role, Content: message.Content[start:]}
				partLosses, err := encodeAdditionalSegment(&items, part, fmt.Sprintf("messages[%d]", i), o)
				if err != nil {
					return nil, nil, err
				}
				losses = append(losses, partLosses...)
			}
			if err := appendCompactionItems(&items, req.CompactionItems, i); err != nil {
				return nil, nil, err
			}
			continue
		}
		switch message.Role {
		case ir.RoleAssistant:
			messageLosses, err := encodeAssistantMessage(&items, message.Content, fmt.Sprintf("messages[%d].content", i))
			if err != nil {
				return nil, nil, err
			}
			losses = append(losses, messageLosses...)
		case ir.RoleUser:
			messageLosses, err := encodeUserMessage(&items, message, fmt.Sprintf("messages[%d]", i), o)
			if err != nil {
				return nil, nil, err
			}
			losses = append(losses, messageLosses...)
		default:
			return nil, nil, fmt.Errorf("responses: messages[%d]: unknown role %q", i, message.Role)
		}
		if err := appendCompactionItems(&items, req.CompactionItems, i); err != nil {
			return nil, nil, err
		}
	}
	groupLosses, err := appendAdditionalGroups(&items, req, len(req.Messages), -1)
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, groupLosses...)

	// N-R-2: the input string shorthand renders exactly the case of no system
	// content and one user message whose content is exactly one text block.
	if len(req.System) == 0 && len(items) == 1 && items[0].Role == RoleUser &&
		(items[0].Phase == nil || *items[0].Phase == "") {
		if text, ok := items[0].Content.(string); ok {
			out.Input = Input{Text: &text}
		}
	}
	if out.Input.Text == nil {
		out.Input = Input{Items: items}
	}

	// N-R-7: Responses has no stop-sequences parameter, so IR stop sequences
	// cannot round-trip; presence records exactly one loss.
	if len(req.Params.StopSequences) > 0 {
		losses = append(losses, loss(
			"params.stop_sequences", "stop_sequences", ir.LossUnmappedField,
			"Responses requests have no stop-sequences parameter; the IR stop sequences are dropped.",
		))
	}
	extraLosses, err := encodeRequestExtras(out, req)
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, extraLosses...)
	out.Temperature = req.Params.Temperature
	out.TopP = req.Params.TopP
	out.MaxOutputTokens = req.Params.MaxTokens
	if req.Params.ReasoningEffort != "" {
		out.Reasoning = map[string]any{"effort": req.Params.ReasoningEffort}
	}
	if req.Params.Verbosity != "" {
		v := req.Params.Verbosity
		out.Text = &TextParams{Verbosity: &v}
	}
	if rf := req.Params.ResponseFormat; rf != nil {
		if rf.Type == ir.ResponseFormatJSONSchema && rf.Name == "" {
			losses = append(losses, ir.Loss{Path: "params.response_format", Field: "name", Reason: ir.LossUnsupportedSemantic, Detail: "Responses requires a non-empty schema name"})
		} else {
			if out.Text == nil {
				out.Text = &TextParams{}
			}
			out.Text.Format = encodeTextFormat(rf)
		}
	}
	for _, n := range req.Native {
		if n.Source == ir.NativeSourceOpenAI {
			switch n.Kind {
			case ir.NativeKindStore:
				var b bool
				if err := json.Unmarshal([]byte(n.Value), &b); err == nil {
					out.Store = &b
				}
			case ir.NativeKindPromptCacheKey:
				var str *string
				if err := json.Unmarshal([]byte(n.Value), &str); err == nil && str != nil {
					out.PromptCacheKey = str
				}
			case ir.NativeKindPromptCacheOptions:
				trimmed := strings.TrimSpace(n.Value)
				if trimmed == "null" {
					out.PromptCacheOptions = json.RawMessage("null")
				} else {
					out.PromptCacheOptions = json.RawMessage(n.Value)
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
	omissionLosses, err := ir.OmittedNativeRequestLosses(req, "responses")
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
		return nil, nil, fmt.Errorf("responses: nil request")
	}
	// N-SC-12: a structural error from the default encoder outranks a schema refusal.
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetJSONSchema, ir.StrictOptions{
		ResponseFormatNameRequired: true,
		SchemaFallbackName:         newOptions(opts...).schemaFallbackName,
		AnonymousNameLossDetail:    "Responses requires a non-empty schema name",
		HostSchema:                 hostSchemaValue(opts),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("responses: %w", err)
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return EncodeRequest(plan.Request, opts...)
}

func encodeTextFormat(rf *ir.ResponseFormat) *TextFormatWire {
	if rf == nil {
		return nil
	}
	switch rf.Type {
	case ir.ResponseFormatText:
		return &TextFormatWire{Type: "text"}
	case ir.ResponseFormatJSONObject:
		return &TextFormatWire{Type: "json_object"}
	case ir.ResponseFormatJSONSchema:
		return &TextFormatWire{
			Type:        "json_schema",
			Name:        rf.Name,
			Description: rf.Description,
			Schema:      rf.Schema,
			Strict:      rf.Strict,
		}
	default:
		return &TextFormatWire{Type: rf.Type}
	}
}

// encodeUserMessage renders one IR user message as input items: tool results
// first (as function_call_output items, N-R-6), then the ordinary content as
// a message item (N-R-3). When ordinary content precedes a tool result in
// the source turn, that hoisting does not preserve the source order and
// records a degraded loss (N-R-10).
func encodeUserMessage(items *[]InputItem, message ir.Message, path string, o *options) ([]ir.Loss, error) {
	var losses []ir.Loss
	var normal []ir.Block
	var results []ir.Block
	var normalIndexes, resultIndexes []int
	lastResult, firstNormal := -1, -1
	for k, block := range message.Content {
		if err := ir.ValidateBlockStandardFields(block, fmt.Sprintf("%s.content[%d]", path, k)); err != nil {
			return nil, fmt.Errorf("responses: %w", err)
		}
		switch block.(type) {
		case ir.ToolResultBlock, ir.CustomToolResultBlock, ir.ApplyPatchToolResultBlock:
			results = append(results, block)
			resultIndexes = append(resultIndexes, k)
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
			path, "ordering", ir.LossDegraded,
			"N-R-10: function_call_output items are hoisted ahead of the trailing user content; source order is not preserved",
		))
	}
	for j, resultBlock := range results {
		j = resultIndexes[j]
		if patch, ok := resultBlock.(ir.ApplyPatchToolResultBlock); ok {
			item := InputItem{
				Type:   ItemTypeApplyPatchCallOutput,
				CallID: patch.ToolUseID,
				Status: string(patch.Status),
			}
			if patch.Output != nil {
				item.Output = *patch.Output
			}
			*items = append(*items, item)
			continue
		}
		if custom, ok := resultBlock.(ir.CustomToolResultBlock); ok {
			output, outputLosses, err := encodeCustomOutput(custom.Output, fmt.Sprintf("%s.content[%d].output", path, j), o)
			if err != nil {
				return nil, err
			}
			losses = append(losses, outputLosses...)
			if custom.Status == ir.ToolResultStatusFailed {
				losses = append(losses, loss(
					fmt.Sprintf("%s.content[%d].status", path, j), "status", ir.LossUnmappedField,
					"Responses custom_tool_call_output items have no status field",
				))
			}
			*items = append(*items, InputItem{Type: ItemTypeCustomToolCallOutput, CallID: custom.ToolUseID, Output: output})
			continue
		}
		result := resultBlock.(ir.ToolResultBlock)
		text := ""
		hasNonText := false
		var parts []ContentPart
		for k, block := range result.Content {
			blockPath := fmt.Sprintf("%s.content[%d].content[%d]", path, j, k)
			switch value := block.(type) {
			case ir.TextBlock:
				text += value.Text
				parts = append(parts, ContentPart{Type: PartTypeInputText, Text: value.Text})
				if value.Signature != "" {
					losses = append(losses, partSignatureLoss(fmt.Sprintf("%s.content[%d].content[%d].signature", path, j, k)))
				}
				losses = append(losses, ir.PhaseOmissions(blockPath+".phase", value.Phase)...)
			case ir.AudioBlock:
				part, audioLosses := encodeAudioPart(value, fmt.Sprintf("%s.content[%d].content[%d]", path, j, k), o)
				losses = append(losses, audioLosses...)
				if len(audioLosses) > 0 && part.Type == "" {
					continue
				}
				hasNonText = true
				parts = append(parts, part)
			default:
				losses = append(losses, loss(
					fmt.Sprintf("%s.content[%d].content[%d]", path, j, k), "content", ir.LossUnsupportedSemantic,
					fmt.Sprintf("IR %T cannot be rendered in a Responses function_call_output item", block),
				))
			}
		}
		if result.IsError {
			losses = append(losses, loss(
				fmt.Sprintf("%s.content[%d].is_error", path, j), "is_error", ir.LossUnmappedField,
				"Responses function_call_output items have no is_error field",
			))
		}
		var output any = text
		if hasNonText {
			output = parts
		}
		*items = append(*items, InputItem{Type: ItemTypeFunctionCallOutput, CallID: result.ToolUseID, Output: output})
	}
	if len(normal) > 0 || len(results) == 0 {
		var groups []phaseRun[indexedBlock]
		for idx, block := range normal {
			phase := ""
			switch value := block.(type) {
			case ir.TextBlock:
				phase = value.Phase
			case ir.RefusalBlock:
				phase = value.Phase
			}
			groups = appendPhaseRun(groups, phase, indexedBlock{block: block, index: normalIndexes[idx]})
		}
		if len(groups) == 0 {
			groups = []phaseRun[indexedBlock]{{}}
		}
		for _, group := range groups {
			blocks := make([]ir.Block, 0, len(group.items))
			indexes := make([]int, 0, len(group.items))
			for _, item := range group.items {
				blocks = append(blocks, item.block)
				indexes = append(indexes, item.index)
			}
			content, contentLosses := encodeUserContent(blocks, indexes, path+".content", o)
			*items = append(*items, InputItem{Role: RoleUser, Content: content, Phase: phasePtr(group.phase)})
			losses = append(losses, contentLosses...)
		}
	}
	return losses, nil
}

// encodeUserContent renders ordinary user content as a string when it is
// exactly one text block and as a parts array otherwise (N-R-3, N-R-4).
func encodeUserContent(blocks []ir.Block, indexes []int, path string, o *options) (any, []ir.Loss) {
	parts := make([]ContentPart, 0, len(blocks))
	text := ""
	textBlocks := 0
	otherBlocks := 0
	var losses []ir.Loss
	for index, block := range blocks {
		i := indexes[index]
		switch value := block.(type) {
		case ir.CompactionBlock:
			otherBlocks++
			losses = append(losses, loss(fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic, "Anthropic compaction block cannot be represented on the target face"))
		case ir.ServerToolUseBlock, ir.WebSearchToolResultBlock:
			otherBlocks++
			losses = append(losses, loss(fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic, ir.WebSearchHistoryLossDetail))
		case ir.TextBlock:
			if value.Signature != "" {
				losses = append(losses, partSignatureLoss(fmt.Sprintf("%s[%d].signature", path, i)))
			}
			part := ContentPart{Type: PartTypeInputText, Text: value.Text}
			if pcb := ir.OpenAIBreakpointWire(value.Native); len(pcb) > 0 {
				part.PromptCacheBreakpoint = pcb
				otherBlocks++
			}
			parts = append(parts, part)
			text += value.Text
			textBlocks++
			if len(value.Citations) > 0 {
				hasAnthropic := false
				hasOpenAI := false
				for _, c := range value.Citations {
					if c.Source == ir.CitationSourceOpenAI {
						hasOpenAI = true
					} else {
						hasAnthropic = true
					}
				}
				if hasAnthropic {
					losses = append(losses, loss(
						fmt.Sprintf("%s[%d].citations", path, i), "citations", ir.LossUnsupportedSemantic,
						"anthropic text citations; the target face cannot preserve source locations and replay metadata",
					))
				}
				if hasOpenAI {
					losses = append(losses, loss(
						fmt.Sprintf("%s[%d].citations", path, i), "citations", ir.LossUnsupportedSemantic,
						"openai text annotations; the target face cannot preserve source locations and replay metadata",
					))
				}
			}
		case ir.EncryptedContentBlock:
			otherBlocks++
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				ir.EncryptedContentLossDetail,
			))
		case ir.ToolReferenceBlock:
			otherBlocks++
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				"this IR block cannot be rendered in a Responses item",
			))
		case ir.RedactedThinkingBlock:
			otherBlocks++
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				"anthropic encrypted thinking replay state; the target face cannot preserve this block",
			))
		case ir.ImageBlock:
			part, imageLoss := encodeImagePart(value, fmt.Sprintf("%s[%d]", path, i))
			if imageLoss != nil {
				losses = append(losses, *imageLoss)
				continue
			}
			otherBlocks++
			if pcb := ir.OpenAIBreakpointWire(value.Native); len(pcb) > 0 {
				part.PromptCacheBreakpoint = pcb
			}
			parts = append(parts, part)
		case ir.AudioBlock:
			part, audioLosses := encodeAudioPart(value, fmt.Sprintf("%s[%d]", path, i), o)
			losses = append(losses, audioLosses...)
			if part.Type == "" {
				continue
			}
			otherBlocks++
			parts = append(parts, part)
		case ir.DocumentBlock:
			otherBlocks++
			var sCount int
			if value.FileID != "" {
				sCount++
			}
			if value.URL != "" {
				sCount++
			}
			if value.Data != "" {
				sCount++
			}
			if value.Text != "" || value.ContentText != "" || len(value.Content) > 0 {
				detail := "IR DocumentBlock carries no supported file source"
				if sCount > 0 {
					detail = "IR DocumentBlock carries conflicting file sources"
				}
				losses = append(losses, loss(
					fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic, detail,
				))
				continue
			}
			if sCount == 0 {
				losses = append(losses, loss(
					fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic,
					"IR DocumentBlock carries no supported file source",
				))
			} else if sCount > 1 {
				losses = append(losses, loss(
					fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic,
					"IR DocumentBlock carries conflicting file sources",
				))
			} else {
				pcb := ir.OpenAIBreakpointWire(value.Native)
				if value.FileID != "" {
					parts = append(parts, ContentPart{Type: PartTypeInputFile, FileID: &value.FileID, PromptCacheBreakpoint: pcb})
				} else if value.URL != "" {
					parts = append(parts, ContentPart{Type: PartTypeInputFile, FileURL: &value.URL, PromptCacheBreakpoint: pcb})
				} else {
					parts = append(parts, ContentPart{Type: PartTypeInputFile, FileData: &value.Data, PromptCacheBreakpoint: pcb})
				}
			}
		default:
			otherBlocks++
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic,
				fmt.Sprintf("IR %T cannot be rendered in a Responses user message item", block),
			))
		}
	}
	// String content is reserved for the single-text-block case; any other
	// content (multiple text blocks, images) renders as a parts array.
	if textBlocks <= 1 && otherBlocks == 0 {
		return text, losses
	}
	return parts, losses
}

// encodeAssistantMessage renders one IR assistant message as input items:
// the text (if any) as a message item with string content, then each
// ToolUseBlock as a function_call item carrying the raw argument text
// verbatim (N-R-5, INV-1).
func encodeAssistantMessage(items *[]InputItem, blocks []ir.Block, path string) ([]ir.Loss, error) {
	var losses []ir.Loss
	var reasoning reasoningBuilder
	var calls []InputItem
	var groups []phaseRun[assistantMessagePart]
	for i, block := range blocks {
		blockPath := fmt.Sprintf("%s[%d]", path, i)
		if err := ir.ValidateBlockStandardFields(block, blockPath); err != nil {
			return nil, fmt.Errorf("responses: %w", err)
		}
		switch value := block.(type) {
		case ir.RefusalBlock:
			if value.Category != "" {
				losses = append(losses, loss(
					fmt.Sprintf("%s[%d].category", path, i), "category", ir.LossUnsupportedSemantic,
					"Anthropic refusal category has no Responses equivalent",
				))
			}
			groups = appendPhaseRun(groups, value.Phase, assistantMessagePart{
				part: ContentPart{Type: "refusal", Refusal: value.Refusal}, isRefusal: true,
			})
		case ir.TextBlock:
			if value.Signature != "" {
				losses = append(losses, partSignatureLoss(fmt.Sprintf("%s[%d].signature", path, i)))
			}
			groups = appendPhaseRun(groups, value.Phase, assistantMessagePart{
				part: ContentPart{Type: PartTypeOutputText, Text: value.Text}, text: value.Text, isText: true,
			})
			if len(value.Citations) > 0 {
				hasAnthropic := false
				hasOpenAI := false
				for _, c := range value.Citations {
					if c.Source == ir.CitationSourceOpenAI {
						hasOpenAI = true
					} else {
						hasAnthropic = true
					}
				}
				if hasAnthropic {
					losses = append(losses, loss(
						fmt.Sprintf("%s[%d].citations", path, i), "citations", ir.LossUnsupportedSemantic,
						"anthropic text citations; the target face cannot preserve source locations and replay metadata",
					))
				}
				if hasOpenAI {
					losses = append(losses, loss(
						fmt.Sprintf("%s[%d].citations", path, i), "citations", ir.LossUnsupportedSemantic,
						"openai text annotations; the target face cannot preserve source locations and replay metadata",
					))
				}
			}
		case ir.EncryptedContentBlock:
			if value.Data == "" {
				return nil, fmt.Errorf("responses: %s[%d].data: encrypted_content data is required", path, i)
			}
			reasoning.addCipher(value.Data)
		case ir.ToolReferenceBlock:
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				"this IR block cannot be rendered in a Responses item",
			))
		case ir.RedactedThinkingBlock:
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				"anthropic encrypted thinking replay state; the target face cannot preserve this block",
			))
		case ir.ThinkingBlock:
			reasoning.addThinking(thinkingPart(value, value.Thinking))
			if value.Signature != "" {
				losses = append(losses, loss(
					fmt.Sprintf("%s[%d].signature", path, i), "signature", ir.LossUnmappedField,
					"Responses request reasoning items carry no provider signature",
				))
			}
		case ir.ApplyPatchToolUseBlock:
			opWire, err := encodeApplyPatchOperation(value.Operation)
			if err != nil {
				return nil, err
			}
			calls = append(calls, InputItem{
				Type:      ItemTypeApplyPatchCall,
				CallID:    value.ID,
				Status:    string(value.Status),
				Operation: opWire,
			})
		case ir.CustomToolUseBlock:
			input, err := unwrapToolArguments(value.Input)
			if err != nil {
				return nil, err
			}
			ns, nm := "", value.Name
			if dotIdx := strings.Index(value.Name, "."); dotIdx > 0 {
				ns = value.Name[:dotIdx]
				nm = value.Name[dotIdx+1:]
			}
			calls = append(calls, InputItem{Type: ItemTypeCustomToolCall, CallID: value.ID, Name: nm, Namespace: ns, Input: &input})
		case ir.ToolUseBlock:
			arguments, err := unwrapToolArguments(value.Input)
			if err != nil {
				return nil, fmt.Errorf("responses: %s[%d].input: %w", path, i, err)
			}
			ns, nm := "", value.Name
			if dotIdx := strings.Index(value.Name, "."); dotIdx > 0 {
				ns = value.Name[:dotIdx]
				nm = value.Name[dotIdx+1:]
			}
			calls = append(calls, InputItem{
				Type: ItemTypeFunctionCall, CallID: value.ID, Name: nm, Namespace: ns, Arguments: arguments,
			})
			if value.Signature != "" {
				losses = append(losses, partSignatureLoss(fmt.Sprintf("%s[%d].signature", path, i)))
			}
		case ir.WebSearchCallBlock:
			item, err := encodeWebSearchCall(value, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			calls = append(calls, item)
		case ir.ServerToolUseBlock, ir.WebSearchToolResultBlock:
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "type", ir.LossUnsupportedSemantic,
				ir.WebSearchHistoryLossDetail,
			))
		case ir.ImageBlock, ir.ToolResultBlock, ir.DocumentBlock:
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic,
				fmt.Sprintf("IR %T cannot be rendered in a Responses assistant input item", block),
			))
		default:
			losses = append(losses, loss(
				fmt.Sprintf("%s[%d]", path, i), "content", ir.LossUnsupportedSemantic,
				fmt.Sprintf("unknown IR block %T cannot be rendered", block),
			))
		}
	}
	// Reasoning, text, and tool calls preserve the normalized IR block order.
	for _, part := range reasoning.items {
		item := InputItem{Type: ItemTypeReasoning, Summary: part.summary, EncryptedContent: part.cipher}
		if len(part.content) > 0 {
			item.Content = part.content
		}
		*items = append(*items, item)
	}
	for _, run := range groups {
		var parts []ContentPart
		text := ""
		hasRefusal, hasText := false, false
		for _, item := range run.items {
			parts = append(parts, item.part)
			hasRefusal = hasRefusal || item.isRefusal
			if item.isText {
				hasText = true
				text += item.text
			}
		}
		switch {
		case hasRefusal:
			*items = append(*items, InputItem{Role: RoleAssistant, Content: parts, Phase: phasePtr(run.phase)})
		case hasText:
			*items = append(*items, InputItem{Role: RoleAssistant, Content: text, Phase: phasePtr(run.phase)})
		}
	}
	if len(groups) == 0 && len(blocks) == 0 && len(reasoning.items) == 0 {
		*items = append(*items, InputItem{Role: RoleAssistant, Content: ""})
	}
	*items = append(*items, calls...)
	return losses, nil
}

// EncodeResponse converts an IR response to a Responses wire response (IR ->
// face). Envelope fields absent from the IR are rendered with the documented
// defaults (N-R-12): object "response", status, item ids (msg_abc123 /
// fc_abc123), item status "completed", and empty annotations; no loss is
// recorded. usage.total_tokens is derived and recomputed.
func EncodeResponse(resp *ir.Response, opts ...Option) (*Response, []ir.Loss, error) {
	return encodeResponse(resp, nil, opts...)
}

func encodeResponse(resp *ir.Response, citations []ir.WebCitation, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("responses: nil response")
	}
	var losses []ir.Loss
	var citationsByBlock map[int][]ir.WebCitation
	if len(citations) > 0 {
		citationsByBlock = make(map[int][]ir.WebCitation)
		for _, citation := range citations {
			citationsByBlock[citation.BlockIndex] = append(citationsByBlock[citation.BlockIndex], citation)
		}
	}
	var output []OutputItem
	var reasoning reasoningBuilder
	var messageGroups []phaseRun[OutputContent]
	apcIndex := 0
	apcoIndex := 0
	var refusalMsg string
	var compactionItems []OutputItem
	appendMessagePart := func(phase string, part OutputContent) {
		messageGroups = appendPhaseRun(messageGroups, phase, part)
	}
	for i, block := range resp.Content {
		blockPath := fmt.Sprintf("content[%d]", i)
		if err := ir.ValidateBlockStandardFields(block, blockPath); err != nil {
			return nil, nil, fmt.Errorf("responses: %w", err)
		}
		switch value := block.(type) {
		case ir.RefusalBlock:
			if value.Category != "" {
				losses = append(losses, loss(
					fmt.Sprintf("content[%d].category", i), "category", ir.LossUnsupportedSemantic,
					"Anthropic refusal category has no Responses equivalent",
				))
			}
			appendMessagePart(value.Phase, OutputContent{
				Type: "refusal", Refusal: value.Refusal,
			})
			if refusalMsg == "" {
				refusalMsg = value.Refusal
			}
		case ir.TextBlock:
			if value.Signature != "" {
				losses = append(losses, partSignatureLoss(fmt.Sprintf("content[%d].signature", i)))
			}
			var partAnnotations []json.RawMessage
			hasAnthropic := false
			for _, c := range value.Citations {
				if err := ir.ValidateCitation(c.Source, c.Value); err != nil {
					return nil, nil, fmt.Errorf("responses: content[%d].citations: %w", i, err)
				}
				switch c.Source {
				case ir.CitationSourceOpenAI:
					partAnnotations = append(partAnnotations, json.RawMessage(c.Value))
				case ir.CitationSourceAnthropic:
					hasAnthropic = true
				default:
					return nil, nil, fmt.Errorf("responses: content[%d].citations: unknown citation source %q", i, c.Source)
				}
			}
			if hasAnthropic {
				losses = append(losses, loss(
					fmt.Sprintf("content[%d].citations", i), "citations", ir.LossUnsupportedSemantic,
					"anthropic text citations; the target face cannot preserve source locations and replay metadata",
				))
			}
			for _, citation := range citationsByBlock[i] {
				annotation, err := encodeWebCitationAnnotation(value.Text, citation)
				if err != nil {
					return nil, nil, err
				}
				partAnnotations = append(partAnnotations, annotation)
			}
			if partAnnotations == nil {
				partAnnotations = []json.RawMessage{}
			}
			part := OutputContent{Type: PartTypeOutputText, Text: value.Text, Annotations: partAnnotations}
			if value.Logprobs != "" {
				part.Logprobs = json.RawMessage(value.Logprobs)
			}
			appendMessagePart(value.Phase, part)
		case ir.EncryptedContentBlock:
			if value.Data == "" {
				return nil, nil, fmt.Errorf("responses: content[%d].data: encrypted_content data is required", i)
			}
			reasoning.addCipher(value.Data)
		case ir.ToolReferenceBlock:
			losses = append(losses, loss(
				fmt.Sprintf("content[%d]", i), "type", ir.LossUnsupportedSemantic,
				"this IR block cannot be rendered in a Responses item",
			))
		case ir.RedactedThinkingBlock:
			losses = append(losses, loss(
				fmt.Sprintf("content[%d]", i), "type", ir.LossUnsupportedSemantic,
				"anthropic encrypted thinking replay state; the target face cannot preserve this block",
			))
		case ir.ServerToolUseBlock, ir.WebSearchToolResultBlock:
			losses = append(losses, loss(
				fmt.Sprintf("content[%d]", i), "type", ir.LossUnsupportedSemantic,
				ir.WebSearchHistoryLossDetail,
			))
		case ir.ThinkingBlock:
			reasoning.addThinking(thinkingPart(value, value.Thinking))
			if value.Signature != "" {
				losses = append(losses, loss(
					fmt.Sprintf("content[%d].signature", i), "signature", ir.LossUnmappedField,
					"Responses reasoning items carry no provider signature",
				))
			}
		case ir.ApplyPatchToolUseBlock:
			opWire, err := encodeApplyPatchOperation(value.Operation)
			if err != nil {
				return nil, nil, err
			}
			output = append(output, OutputItem{
				Type:      ItemTypeApplyPatchCall,
				ID:        fmt.Sprintf("apc_%d", apcIndex),
				Status:    string(value.Status),
				CallID:    value.ID,
				Operation: opWire,
			})
			apcIndex++
		case ir.ApplyPatchToolResultBlock:
			item := OutputItem{
				Type:   ItemTypeApplyPatchCallOutput,
				ID:     fmt.Sprintf("apco_%d", apcoIndex),
				Status: string(value.Status),
				CallID: value.ToolUseID,
			}
			if value.Output != nil {
				item.Output = value.Output
			}
			output = append(output, item)
			apcoIndex++
		case ir.CustomToolUseBlock:
			input, err := unwrapToolArguments(value.Input)
			if err != nil {
				return nil, nil, err
			}
			ns, nm := "", value.Name
			if dotIdx := strings.Index(value.Name, "."); dotIdx > 0 {
				ns = value.Name[:dotIdx]
				nm = value.Name[dotIdx+1:]
			}
			output = append(output, OutputItem{Type: ItemTypeCustomToolCall, ID: "ctc_abc123", CallID: value.ID, Name: nm, Namespace: ns, Input: &input})
		case ir.ToolUseBlock:
			arguments, err := unwrapToolArguments(value.Input)
			if err != nil {
				return nil, nil, fmt.Errorf("responses: content[%d].input: %w", i, err)
			}
			ns, nm := "", value.Name
			if dotIdx := strings.Index(value.Name, "."); dotIdx > 0 {
				ns = value.Name[:dotIdx]
				nm = value.Name[dotIdx+1:]
			}
			output = append(output, OutputItem{
				Type: ItemTypeFunctionCall, ID: "fc_abc123", Status: StatusCompleted,
				CallID: value.ID, Name: nm, Namespace: ns, Arguments: arguments,
			})
			if value.Signature != "" {
				losses = append(losses, partSignatureLoss(fmt.Sprintf("content[%d].signature", i)))
			}
		case ir.CompactionItemBlock:
			if value.EncryptedContent == "" {
				return nil, nil, fmt.Errorf("responses: content[%d].encrypted_content is required", i)
			}
			compactionItems = append(compactionItems, OutputItem{
				Type: ItemTypeCompaction, ID: value.ID, EncryptedContent: value.EncryptedContent, CreatedBy: value.CreatedBy,
			})
		case ir.WebSearchCallBlock:
			item, err := encodeWebSearchCall(value, fmt.Sprintf("content[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			output = append(output, OutputItem{Type: item.Type, ID: item.ID, Status: item.Status, Action: item.Action, Extra: item.Extra})
		default:
			losses = append(losses, loss(
				fmt.Sprintf("content[%d]", i), "content", ir.LossUnsupportedSemantic,
				fmt.Sprintf("IR %T cannot be rendered in a Responses output item", block),
			))
		}
	}
	if len(messageGroups) > 0 || (len(resp.Content) == 0 && len(reasoning.items) == 0) {
		if len(messageGroups) == 0 {
			messageGroups = []phaseRun[OutputContent]{{items: []OutputContent{{
				Type: PartTypeOutputText, Text: "", Annotations: []json.RawMessage{},
			}}}}
		}
		messageItems := make([]OutputItem, 0, len(messageGroups))
		for n, group := range messageGroups {
			messageItems = append(messageItems, OutputItem{
				Type: ItemTypeMessage, ID: streamGeneratedItemID("msg", n), Status: StatusCompleted, Role: RoleAssistant,
				Content: group.items, Phase: phasePtr(group.phase),
			})
		}
		output = append(messageItems, output...)
	}
	for n := len(reasoning.items) - 1; n >= 0; n-- {
		part := reasoning.items[n]
		output = append([]OutputItem{{
			Type: ItemTypeReasoning, ID: fmt.Sprintf("rs_abc%d", 123+n),
			Summary: part.summary, Content: part.content, EncryptedContent: part.cipher,
		}}, output...)
	}
	if len(compactionItems) > 0 {
		output = append(compactionItems, output...)
	}

	var incomplete *IncompleteWire
	var failed *ErrorWire
	switch resp.StopReason {
	case ir.StopEndTurn, ir.StopToolUse:
		// status completed below
	case ir.StopMaxTokens:
		incomplete = &IncompleteWire{Reason: IncompleteReasonMaxOutputTokens}
	case ir.StopSequence:
		losses = append(losses, loss(
			"", "stop_sequence", ir.LossUnmappedValue,
			"Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
		))
	case ir.StopRefusal:
		failed = &ErrorWire{Code: ErrorCodeRefusal, Message: refusalMsg}
	default:
		return nil, nil, fmt.Errorf("responses: stop reason %q has no Responses equivalent", resp.StopReason)
	}

	usage, err := encodeUsage(resp.Usage)
	if err != nil {
		return nil, nil, err
	}

	o := newOptions(opts...)
	out := &Response{
		ID:                resp.ID,
		Object:            ObjectResponse,
		Status:            StatusCompleted,
		Model:             o.models.Map(resp.Model),
		Output:            output,
		Usage:             usage,
		IncompleteDetails: incomplete,
	}
	if failed != nil {
		out.Status = StatusFailed
		out.Error = failed
	} else if incomplete != nil {
		out.Status = StatusIncomplete
	}
	if resp.Resumption != nil {
		losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
	}
	return out, losses, nil
}

// systemItemContent renders one system block as Responses item content: a
// parts array when the block carries a prompt_cache_breakpoint, the plain
// string otherwise.
func systemItemContent(block ir.SystemBlock) any {
	if pcb := ir.OpenAIBreakpointWire(block.Native); len(pcb) > 0 {
		return []ContentPart{{
			Type:                  PartTypeInputText,
			Text:                  block.Text,
			PromptCacheBreakpoint: pcb,
		}}
	}
	return block.Text
}

func hasSystemBreakpoint(blocks []ir.SystemBlock) bool {
	for _, block := range blocks {
		if ir.HasOpenAIBreakpoint(block.Native) {
			return true
		}
	}
	return false
}

func encodeSystemInstructions(blocks []ir.SystemBlock) (*string, []InputItem) {
	hasDeveloper := false
	for _, block := range blocks {
		if block.Role == ir.SystemRoleDeveloper {
			hasDeveloper = true
			break
		}
	}
	breakpoint := hasSystemBreakpoint(blocks)
	if !hasDeveloper && !breakpoint {
		text := ""
		for _, block := range blocks {
			text += block.Text
		}
		return &text, nil
	}
	if breakpoint {
		// Breakpoints cannot survive the instructions string; render every
		// block as its own input item (spec/15 §3.7 shorthand protection).
		items := make([]InputItem, 0, len(blocks))
		for _, block := range blocks {
			role := RoleSystem
			if block.Role == ir.SystemRoleDeveloper {
				role = RoleDeveloper
			}
			items = append(items, InputItem{Role: role, Content: systemItemContent(block)})
		}
		return nil, items
	}
	var instructions *string
	i := 0
	if blocks[0].Role != ir.SystemRoleDeveloper {
		text := ""
		for i < len(blocks) && blocks[i].Role != ir.SystemRoleDeveloper {
			text += blocks[i].Text
			i++
		}
		instructions = &text
	}
	items := make([]InputItem, 0)
	for ; i < len(blocks); i++ {
		role := RoleSystem
		if blocks[i].Role == ir.SystemRoleDeveloper {
			role = RoleDeveloper
		}
		items = append(items, InputItem{Role: role, Content: blocks[i].Text})
	}
	return instructions, items
}

type reasoningWire struct {
	summary []OutputContent
	content []OutputContent
	cipher  string
}

type reasoningBuilder struct {
	items []reasoningWire
	cur   *reasoningWire
}

func (b *reasoningBuilder) addThinking(content OutputContent) {
	if b.cur != nil && b.cur.cipher != "" {
		b.cur = nil
	}
	if b.cur == nil {
		b.items = append(b.items, reasoningWire{})
		b.cur = &b.items[len(b.items)-1]
	}
	if content.Type == PartTypeReasoningText {
		b.cur.content = append(b.cur.content, content)
		return
	}
	b.cur.summary = append(b.cur.summary, content)
}

func (b *reasoningBuilder) addCipher(cipher string) {
	if b.cur != nil && b.cur.cipher != "" {
		b.cur = nil
	}
	if b.cur == nil {
		b.items = append(b.items, reasoningWire{})
		b.cur = &b.items[len(b.items)-1]
	}
	b.cur.cipher = cipher
	b.cur = nil
}

func validateCompactionItemPlacement(items []ir.CompactionItem, messageCount int) error {
	for i, item := range items {
		if item.EncryptedContent == "" {
			return fmt.Errorf("responses: compaction item encrypted_content is required")
		}
		if item.AfterMessage < -1 || item.AfterMessage >= messageCount {
			return fmt.Errorf("responses: compaction_items[%d].after_message is out of range", i)
		}
	}
	return nil
}

func appendCompactionItems(items *[]InputItem, all []ir.CompactionItem, after int) error {
	for _, item := range all {
		if item.AfterMessage != after {
			continue
		}
		if item.EncryptedContent == "" {
			return fmt.Errorf("responses: compaction item encrypted_content is required")
		}
		*items = append(*items, InputItem{
			Type:             ItemTypeCompaction,
			ID:               item.ID,
			EncryptedContent: item.EncryptedContent,
			CreatedBy:        item.CreatedBy,
		})
	}
	return nil
}

// hostSchemaValue maps the caller option to the host profile of spec/24
// N-SC-18: the OpenAI faces check Table O.
func hostSchemaValue(opts []Option) string {
	if newOptions(opts...).hostSchemaValidation {
		return ir.SchemaHostOpenAIStrict
	}
	return ""
}
