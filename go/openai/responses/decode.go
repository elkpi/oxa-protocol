package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func isValidReasoningEffort(effort string) bool {
	switch effort {
	case ir.ReasoningEffortMinimal, ir.ReasoningEffortLow, ir.ReasoningEffortMedium, ir.ReasoningEffortHigh, ir.ReasoningEffortXHigh, ir.ReasoningEffortMax:
		return true
	}
	return false
}

// DecodeRequest converts a Responses wire request to the IR (face -> IR).
// Semantic unmappables are losses, never errors; errors are reserved for
// structural type violations of known fields (spec/02 s4).
func DecodeRequest(wire *Request, opts ...Option) (*ir.Request, []ir.Loss, error) {
	if wire == nil {
		return nil, nil, fmt.Errorf("responses: nil request")
	}
	var losses []ir.Loss

	o := newOptions(opts...)
	req := &ir.Request{Model: o.models.Map(wire.Model)}
	if wire.Text != nil && wire.Text.Verbosity != nil {
		switch *wire.Text.Verbosity {
		case "low", "medium", "high":
			req.Params.Verbosity = *wire.Text.Verbosity
		default:
			losses = append(losses, loss("text.verbosity", "verbosity", ir.LossUnmappedValue, "unknown output verbosity"))
		}
	}
	metadata, err := responsesMetadata(wire.Metadata)
	if err != nil {
		return nil, nil, err
	}
	req.Metadata = metadata

	if wire.Reasoning != nil {
		if m, ok := wire.Reasoning.(map[string]any); ok {
			if effort, ok := m["effort"].(string); ok {
				if isValidReasoningEffort(effort) {
					req.Params.ReasoningEffort = effort
				} else {
					losses = append(losses, loss("reasoning.effort", "effort", ir.LossUnmappedValue,
						fmt.Sprintf("unknown reasoning effort value %q", effort)))
				}
			}
			if _, ok := m["summary"]; ok {
				losses = append(losses, loss("reasoning.summary", "summary", ir.LossUnmappedField,
					"Responses reasoning summary configuration has no IR equivalent."))
			}
		} else if str, ok := wire.Reasoning.(string); ok {
			if isValidReasoningEffort(str) {
				req.Params.ReasoningEffort = str
			} else {
				losses = append(losses, loss("reasoning.effort", "effort", ir.LossUnmappedValue,
					fmt.Sprintf("unknown reasoning effort value %q", str)))
			}
		}
	}

	// N-R-1：instructions 在前，system/developer 条目共享输入顺序。
	if wire.Instructions != nil {
		req.System = append(req.System, ir.SystemBlock{Text: *wire.Instructions})
	}

	seenNames := make(map[string]bool)
	for i, tool := range wire.Tools {
		raw := []byte(tool.RawDefinition)
		if len(raw) == 0 {
			var err error
			raw, err = json.Marshal(tool)
			if err != nil {
				return nil, nil, err
			}
		}
		decodedTools, toolLosses, err := decodeToolItem(raw, nil, "", fmt.Sprintf("tools[%d]", i), seenNames)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, toolLosses...)
		req.Tools = append(req.Tools, decodedTools...)
	}
	choice, choiceLosses := decodeToolChoice(wire.ToolChoice)
	req.ToolChoice = choice
	losses = append(losses, choiceLosses...)
	if wire.ParallelToolCalls != nil {
		dp := !*wire.ParallelToolCalls
		if req.ToolChoice == nil {
			req.ToolChoice = &ir.ToolChoice{Mode: ir.ToolChoiceAuto, DisableParallel: &dp}
		} else {
			req.ToolChoice.DisableParallel = &dp
		}
	}
	if wire.PromptCacheKey != nil {
		b, err := json.Marshal(*wire.PromptCacheKey)
		if err != nil {
			return nil, nil, fmt.Errorf("responses: prompt_cache_key: %w", err)
		}
		req.Native = append(req.Native, ir.NativeAnnotation{
			Source: ir.NativeSourceOpenAI,
			Kind:   ir.NativeKindPromptCacheKey,
			Value:  string(b),
			Omission: &ir.NativeOmission{
				Field:  "prompt_cache_key",
				Reason: ir.LossUnmappedField,
				Detail: ir.PromptCacheKeyLossDetail,
			},
		})
	}
	pcoRaw := wire.rawPromptCacheOptions
	if len(pcoRaw) == 0 && wire.PromptCacheOptions != nil {
		b, err := json.Marshal(wire.PromptCacheOptions)
		if err != nil {
			return nil, nil, fmt.Errorf("responses: prompt_cache_options: %w", err)
		}
		pcoRaw = b
	}
	if len(pcoRaw) > 0 {
		trimmed := strings.TrimSpace(string(pcoRaw))
		val := trimmed
		if trimmed != "null" {
			var m map[string]any
			if err := json.Unmarshal(pcoRaw, &m); err != nil || m == nil {
				return nil, nil, fmt.Errorf("responses: prompt_cache_options must be an object or null")
			}
			if err := ir.ValidatePromptCacheOptionsObject(m); err != nil {
				return nil, nil, fmt.Errorf("responses: %w", err)
			}
			b2, _ := json.Marshal(m)
			val = string(b2)
		}
		req.Native = append(req.Native, ir.NativeAnnotation{
			Source: ir.NativeSourceOpenAI,
			Kind:   ir.NativeKindPromptCacheOptions,
			Value:  val,
			Omission: &ir.NativeOmission{
				Field:  "prompt_cache_options",
				Reason: ir.LossUnmappedField,
				Detail: ir.PromptCacheOptionsLossDetail,
			},
		})
	}

	// N-R-2: the string shorthand is one user message with one text block.
	if wire.Input.Text != nil {
		req.Messages = append(req.Messages, ir.Message{
			Role:    ir.RoleUser,
			Content: []ir.Block{ir.TextBlock{Text: *wire.Input.Text}},
		})
	}

	decodedCalls, decodedResults, droppedItems, pairLosses, err := precheckApplyPatchPairs(wire.Input.Items)
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, pairLosses...)

	i := 0
	for i < len(wire.Input.Items) {
		item := wire.Input.Items[i]
		switch item.Type {
		case "", ItemTypeMessage:
			switch item.Role {
			case RoleSystem, RoleDeveloper:
				phase, phaseLosses := decodeMessagePhase(item.Phase, fmt.Sprintf("input[%d]", i))
				losses = append(losses, phaseLosses...)
				if phase != "" {
					losses = append(losses, loss(
						fmt.Sprintf("input[%d].phase", i), "phase", ir.LossUnmappedField,
						"Responses message phase cannot be carried on system content",
					))
				}
				content, contentLosses, err := decodeItemContent(item.Content, fmt.Sprintf("input[%d].content", i), false)
				if err != nil {
					return nil, nil, err
				}
				role := ""
				if item.Role == RoleDeveloper {
					role = ir.SystemRoleDeveloper
				}
				for j, block := range content {
					if text, ok := block.(ir.TextBlock); ok {
						req.System = append(req.System, ir.SystemBlock{Text: text.Text, Role: role, Native: text.Native})
						continue
					}
					losses = append(losses, loss(
						fmt.Sprintf("input[%d].content[%d]", i, j), "content", ir.LossUnsupportedSemantic,
						fmt.Sprintf("IR %T cannot be rendered in the IR system field", block),
					))
				}
				losses = append(losses, contentLosses...)
				i++
			case RoleUser:
				phase, phaseLosses := decodeMessagePhase(item.Phase, fmt.Sprintf("input[%d]", i))
				losses = append(losses, phaseLosses...)
				content, contentLosses, err := decodeItemContent(item.Content, fmt.Sprintf("input[%d].content", i), true)
				if err != nil {
					return nil, nil, err
				}
				losses = append(losses, contentLosses...)
				if len(content) == 0 {
					content = []ir.Block{ir.TextBlock{Text: ""}}
				}
				if phase != "" && !applyPhaseToBlocks(content, phase) {
					losses = append(losses, messagePhaseNoCarrierLoss(fmt.Sprintf("input[%d]", i)))
				}
				req.Messages = append(req.Messages, ir.Message{Role: ir.RoleUser, Content: content})
				i++
			case RoleAssistant:
				merged, next, runLosses, err := decodeAssistantRun(wire.Input.Items, i, decodedCalls, droppedItems, req)
				if err != nil {
					return nil, nil, err
				}
				if merged != nil {
					req.Messages = append(req.Messages, *merged)
				}
				losses = append(losses, runLosses...)
				i = next
			default:
				return nil, nil, fmt.Errorf("responses: input[%d]: unknown role %q", i, item.Role)
			}
		case ItemTypeFunctionCall, ItemTypeCustomToolCall, ItemTypeApplyPatchCall, ItemTypeReasoning, ItemTypeWebSearchCall:
			merged, next, runLosses, err := decodeAssistantRun(wire.Input.Items, i, decodedCalls, droppedItems, req)
			if err != nil {
				return nil, nil, err
			}
			if merged != nil {
				req.Messages = append(req.Messages, *merged)
			}
			losses = append(losses, runLosses...)
			i = next
		case ItemTypeFunctionCallOutput, ItemTypeCustomToolCallOutput, ItemTypeApplyPatchCallOutput:
			merged, next, runLosses, err := decodeOutputRun(wire.Input.Items, i, decodedResults, droppedItems, req)
			if err != nil {
				return nil, nil, err
			}
			if merged != nil {
				req.Messages = append(req.Messages, *merged)
			}
			losses = append(losses, runLosses...)
			i = next
		case ItemTypeCompaction:
			if item.EncryptedContent == "" {
				return nil, nil, fmt.Errorf("responses: input[%d].encrypted_content is required", i)
			}
			after := len(req.Messages) - 1
			req.CompactionItems = append(req.CompactionItems, ir.CompactionItem{
				EncryptedContent: item.EncryptedContent,
				ID:               item.ID,
				CreatedBy:        item.CreatedBy,
				AfterMessage:     after,
			})
			i++
		case ItemTypeAdditionalTools:
			group, groupLosses, err := decodeAdditionalTools(item, i, len(req.Messages), -1)
			if err != nil {
				return nil, nil, err
			}
			req.ToolChangeGroups = append(req.ToolChangeGroups, group)
			losses = append(losses, groupLosses...)
			i++
		default:
			losses = append(losses, loss(
				fmt.Sprintf("input[%d]", i), "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses input item type %q has no IR equivalent", item.Type),
			))
			i++
		}
	}
	if len(req.Messages) == 0 {
		if len(req.System) == 0 {
			return nil, nil, fmt.Errorf("responses: request carries no conversation input")
		}
		req.Messages = append(req.Messages, ir.Message{
			Role: ir.RoleUser, Content: []ir.Block{ir.TextBlock{Text: ""}},
		})
		losses = append(losses, loss("input", "input", ir.LossDegraded,
			"An empty user message was added because the IR requires at least one conversation message."))
	}
	req.Params.Temperature = wire.Temperature
	req.Params.TopP = wire.TopP
	req.Params.MaxTokens = wire.MaxOutputTokens
	if wire.Text != nil && wire.Text.Format != nil {
		rf, rfLosses, err := decodeTextFormat(wire.Text.Format)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, rfLosses...)
		req.Params.ResponseFormat = rf
	}
	if err := ir.ValidateCustomConversation(req); err != nil {
		return nil, nil, err
	}
	extra, err := decodeRequestExtras(req, wire)
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, extra...)
	return req, losses, nil
}

type toolItemRef struct {
	callID string
	kind   string
	index  int
}

func precheckApplyPatchPairs(items []InputItem) (map[int]ir.Block, map[int]ir.Block, map[int]bool, []ir.Loss, error) {
	decodedCalls := make(map[int]ir.Block)
	decodedResults := make(map[int]ir.Block)
	dropped := make(map[int]bool)
	var losses []ir.Loss

	i := 0
	for i < len(items) {
		item := items[i]
		if item.Type == ItemTypeApplyPatchCallOutput {
			return nil, nil, nil, nil, fmt.Errorf("responses: input[%d]: apply_patch tool result without preceding tool calls (INV-3)", i)
		}
		isAssistantItem := (item.Type == "" && item.Role == RoleAssistant) ||
			(item.Type == ItemTypeMessage && item.Role == RoleAssistant) ||
			item.Type == ItemTypeFunctionCall || item.Type == ItemTypeCustomToolCall ||
			item.Type == ItemTypeApplyPatchCall || item.Type == ItemTypeReasoning || item.Type == ItemTypeWebSearchCall

		if !isAssistantItem {
			i++
			continue
		}

		var calls []toolItemRef
		seenCallIDs := make(map[string]bool)
		aStart := i
		for aStart < len(items) {
			if items[aStart].Type == ItemTypeAdditionalTools {
				aStart++
				continue
			}
			it := items[aStart]
			kind := ""
			switch it.Type {
			case ItemTypeFunctionCall:
				kind = "function"
			case ItemTypeCustomToolCall:
				kind = "custom"
			case ItemTypeApplyPatchCall:
				kind = "apply_patch"
			case ItemTypeWebSearchCall:
			case ItemTypeReasoning:
			case "", ItemTypeMessage:
				if it.Role != RoleAssistant {
					kind = "stop"
				}
			default:
				kind = "stop"
			}
			if kind == "stop" {
				break
			}
			if kind != "" {
				if kind == "apply_patch" && it.CallID == "" {
					return nil, nil, nil, nil, fmt.Errorf("responses: input[%d]: apply_patch tool call requires nonempty call_id (INV-3)", aStart)
				}
				if seenCallIDs[it.CallID] {
					return nil, nil, nil, nil, fmt.Errorf("responses: input[%d]: duplicate call_id %q in turn (INV-3)", aStart, it.CallID)
				}
				seenCallIDs[it.CallID] = true
				calls = append(calls, toolItemRef{it.CallID, kind, aStart})
			}
			aStart++
		}

		var results []toolItemRef
		oStart := aStart
		for oStart < len(items) {
			if items[oStart].Type == ItemTypeAdditionalTools {
				oStart++
				continue
			}
			it := items[oStart]
			matchedKind := ""
			switch it.Type {
			case ItemTypeFunctionCallOutput:
				matchedKind = "function"
			case ItemTypeCustomToolCallOutput:
				matchedKind = "custom"
			case ItemTypeApplyPatchCallOutput:
				matchedKind = "apply_patch"
			default:
			}
			if matchedKind == "" {
				break
			}
			if matchedKind == "apply_patch" && it.CallID == "" {
				return nil, nil, nil, nil, fmt.Errorf("responses: input[%d]: apply_patch tool result requires nonempty call_id (INV-3)", oStart)
			}
			results = append(results, toolItemRef{it.CallID, matchedKind, oStart})
			oStart++
		}

		hasApplyPatch := false
		for _, c := range calls {
			if c.kind == "apply_patch" {
				hasApplyPatch = true
				break
			}
		}
		for _, r := range results {
			if r.kind == "apply_patch" {
				hasApplyPatch = true
				break
			}
		}

		if hasApplyPatch {
			if len(calls) != len(results) {
				return nil, nil, nil, nil, fmt.Errorf("responses: tool calls count (%d) and results count (%d) mismatch (INV-3)", len(calls), len(results))
			}
			for k := range calls {
				if calls[k].callID != results[k].callID || calls[k].kind != results[k].kind {
					return nil, nil, nil, nil, fmt.Errorf("responses: tool result identity/type/order mismatch (INV-3)")
				}
			}
			for k := range calls {
				if calls[k].kind != "apply_patch" {
					continue
				}
				cIdx := calls[k].index
				oIdx := results[k].index
				cItem := items[cIdx]
				oItem := items[oIdx]

				op, opLoss, err := decodeApplyPatchOperation(cItem.Operation, fmt.Sprintf("input[%d]", cIdx))
				if err != nil {
					return nil, nil, nil, nil, err
				}
				cStatus, cStatusLoss, err := decodeApplyPatchCallStatus(cItem.Status, fmt.Sprintf("input[%d]", cIdx))
				if err != nil {
					return nil, nil, nil, nil, err
				}
				rStatus, rStatusLoss, err := decodeApplyPatchResultStatus(oItem.Status, fmt.Sprintf("input[%d]", oIdx))
				if err != nil {
					return nil, nil, nil, nil, err
				}
				outputStr, err := decodeApplyPatchResultOutput(oItem.Output, fmt.Sprintf("input[%d]", oIdx))
				if err != nil {
					return nil, nil, nil, nil, err
				}

				hasCallLoss := opLoss != nil || cStatusLoss != nil
				hasResLoss := rStatusLoss != nil

				if hasCallLoss || hasResLoss {
					dropped[cIdx] = true
					dropped[oIdx] = true
					if hasCallLoss {
						if opLoss != nil {
							losses = append(losses, *opLoss)
						}
						if cStatusLoss != nil {
							losses = append(losses, *cStatusLoss)
						}
					} else {
						losses = append(losses, loss(fmt.Sprintf("input[%d]", cIdx), "type", ir.LossUnsupportedSemantic, "paired apply_patch result has unsupported semantic"))
					}
					if hasResLoss {
						losses = append(losses, *rStatusLoss)
					} else {
						losses = append(losses, loss(fmt.Sprintf("input[%d]", oIdx), "type", ir.LossUnsupportedSemantic, "paired apply_patch call has unsupported semantic"))
					}
				} else {
					decodedCalls[cIdx] = ir.ApplyPatchToolUseBlock{
						ID:        cItem.CallID,
						Status:    cStatus,
						Operation: op,
					}
					decodedResults[oIdx] = ir.ApplyPatchToolResultBlock{
						ToolUseID: oItem.CallID,
						Status:    rStatus,
						Output:    outputStr,
					}
				}
			}
		}

		i = oStart
	}

	return decodedCalls, decodedResults, dropped, losses, nil
}

func decodeTextFormat(raw any) (*ir.ResponseFormat, []ir.Loss, error) {
	if raw == nil {
		return nil, nil, nil
	}
	var wire TextFormatWire
	switch v := raw.(type) {
	case *TextFormatWire:
		if v == nil {
			return nil, nil, nil
		}
		wire = *v
	case TextFormatWire:
		wire = v
	case json.RawMessage:
		if err := json.Unmarshal(v, &wire); err != nil {
			return nil, nil, fmt.Errorf("responses: text.format: %w", err)
		}
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("responses: text.format: %w", err)
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			return nil, nil, fmt.Errorf("responses: text.format: %w", err)
		}
	}

	switch wire.Type {
	case ir.ResponseFormatText:
		return &ir.ResponseFormat{Type: ir.ResponseFormatText}, nil, nil
	case ir.ResponseFormatJSONObject:
		return &ir.ResponseFormat{Type: ir.ResponseFormatJSONObject}, nil, nil
	case ir.ResponseFormatJSONSchema:
		if wire.Name == "" {
			return nil, nil, fmt.Errorf("responses: text.format of type json_schema requires non-empty name")
		}
		if len(wire.Schema) == 0 {
			return nil, nil, fmt.Errorf("responses: text.format of type json_schema requires schema")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(wire.Schema, &obj); err != nil || obj == nil {
			return nil, nil, fmt.Errorf("responses: text.format schema must be a JSON object")
		}
		return &ir.ResponseFormat{
			Type:        ir.ResponseFormatJSONSchema,
			Name:        wire.Name,
			Description: wire.Description,
			Schema:      wire.Schema,
			Strict:      wire.Strict,
		}, nil, nil
	case "":
		return nil, nil, fmt.Errorf("responses: text.format requires non-empty type")
	default:
		return nil, []ir.Loss{
			loss("text.format.type", "type", ir.LossUnmappedValue,
				fmt.Sprintf("unknown text.format type %q", wire.Type)),
		}, nil
	}
}

func decodeReasoningSummary(parts []OutputContent, path string) ([]ir.Block, []ir.Loss) {
	var blocks []ir.Block
	var losses []ir.Loss
	for i, part := range parts {
		partPath := fmt.Sprintf("%s[%d]", path, i)
		if part.Type != PartTypeOutputText && part.Type != PartTypeSummaryText {
			losses = append(losses, loss(partPath, "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses reasoning summary type %q has no IR equivalent", part.Type)))
			continue
		}
		if len(part.Annotations) > 0 {
			losses = append(losses, loss(partPath+".annotations", "annotations", ir.LossUnmappedField,
				"Responses reasoning summary annotations have no IR equivalent."))
		}
		blocks = append(blocks, ir.ThinkingBlock{Thinking: part.Text})
	}
	return blocks, losses
}

// decodeAssistantRun converts a maximal run of assistant message items and
// function_call items into one IR assistant message (N-R-5): the text blocks
// first (in document order), then the ToolUseBlocks, regardless of how the
// wire interleaved message items and function_call items.
func decodeAssistantRun(items []InputItem, start int, decodedCalls map[int]ir.Block, dropped map[int]bool, req *ir.Request) (*ir.Message, int, []ir.Loss, error) {
	var thinkings []ir.Block
	var texts []ir.Block
	var calls []ir.Block
	var losses []ir.Loss
	var thinkingOrigins, textOrigins, callOrigins []int
	var markers []additionalToolsMarker
	i := start
	for ; i < len(items); i++ {
		item := items[i]
		if item.Type == ItemTypeAdditionalTools {
			group, groupLosses, err := decodeAdditionalTools(item, i, len(req.Messages), -1)
			if err != nil {
				return nil, 0, nil, err
			}
			losses = append(losses, groupLosses...)
			markers = append(markers, additionalToolsMarker{index: i, group: group})
			continue
		}
		if item.Type == ItemTypeApplyPatchCall {
			if dropped[i] {
				continue
			}
			if block, ok := decodedCalls[i]; ok {
				calls = append(calls, block)
				callOrigins = append(callOrigins, i)
				continue
			}
			return nil, 0, nil, fmt.Errorf("responses: input[%d]: unpaired apply_patch_call (INV-3)", i)
		}
		if item.Type == ItemTypeCustomToolCall {
			finalName := item.Name
			if item.Namespace != "" && !strings.HasPrefix(finalName, item.Namespace+".") {
				finalName = item.Namespace + "." + finalName
			}
			call, err := decodeCustomCall(item.CallID, finalName, item.Input)
			if err != nil {
				return nil, 0, nil, err
			}
			calls = append(calls, call)
			callOrigins = append(callOrigins, i)
			continue
		}
		if item.Type == ItemTypeFunctionCall {
			input, err := wrapToolArguments(item.Arguments)
			if err != nil {
				return nil, 0, nil, fmt.Errorf("responses: input[%d].arguments: %w", i, err)
			}
			finalName := item.Name
			if item.Namespace != "" && !strings.HasPrefix(finalName, item.Namespace+".") {
				finalName = item.Namespace + "." + finalName
			}
			calls = append(calls, ir.ToolUseBlock{ID: item.CallID, Name: finalName, Input: input})
			callOrigins = append(callOrigins, i)
			continue
		}
		if item.Type == ItemTypeWebSearchCall {
			block, callLosses, err := decodeWebSearchCall(item.ID, item.Status, item.Action, item.Extra, fmt.Sprintf("input[%d]", i))
			if err != nil {
				return nil, 0, nil, err
			}
			losses = append(losses, callLosses...)
			calls = append(calls, block)
			callOrigins = append(callOrigins, i)
			continue
		}
		if item.Type == ItemTypeReasoning {
			blocks, summaryLosses := decodeReasoningSummary(item.Summary, fmt.Sprintf("input[%d].summary", i))
			thinkings = append(thinkings, blocks...)
			for range blocks {
				thinkingOrigins = append(thinkingOrigins, i)
			}
			losses = append(losses, summaryLosses...)
			contentParts, contentErr := inputReasoningContent(item)
			if contentErr != nil {
				return nil, 0, nil, fmt.Errorf("responses: input[%d]: %w", i, contentErr)
			}
			contentBlocks, contentLosses := decodeReasoningContent(contentParts, fmt.Sprintf("input[%d].content", i))
			thinkings = append(thinkings, contentBlocks...)
			for range contentBlocks {
				thinkingOrigins = append(thinkingOrigins, i)
			}
			losses = append(losses, contentLosses...)
			if item.EncryptedContent != "" {
				thinkings = append(thinkings, ir.EncryptedContentBlock{Data: item.EncryptedContent})
				thinkingOrigins = append(thinkingOrigins, i)
			}
			continue
		}
		if item.Type != "" && item.Type != ItemTypeMessage {
			break
		}
		if item.Role != RoleAssistant {
			break
		}
		phase, phaseLosses := decodeMessagePhase(item.Phase, fmt.Sprintf("input[%d]", i))
		losses = append(losses, phaseLosses...)
		content, contentLosses, err := decodeItemContent(item.Content, fmt.Sprintf("input[%d].content", i), false)
		if err != nil {
			return nil, 0, nil, err
		}
		if phase != "" && !applyPhaseToBlocks(content, phase) {
			losses = append(losses, messagePhaseNoCarrierLoss(fmt.Sprintf("input[%d]", i)))
		}
		losses = append(losses, contentLosses...)
		texts = append(texts, content...)
		for range content {
			textOrigins = append(textOrigins, i)
		}
	}
	blocks := make([]ir.Block, 0, len(thinkings)+len(texts)+len(calls))
	blocks = append(blocks, thinkings...)
	blocks = append(blocks, texts...)
	blocks = append(blocks, calls...)
	origins := append(append(thinkingOrigins, textOrigins...), callOrigins...)
	appendAdditionalMarkers(req, markers, origins)
	if len(blocks) == 0 {
		return nil, i, losses, nil
	}
	return &ir.Message{Role: ir.RoleAssistant, Content: blocks}, i, losses, nil
}

// decodeOutputRun converts a maximal run of consecutive function_call_output
// items into one IR user message of ToolResultBlocks (N-R-6, INV-4).
func decodeOutputRun(items []InputItem, start int, decodedResults map[int]ir.Block, dropped map[int]bool, req *ir.Request) (*ir.Message, int, []ir.Loss, error) {
	content := make([]ir.Block, 0)
	var losses []ir.Loss
	var origins []int
	var markers []additionalToolsMarker
	i := start
	for ; i < len(items); i++ {
		item := items[i]
		if item.Type == ItemTypeAdditionalTools {
			group, groupLosses, err := decodeAdditionalTools(item, i, len(req.Messages), -1)
			if err != nil {
				return nil, 0, nil, err
			}
			losses = append(losses, groupLosses...)
			markers = append(markers, additionalToolsMarker{index: i, group: group})
			continue
		}
		if item.Type == ItemTypeApplyPatchCallOutput {
			if dropped[i] {
				continue
			}
			if block, ok := decodedResults[i]; ok {
				content = append(content, block)
				origins = append(origins, i)
				continue
			}
			return nil, 0, nil, fmt.Errorf("responses: input[%d]: unpaired apply_patch_call_output (INV-3)", i)
		}
		if item.Type == ItemTypeCustomToolCallOutput {
			if item.CallID == "" {
				return nil, 0, nil, fmt.Errorf("responses: custom result requires call_id")
			}
			output, partLosses, err := decodeCustomOutput(item.Output, fmt.Sprintf("input[%d].output", i))
			if err != nil {
				return nil, 0, nil, err
			}
			losses = append(losses, partLosses...)
			content = append(content, ir.CustomToolResultBlock{ToolUseID: item.CallID, Output: output})
			origins = append(origins, i)
			continue
		}
		if item.Type != ItemTypeFunctionCallOutput {
			break
		}
		switch value := item.Output.(type) {
		case string:
			content = append(content, ir.ToolResultBlock{ToolUseID: item.CallID, Content: []ir.Block{ir.TextBlock{Text: value}}})
		default:
			blocks, partLosses, err := decodeFunctionOutputParts(value, fmt.Sprintf("input[%d].output", i))
			if err != nil {
				return nil, 0, nil, err
			}
			losses = append(losses, partLosses...)
			content = append(content, ir.ToolResultBlock{ToolUseID: item.CallID, Content: blocks})
		}
		origins = append(origins, i)
	}
	appendAdditionalMarkers(req, markers, origins)
	if len(content) == 0 {
		return nil, i, losses, nil
	}
	return &ir.Message{Role: ir.RoleUser, Content: content}, i, losses, nil
}

// decodeToolChoice maps the Responses tool_choice forms to the IR modes
// (N-R-9): required and IR mode any are equivalent, loss-free both ways.
func decodeToolChoice(value any) (*ir.ToolChoice, []ir.Loss) {
	if value == nil {
		return nil, nil
	}
	if choice, ok := value.(string); ok {
		switch choice {
		case ToolChoiceAuto, ToolChoiceNone:
			return &ir.ToolChoice{Mode: choice}, nil
		case ToolChoiceRequired:
			return &ir.ToolChoice{Mode: ir.ToolChoiceAny}, nil
		default:
			return nil, []ir.Loss{loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses tool_choice %q has no IR equivalent", choice))}
		}
	}
	var kind, name, namespace string
	switch choice := value.(type) {
	case ToolChoiceWire:
		kind, name, namespace = choice.Type, choice.Name, choice.Namespace
	case *ToolChoiceWire:
		if choice == nil {
			return nil, nil
		}
		kind, name, namespace = choice.Type, choice.Name, choice.Namespace
	case map[string]any:
		kind, _ = choice["type"].(string)
		name, _ = choice["name"].(string)
		namespace, _ = choice["namespace"].(string)
	default:
		return nil, []ir.Loss{loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic,
			"Responses tool_choice has no IR equivalent")}
	}
	if namespace != "" && !strings.HasPrefix(name, namespace+".") {
		name = namespace + "." + name
	}
	if kind == ToolTypeApplyPatch {
		return &ir.ToolChoice{Mode: ir.ToolChoiceTool, ToolType: ir.ToolTypeApplyPatch}, nil
	}
	if kind == ToolTypeCustom && name != "" {
		return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: name, ToolType: ir.ToolTypeCustom}, nil
	}
	if kind == ToolTypeFunction && name != "" {
		return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: name}, nil
	}
	return nil, []ir.Loss{loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic,
		"only named function Responses tool_choice values are supported")}
}

// encodeToolChoice renders the IR tool-choice modes in Responses form
// (N-R-9).
func encodeToolChoice(choice *ir.ToolChoice) (any, *ir.Loss) {
	if choice == nil {
		return nil, nil
	}
	switch choice.Mode {
	case ir.ToolChoiceAuto, ir.ToolChoiceNone:
		return choice.Mode, nil
	case ir.ToolChoiceAny:
		return ToolChoiceRequired, nil
	case ir.ToolChoiceTool:
		if choice.ToolType == ir.ToolTypeApplyPatch {
			return ToolChoiceWire{Type: ToolTypeApplyPatch}, nil
		}
		if choice.Name == "" {
			return nil, ptrLoss(loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic,
				"IR named tool choice has no function name"))
		}
		kind := ToolTypeFunction
		if choice.ToolType == ir.ToolTypeCustom {
			kind = ToolTypeCustom
		}
		dotIdx := strings.Index(choice.Name, ".")
		if dotIdx > 0 {
			return ToolChoiceWire{
				Type:      kind,
				Namespace: choice.Name[:dotIdx],
				Name:      choice.Name[dotIdx+1:],
			}, nil
		}
		return ToolChoiceWire{Type: kind, Name: choice.Name}, nil
	default:
		return nil, ptrLoss(loss("tool_choice", "tool_choice", ir.LossUnsupportedSemantic,
			fmt.Sprintf("IR tool_choice mode %q has no Responses equivalent", choice.Mode)))
	}
}

// decodeTerminal derives the non-document terminal companion of a Responses
// response for the explicit entries (spec/11 N-R-11 extension). The decoded
// stop reason is authoritative, so a completed response that retained a
// function call is requires_action and a refusal block is refusal.
func decodeTerminal(wire *Response, stop ir.StopReason) *ir.Terminal {
	switch stop {
	case ir.StopRefusal:
		return &ir.Terminal{Category: ir.TerminalRefusal, Native: "refusal"}
	case ir.StopToolUse:
		return &ir.Terminal{Category: ir.TerminalRequiresAction, Native: wire.Status}
	case ir.StopMaxTokens:
		return &ir.Terminal{Category: ir.TerminalIncomplete, Native: "max_output_tokens"}
	case ir.StopEndTurn, ir.StopSequence:
		return &ir.Terminal{Category: ir.TerminalCompleted, Native: wire.Status}
	case ir.StopOther:
		if wire.Error != nil {
			return &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
		}
		switch wire.Status {
		case StatusFailed:
			return &ir.Terminal{Category: ir.TerminalFailed, Native: "failed"}
		case StatusIncomplete:
			terminal := &ir.Terminal{Category: ir.TerminalIncomplete}
			if wire.IncompleteDetails != nil {
				switch wire.IncompleteDetails.Reason {
				case IncompleteReasonMaxOutputTokens, IncompleteReasonContentFilter:
					terminal.Native = wire.IncompleteDetails.Reason
				}
			}
			return terminal
		}
	}
	return nil
}

// DecodeResponseWithTerminal is DecodeResponse with the native terminal
// companion (spec/11 N-R-11). The IR response and its losses are unchanged;
// the companion is additive.
func DecodeResponseWithTerminal(wire *Response, opts ...Option) (*ir.Response, *ir.Terminal, []ir.Loss, error) {
	resp, losses, err := DecodeResponse(wire, opts...)
	if err != nil {
		return nil, nil, nil, err
	}
	// A refusal signal takes priority over the envelope status when choosing
	// the companion category (spec/11). The default stop projection keeps a
	// failed or incomplete status at StopOther, so lift refusal content to
	// StopRefusal for the companion only; the streaming decoder applies the
	// same override (and also requires an absent error object).
	terminalStop := resp.StopReason
	if wire.Error == nil && hasRefusalContent(resp) {
		switch wire.Status {
		case StatusCompleted, StatusIncomplete, StatusFailed:
			// The explicit entry must return a stop reason that agrees with
			// the refusal companion (spec/01 §4.1); a default entry keeps its
			// old projection.
			resp.StopReason = ir.StopRefusal
			terminalStop = ir.StopRefusal
		}
	}
	return resp, decodeTerminal(wire, terminalStop), losses, nil
}

// hasRefusalContent reports whether the decoded IR response retained a refusal
// block. A refusal block comes either from a refusal content part or from an
// error object whose code is "refusal" (decode.go), and both are refusal
// signals for the companion.
func hasRefusalContent(resp *ir.Response) bool {
	for _, b := range resp.Content {
		if _, ok := b.(ir.RefusalBlock); ok {
			return true
		}
	}
	return false
}

// DecodeResponse converts a Responses wire response to the IR (face -> IR).
// Envelope fields (object, item ids/status) are exempt from losses
// (vectors/README.md loss conventions); usage.total_tokens is derived.
func DecodeResponse(wire *Response, opts ...Option) (*ir.Response, []ir.Loss, error) {
	if wire == nil {
		return nil, nil, fmt.Errorf("responses: nil response")
	}
	var losses []ir.Loss
	var thinkings []ir.Block
	var compactions []ir.Block
	var texts []ir.Block
	var calls []ir.Block
	hasToolUse := false
	for i, item := range wire.Output {
		switch item.Type {
		case ItemTypeApplyPatchCall:
			if item.ID == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].id is required", i)
			}
			if item.CallID == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].call_id is required", i)
			}
			status, statusLoss, err := decodeApplyPatchCallStatus(item.Status, fmt.Sprintf("output[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			if statusLoss != nil {
				losses = append(losses, *statusLoss)
				continue
			}
			op, opLoss, err := decodeApplyPatchOperation(item.Operation, fmt.Sprintf("output[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			if opLoss != nil {
				losses = append(losses, *opLoss)
				continue
			}
			calls = append(calls, ir.ApplyPatchToolUseBlock{
				ID:        item.CallID,
				Status:    status,
				Operation: op,
			})
			hasToolUse = true
		case ItemTypeApplyPatchCallOutput:
			if item.ID == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].id is required", i)
			}
			if item.CallID == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].call_id is required", i)
			}
			status, statusLoss, err := decodeApplyPatchResultStatus(item.Status, fmt.Sprintf("output[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			if statusLoss != nil {
				losses = append(losses, *statusLoss)
				continue
			}
			outputStr, err := decodeApplyPatchResultOutput(item.Output, fmt.Sprintf("output[%d]", i))
			if err != nil {
				return nil, nil, err
			}
			calls = append(calls, ir.ApplyPatchToolResultBlock{
				ToolUseID: item.CallID,
				Status:    status,
				Output:    outputStr,
			})
		case ItemTypeCustomToolCall:
			finalName := item.Name
			if item.Namespace != "" && !strings.HasPrefix(finalName, item.Namespace+".") {
				finalName = item.Namespace + "." + finalName
			}
			call, err := decodeCustomCall(item.CallID, finalName, item.Input)
			if err != nil {
				return nil, nil, err
			}
			calls = append(calls, call)
			hasToolUse = true
		case ItemTypeCustomToolCallOutput:
			if item.CallID == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].call_id is required", i)
			}
			output, partLosses, err := decodeResponseCustomOutput(item.Output, fmt.Sprintf("output[%d].output", i))
			if err != nil {
				return nil, nil, err
			}
			losses = append(losses, partLosses...)
			calls = append(calls, ir.CustomToolResultBlock{ToolUseID: item.CallID, Output: output})
		case ItemTypeReasoning:
			if len(item.Summary) == 0 && len(item.Content) == 0 {
				if item.EncryptedContent == "" {
					losses = append(losses, loss(
						fmt.Sprintf("output[%d]", i), "type", ir.LossUnsupportedSemantic,
						"Responses reasoning output item with empty summary carries no convertible content",
					))
				}
			} else {
				if len(item.Summary) > 0 {
					blocks, summaryLosses := decodeReasoningSummary(item.Summary, fmt.Sprintf("output[%d].summary", i))
					thinkings = append(thinkings, blocks...)
					losses = append(losses, summaryLosses...)
				}
				if len(item.Content) > 0 {
					blocks, contentLosses := decodeReasoningContent(item.Content, fmt.Sprintf("output[%d].content", i))
					thinkings = append(thinkings, blocks...)
					losses = append(losses, contentLosses...)
				}
			}
			if item.EncryptedContent != "" {
				thinkings = append(thinkings, ir.EncryptedContentBlock{Data: item.EncryptedContent})
			}
		case ItemTypeMessage:
			phase, phaseLosses := decodeMessagePhase(item.Phase, fmt.Sprintf("output[%d]", i))
			losses = append(losses, phaseLosses...)
			phaseApplied := false
			for j, part := range item.Content {
				if part.Type == "refusal" {
					texts = append(texts, ir.RefusalBlock{Refusal: part.Refusal, Phase: phase})
					if phase != "" {
						phaseApplied = true
					}
					continue
				}
				if part.Type != PartTypeOutputText {
					losses = append(losses, loss(
						fmt.Sprintf("output[%d].content[%d]", i, j), "type", ir.LossUnsupportedSemantic,
						fmt.Sprintf("Responses output content type %q has no IR equivalent", part.Type),
					))
					continue
				}
				if phase != "" {
					phaseApplied = true
				}
				cites, err := decodeResponsesAnnotations(part.Annotations, fmt.Sprintf("output[%d].content[%d].annotations", i, j))
				if err != nil {
					return nil, nil, err
				}
				block := ir.TextBlock{Text: part.Text, Citations: cites, Phase: phase}
				if len(part.Logprobs) > 0 && string(part.Logprobs) != "null" {
					canonical, err := canonicalizeOpaqueJSON(part.Logprobs)
					if err != nil {
						return nil, nil, fmt.Errorf("responses: output[%d].content[%d].logprobs: %w", i, j, err)
					}
					block.Logprobs = canonical
				}
				texts = append(texts, block)
			}
			if phase != "" && !phaseApplied {
				losses = append(losses, messagePhaseNoCarrierLoss(fmt.Sprintf("output[%d]", i)))
			}
		case ItemTypeWebSearchCall:
			block, callLosses, err := decodeWebSearchCall(item.ID, item.Status, item.Action, item.Extra, fmt.Sprintf("output[%d]", i))
			{
				if err != nil {
					return nil, nil, err
				}
				losses = append(losses, callLosses...)
				calls = append(calls, block)
			}
		case ItemTypeFunctionCall:
			input, err := wrapToolArguments(item.Arguments)
			if err != nil {
				return nil, nil, fmt.Errorf("responses: output[%d].arguments: %w", i, err)
			}
			finalName := item.Name
			if item.Namespace != "" && !strings.HasPrefix(finalName, item.Namespace+".") {
				finalName = item.Namespace + "." + finalName
			}
			calls = append(calls, ir.ToolUseBlock{ID: item.CallID, Name: finalName, Input: input})
			hasToolUse = true
		case ItemTypeCompaction:
			if item.EncryptedContent == "" {
				return nil, nil, fmt.Errorf("responses: output[%d].encrypted_content is required", i)
			}
			compactions = append(compactions, ir.CompactionItemBlock{
				EncryptedContent: item.EncryptedContent, ID: item.ID, CreatedBy: item.CreatedBy,
			})
		default:
			losses = append(losses, loss(
				fmt.Sprintf("output[%d]", i), "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses output item type %q has no IR equivalent", item.Type),
			))
		}
	}
	stop, stopLosses, err := decodeStatus(wire, hasToolUse, "")
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, stopLosses...)
	o := newOptions(opts...)
	// N-R-5: the IR content is ordered thinking blocks first, then text blocks,
	// then tool uses, regardless of how the wire interleaved the output items.
	content := make([]ir.Block, 0, len(compactions)+len(thinkings)+len(texts)+len(calls))
	content = append(content, compactions...)
	content = append(content, thinkings...)
	content = append(content, texts...)
	content = append(content, calls...)
	hasRefusal := false
	for _, b := range content {
		if _, ok := b.(ir.RefusalBlock); ok {
			hasRefusal = true
			if stop == ir.StopEndTurn {
				stop = ir.StopRefusal
			}
			break
		}
	}
	if !hasRefusal && stop == ir.StopRefusal && wire.Error != nil && wire.Error.Code == ErrorCodeRefusal && wire.Error.Message != "" {
		content = append(content, ir.RefusalBlock{Refusal: wire.Error.Message})
	}
	resp := &ir.Response{
		ID:         wire.ID,
		Model:      o.models.Map(wire.Model),
		Content:    content,
		StopReason: stop,
	}
	usage, err := decodeUsage(wire.Usage)
	if err != nil {
		return nil, nil, err
	}
	resp.Usage = usage
	return resp, losses, nil
}

// decodeStatus maps the Responses status/incomplete_details/error triple to
// the IR stop reason (N-R-11). prefix roots its losses at the enclosing object;
// a streaming terminal event passes "response." because its source document
// nests the response object.
func decodeStatus(wire *Response, hasToolUse bool, prefix string) (ir.StopReason, []ir.Loss, error) {
	if wire.Error != nil {
		if wire.Error.Code == ErrorCodeRefusal {
			return ir.StopRefusal, nil, nil
		}
		return ir.StopOther, []ir.Loss{loss(
			prefix+"error", "error", ir.LossUnsupportedSemantic,
			fmt.Sprintf("failed Responses response carries error %q: %s", wire.Error.Code, wire.Error.Message),
		)}, nil
	}
	switch wire.Status {
	case StatusCompleted:
		if hasToolUse {
			return ir.StopToolUse, nil, nil
		}
		return ir.StopEndTurn, nil, nil
	case StatusIncomplete:
		reason := ""
		if wire.IncompleteDetails != nil {
			reason = wire.IncompleteDetails.Reason
		}
		if reason == IncompleteReasonMaxOutputTokens {
			return ir.StopMaxTokens, nil, nil
		}
		return ir.StopOther, []ir.Loss{loss(
			prefix+"incomplete_details.reason", "reason", ir.LossUnmappedValue,
			fmt.Sprintf("Responses incomplete_details reason %q has no IR equivalent", reason),
		)}, nil
	case StatusFailed:
		return ir.StopOther, []ir.Loss{loss(
			prefix+"error", "error", ir.LossUnsupportedSemantic,
			"failed Responses response carries no error object",
		)}, nil
	default:
		return ir.StopOther, []ir.Loss{loss(
			prefix+"status", "status", ir.LossUnmappedValue,
			fmt.Sprintf("Responses status %q has no IR equivalent", wire.Status),
		)}, nil
	}
}

func responsesMetadata(v any) (map[string]string, error) {
	if v == nil {
		return nil, nil
	}
	if metadata, ok := v.(map[string]string); ok {
		if len(metadata) == 0 {
			return nil, nil
		}
		out := make(map[string]string, len(metadata))
		for key, value := range metadata {
			if key == "" {
				return nil, fmt.Errorf("responses: metadata key cannot be empty")
			}
			out[key] = value
		}
		return out, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("responses: metadata must be an object")
	}
	if len(obj) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if key == "" {
			return nil, fmt.Errorf("responses: metadata key cannot be empty")
		}
		value, ok := obj[key].(string)
		if !ok {
			return nil, fmt.Errorf("responses: metadata.%s must be a string", key)
		}
		out[key] = value
	}
	return out, nil
}

func decodeResponsesAnnotations(raw []json.RawMessage, path string) ([]ir.TextCitation, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []ir.TextCitation
	for k, ann := range raw {
		trimmed := bytes.TrimSpace(ann)
		if len(trimmed) == 0 {
			return nil, fmt.Errorf("responses: %s[%d]: annotation cannot be empty", path, k)
		}
		if trimmed[0] != '{' {
			return nil, fmt.Errorf("responses: %s[%d]: annotation must be an object", path, k)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("responses: %s[%d]: annotation must be an object: %w", path, k, err)
		}
		typeVal, ok := obj["type"]
		if !ok {
			return nil, fmt.Errorf("responses: %s[%d]: annotation requires type field", path, k)
		}
		var typeStr string
		if err := json.Unmarshal(typeVal, &typeStr); err != nil || typeStr == "" {
			return nil, fmt.Errorf("responses: %s[%d]: annotation type must be a non-empty string", path, k)
		}
		keys := make([]string, 0, len(obj))
		for key := range obj {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		var buf bytes.Buffer
		buf.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(key)
			buf.Write(kb)
			buf.WriteByte(':')
			buf.Write(bytes.TrimSpace(obj[key]))
		}
		buf.WriteByte('}')

		out = append(out, ir.TextCitation{
			Source: ir.CitationSourceOpenAI,
			Value:  buf.String(),
		})
	}
	return out, nil
}
