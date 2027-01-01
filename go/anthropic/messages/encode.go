package messages

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// defaultMaxTokens is applied when an IR request carries no Params.MaxTokens
// and the Anthropic Messages API's required max_tokens must still be emitted.
// 4096 is the value the Anthropic docs recommend as the default maximum token
// count ("Set max_tokens", docs.claude.com; the docs' own examples use 4096).
const defaultMaxTokens = 4096

// EncodeRequest converts an IR request to an Anthropic Messages wire request
// (IR -> face). ir.System renders as the system block array; params map back
// to temperature/top_p/stop_sequences; max_tokens is required on the wire, so
// a missing Params.MaxTokens is filled with defaultMaxTokens and recorded as
// a degraded loss naming the default (spec/03 s3).
//
// Message content rendering follows the from-ir rendering defaults pinned by
// the seed vectors (vectors/README.md): the string shorthand is used only
// for a request whose entire conversation is a single message of a single
// text block and that carries no system prompt; every other request renders
// block arrays.
func EncodeRequest(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("anthropic: nil request")
	}
	if err := ir.ValidateToolChangeAvailability(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateToolStrict(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateNativeRequest(req); err != nil {
		return nil, nil, err
	}
	var losses []ir.Loss
	for i := range req.CompactionItems {
		losses = append(losses, ir.Loss{Path: fmt.Sprintf("compaction_items[%d]", i), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.CompactionItemLossDetail})
	}
	o := newOptions(opts...)
	gate, err := o.signatures.RequestGate(req, ir.SignatureOriginAnthropic, "anthropic")
	if err != nil {
		return nil, nil, err
	}
	out := &Request{Model: o.models.Map(req.Model)}
	encoded, metaLosses, err := encodeAnthropicMetadata(req.Metadata)
	if err != nil {
		return nil, nil, err
	}
	if encoded != nil || len(metaLosses) > 0 {
		out.Metadata = encoded
		losses = append(losses, metaLosses...)
	}
	if len(req.System) > 0 {
		blocks := make([]SystemBlockWire, 0, len(req.System))
		for i, s := range req.System {
			if s.Role == ir.SystemRoleDeveloper {
				losses = append(losses, ir.Loss{
					Path:   fmt.Sprintf("system[%d].role", i),
					Field:  "role",
					Reason: ir.LossDegraded,
					Detail: "developer instruction is carried as Anthropic system content; Anthropic has no developer role",
				})
			}
			sbw := SystemBlockWire{Type: BlockTypeText, Text: s.Text}
			if cc := getBlockCacheControl(s); len(cc) > 0 {
				sbw.CacheControl = cc
			}
			blocks = append(blocks, sbw)
			for sAnnIdx, ann := range s.Native {
				if ann.Source == ir.NativeSourceOpenAI && ann.Kind == ir.NativeKindPromptCacheBreakpoint {
					if len(sbw.CacheControl) == 0 {
						sbw.CacheControl = json.RawMessage(ir.EphemeralCacheControlWire)
						blocks[len(blocks)-1] = sbw
					}
					losses = append(losses, ir.BreakpointTranslationLosses(ann.Value, fmt.Sprintf("system[%d].native[%d]", i, sAnnIdx))...)
				}
			}
		}
		out.System = blocks
	}

	for i, tool := range req.Tools {
		for tAnnIdx, ann := range tool.Native {
			if ann.Source != ir.NativeSourceAnthropic && ann.Kind != ir.NativeKindDeferLoading {
				if ann.Omission != nil {
					losses = append(losses, ir.Loss{
						Path:   fmt.Sprintf("tools[%d].native[%d]", i, tAnnIdx),
						Field:  ann.Omission.Field,
						Reason: ann.Omission.Reason,
						Detail: ann.Omission.Detail,
					})
				} else {
					losses = append(losses, ir.Loss{
						Path:   fmt.Sprintf("tools[%d].native[%d]", i, tAnnIdx),
						Field:  "source",
						Reason: ir.LossUnsupportedSemantic,
						Detail: fmt.Sprintf("unsupported native option source %q", ann.Source),
					})
				}
			}
		}
		if tool.Type == ir.ToolTypeNative {
			if tool.Source != "anthropic" {
				losses = append(losses, ir.NativeToolLoss(tool, fmt.Sprintf("tools[%d]", i)))
				continue
			}
			if err := ir.ValidateNativeTool(tool); err != nil {
				return nil, nil, err
			}
			tw := ToolWire{
				Type: tool.Type,
				Name: tool.Name,
				Raw:  json.RawMessage(tool.Definition),
			}
			out.Tools = append(out.Tools, tw)
			continue
		}
		if tool.Type == ir.ToolTypeCustom {
			if tool.Format != nil && tool.Format.Type == "grammar" {
				losses = append(losses, ir.Loss{
					Path:   fmt.Sprintf("tools[%d].format", i),
					Field:  "format",
					Reason: ir.LossUnsupportedSemantic,
					Detail: "Anthropic Messages structured tool wrapper cannot represent custom tool format constraints",
				})
			}
			schema := json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`)
			tw := ToolWire{
				Name:        tool.Name,
				Description: tool.Description,
				InputSchema: schema,
			}
			if cc := getBlockCacheControl(tool); len(cc) > 0 {
				tw.CacheControl = cc
			}
			if dl := getToolDeferLoading(tool); dl != nil {
				tw.DeferLoading = dl
			}
			if es := getToolEagerInputStreaming(tool); es != nil {
				tw.EagerInputStreaming = es
			}
			if len(tw.CacheControl) > 0 && tw.DeferLoading != nil && *tw.DeferLoading {
				return nil, nil, fmt.Errorf("anthropic: tools[%d]: cannot specify both defer_loading and cache_control", i)
			}
			out.Tools = append(out.Tools, tw)
			continue
		}
		if tool.Type == ir.ToolTypeApplyPatch {
			losses = append(losses, ir.Loss{Path: fmt.Sprintf("tools[%d]", i), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "apply_patch tools have no equivalent in Anthropic Messages"})
			continue
		}
		if err := requireJSONObject(tool.InputSchema, fmt.Sprintf("tools[%d].input_schema", i)); err != nil {
			return nil, nil, err
		}
		tw := ToolWire{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
			Strict:      tool.Strict,
		}
		if cc := getBlockCacheControl(tool); len(cc) > 0 {
			tw.CacheControl = cc
		}
		if dl := getToolDeferLoading(tool); dl != nil {
			tw.DeferLoading = dl
		}
		if es := getToolEagerInputStreaming(tool); es != nil {
			tw.EagerInputStreaming = es
		}
		if len(tw.CacheControl) > 0 && tw.DeferLoading != nil && *tw.DeferLoading {
			return nil, nil, fmt.Errorf("anthropic: tools[%d]: cannot specify both defer_loading and cache_control", i)
		}
		out.Tools = append(out.Tools, tw)
	}
	choice, choiceLosses, err := encodeToolChoice(req.ToolChoice, req, out.Tools)
	if err != nil {
		return nil, nil, err
	}
	out.ToolChoice = choice
	losses = append(losses, choiceLosses...)
	if req.ToolChoice != nil && req.ToolChoice.Mode == ir.ToolChoiceAny && len(req.Tools) > 0 && len(out.Tools) == 0 {
		out.ToolChoice = nil
		losses = append(losses, ir.Loss{Path: "tool_choice", Field: "tool_choice", Reason: ir.LossUnsupportedSemantic, Detail: "all tool declarations were dropped"})
	}
	if len(out.Tools) == 0 {
		out.Tools = nil
	}

	shorthand := len(req.System) == 0 && len(req.Messages) == 1 &&
		len(req.Messages[0].Content) == 1
	if shorthand {
		if tb, isText := req.Messages[0].Content[0].(ir.TextBlock); isText {
			shorthand = len(tb.Native) == 0 && len(tb.Citations) == 0
		} else {
			shorthand = false
		}
	}
	for i, m := range req.Messages {
		groupLosses, err := appendToolChangeGroups(out, req, i)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, groupLosses...)
		var role string
		for j, block := range m.Content {
			if _, ok := block.(ir.CompactionBlock); ok && (i != 0 || j != 0) {
				return nil, nil, fmt.Errorf("anthropic: messages[%d].content[%d]: compaction must be the first conversation block", i, j)
			}
		}
		switch m.Role {
		case ir.RoleUser:
			role = RoleUser
			for j, b := range m.Content {
				switch blk := b.(type) {
				case ir.RedactedThinkingBlock:
					return nil, nil, fmt.Errorf("anthropic: messages[%d].content[%d]: redacted_thinking is not permitted in user messages", i, j)
				case ir.TextBlock:
					if len(blk.Citations) > 0 {
						return nil, nil, fmt.Errorf("anthropic: messages[%d].content[%d].citations: citations are not permitted on user text blocks", i, j)
					}
				}
			}
		case ir.RoleAssistant:
			role = RoleAssistant
		default:
			return nil, nil, fmt.Errorf("anthropic: messages[%d]: unknown role %q", i, m.Role)
		}
		blocks, blockLosses, err := encodeRequestBlocks(m.Content, i, gate)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, blockLosses...)
		if len(blocks) == 0 {
			blocks = nil
		}
		if shorthand && blocks != nil {
			out.Messages = append(out.Messages, Message{Role: role, Content: blocks[0].Text})
		} else if blocks == nil {
			out.Messages = append(out.Messages, Message{Role: role, Content: []map[string]string{{"type": "text", "text": ""}}})
		} else {
			out.Messages = append(out.Messages, Message{Role: role, Content: blocks})
		}
	}
	groupLosses, err := appendToolChangeGroups(out, req, len(req.Messages))
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, groupLosses...)

	if req.Params.MaxTokens != nil {
		out.MaxTokens = *req.Params.MaxTokens
	} else {
		out.MaxTokens = defaultMaxTokens
		losses = append(losses, ir.Loss{
			Path:   "params",
			Field:  "max_tokens",
			Reason: ir.LossDegraded,
			Detail: fmt.Sprintf("Anthropic Messages requires max_tokens; defaulting to %d", defaultMaxTokens),
		})
	}
	out.Temperature = req.Params.Temperature
	out.TopP = req.Params.TopP
	if req.Params.Logprobs != nil {
		losses = append(losses, ir.Loss{
			Path:   "params.logprobs",
			Field:  "logprobs",
			Reason: ir.LossUnmappedField,
			Detail: "Anthropic Messages has no log-probability sampling parameter",
		})
	}
	if req.Params.TopLogprobs != nil {
		losses = append(losses, ir.Loss{
			Path:   "params.top_logprobs",
			Field:  "top_logprobs",
			Reason: ir.LossUnmappedField,
			Detail: "Anthropic Messages has no log-probability sampling parameter",
		})
	}
	if req.Params.Verbosity != "" {
		losses = append(losses, ir.Loss{Path: "params.verbosity", Field: "verbosity", Reason: ir.LossUnmappedField})
	}
	if len(req.Params.StopSequences) > 0 {
		out.StopSequences = req.Params.StopSequences
	}
	natLosses, err := encodeRequestNative(req, out)
	if err != nil {
		return nil, nil, err
	}
	losses = append(losses, natLosses...)
	if rf := req.Params.ResponseFormat; rf != nil {
		if rf.Type == ir.ResponseFormatJSONSchema {
			var schema map[string]json.RawMessage
			if err := json.Unmarshal(rf.Schema, &schema); err != nil || schema == nil {
				return nil, nil, fmt.Errorf("anthropic: response format schema must be an object")
			}
			format := append(json.RawMessage(`{"type":"json_schema","schema":`), rf.Schema...)
			format = append(format, '}')
			if out.OutputConfig == nil {
				out.OutputConfig = &OutputConfigWire{}
			}
			out.OutputConfig.Format = format
			for _, field := range []struct {
				name string
				set  bool
			}{{"name", rf.Name != ""}, {"description", rf.Description != ""}, {"strict", rf.Strict != nil}} {
				if field.set {
					losses = append(losses, ir.Loss{Path: "params.response_format." + field.name, Field: field.name, Reason: ir.LossUnmappedField})
				}
			}
		} else {
			losses = append(losses, ir.Loss{Path: "params.response_format", Field: "response_format", Reason: ir.LossUnmappedField})
		}
	}
	return out, losses, nil
}

func encodeToolChoice(choice *ir.ToolChoice, req *ir.Request, outTools []ToolWire) (*ToolChoiceWire, []ir.Loss, error) {
	if choice == nil {
		return nil, nil, nil
	}
	var wire *ToolChoiceWire
	var losses []ir.Loss
	if choice.ToolType == ir.ToolTypeApplyPatch {
		return nil, []ir.Loss{{Path: "tool_choice", Field: "tool_choice", Reason: ir.LossUnsupportedSemantic, Detail: "apply_patch tool choice has no equivalent"}}, nil
	}
	if choice.ToolType == ir.ToolTypeCustom {
		wire = &ToolChoiceWire{Type: ToolChoiceTypeTool, Name: choice.Name}
	} else if choice.ToolType == ir.ToolTypeNative || (req != nil && ir.IsNativeToolChoice(req)) {
		found := false
		for _, t := range outTools {
			if t.Name == choice.Name {
				found = true
				break
			}
		}
		if !found {
			return nil, []ir.Loss{ir.NativeToolChoiceLoss(choice)}, nil
		}
		wire = &ToolChoiceWire{Type: ToolChoiceTypeTool, Name: choice.Name}
	} else {
		switch choice.Mode {
		case ir.ToolChoiceAuto:
			wire = &ToolChoiceWire{Type: ToolChoiceTypeAuto}
		case ir.ToolChoiceAny:
			wire = &ToolChoiceWire{Type: ToolChoiceTypeAny}
		case ir.ToolChoiceNone:
			wire = &ToolChoiceWire{Type: ToolChoiceTypeNone}
		case ir.ToolChoiceTool:
			if choice.Name == "" {
				return nil, nil, fmt.Errorf("anthropic: tool_choice.name is required for mode tool")
			}
			wire = &ToolChoiceWire{Type: ToolChoiceTypeTool, Name: choice.Name}
		default:
			return nil, []ir.Loss{{
				Path:   "tool_choice",
				Field:  "mode",
				Reason: ir.LossUnsupportedSemantic,
				Detail: fmt.Sprintf("IR tool_choice mode %q has no Anthropic equivalent", choice.Mode),
			}}, nil
		}
	}
	if wire != nil && choice.DisableParallel != nil {
		if choice.Mode == ir.ToolChoiceNone {
			losses = append(losses, ir.Loss{
				Path:   "tool_choice",
				Field:  "disable_parallel_tool_use",
				Reason: ir.LossUnsupportedSemantic,
				Detail: "Anthropic does not support disable_parallel_tool_use with tool_choice type none",
			})
		} else {
			wire.DisableParallelToolUse = *choice.DisableParallel
			wire.HasDisableParallelToolUse = true
		}
	}
	return wire, losses, nil
}

func encodeRequestBlocks(blocks []ir.Block, messageIndex int, gate *ir.SignatureGate) ([]BlockWire, []ir.Loss, error) {
	path := fmt.Sprintf("messages[%d].content", messageIndex)
	out := make([]BlockWire, 0, len(blocks))
	var losses []ir.Loss
	for i, block := range blocks {
		blockPath := fmt.Sprintf("%s[%d]", path, i)
		if err := ir.ValidateBlockStandardFields(block, blockPath); err != nil {
			return nil, nil, fmt.Errorf("anthropic: %w", err)
		}
		encoded, blockLosses, mapped, err := encodeRequestBlock(block, ir.RequestSignatureRef(messageIndex, i), gate)
		if err != nil {
			return nil, nil, err
		}
		if mapped {
			if cc := getBlockCacheControl(block); len(cc) > 0 {
				encoded.CacheControl = cc
			}
			out = append(out, encoded)
		}
		losses = append(losses, blockLosses...)
		for bAnnIdx, ann := range getBlockNative(block) {
			if ann.Source == ir.NativeSourceOpenAI && ann.Kind == ir.NativeKindPromptCacheBreakpoint {
				if mapped && len(out) > 0 && len(out[len(out)-1].CacheControl) == 0 {
					last := out[len(out)-1]
					last.CacheControl = json.RawMessage(ir.EphemeralCacheControlWire)
					out[len(out)-1] = last
				}
				losses = append(losses, ir.BreakpointTranslationLosses(ann.Value, fmt.Sprintf("%s[%d].native[%d]", path, i, bAnnIdx))...)
			}
		}
	}
	return out, losses, nil
}

func encodeRequestBlock(block ir.Block, ref ir.SignatureRef, gate *ir.SignatureGate) (BlockWire, []ir.Loss, bool, error) {
	path := ref.BlockPath()
	switch b := block.(type) {
	case ir.CompactionBlock:
		var losses []ir.Loss
		raw, err := encodeCompaction(b, path, &losses)
		if err != nil {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s: %w", path, err)
		}
		wire := BlockWire{Type: "compaction", rawChange: raw}
		for i, change := range b.ToolChanges {
			if change.Tool != nil && len(change.Tool.InputSchema) > 0 {
				if wire.rawSchemas == nil {
					wire.rawSchemas = make(map[int]json.RawMessage)
				}
				wire.rawSchemas[i] = change.Tool.InputSchema
			}
		}
		return wire, losses, true, nil
	case ir.TextBlock:
		bw := BlockWire{Type: BlockTypeText, Text: b.Text}
		var textLosses []ir.Loss
		if b.Signature != "" {
			textLosses = append(textLosses, partSignatureLoss(path+".signature"))
		}
		textLosses = append(textLosses, ir.PhaseOmissions(path+".phase", b.Phase)...)
		if len(b.Citations) > 0 {
			rawCites, citeLosses, err := encodeRequestCitations(b.Citations, path+".citations")
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			bw.Citations = rawCites
			return bw, append(textLosses, citeLosses...), true, nil
		}
		return bw, textLosses, true, nil
	case ir.EncryptedContentBlock:
		return BlockWire{}, []ir.Loss{{
			Path: path, Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.EncryptedContentLossDetail,
		}}, false, nil
	case ir.RedactedThinkingBlock:
		return BlockWire{Type: BlockTypeRedactedThinking, Data: b.Data}, nil, true, nil
	case ir.ThinkingBlock:
		var blockLosses []ir.Loss
		sig, rejected := gate.Resolve(ref, b, path)
		if rejected != nil {
			blockLosses = append(blockLosses, *rejected)
		} else if b.Signature == "" {
			blockLosses = append(blockLosses, ir.Loss{
				Path:   path,
				Field:  "signature",
				Reason: ir.LossDegraded,
				Detail: "unsigned thinking block; Anthropic may reject on replay",
			})
		}
		blockLosses = append(blockLosses, ir.ThinkingKindOmissions(path+".kind", b.Kind)...)
		return BlockWire{
			Type:      BlockTypeThinking,
			Thinking:  b.Thinking,
			Signature: sig,
		}, blockLosses, true, nil
	case ir.ImageBlock:
		return encodeImageBlock(b, path)
	case ir.AudioBlock:
		return BlockWire{}, []ir.Loss{{
			Path: path, Field: "type", Reason: ir.LossUnsupportedSemantic,
			Detail: "audio input has no representation on the target face",
		}}, false, nil
	case ir.DocumentBlock:
		return encodeDocumentBlock(b, path)
	case ir.ToolUseBlock:
		if b.ID == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.id is required", path)
		}
		if b.Name == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.name is required", path)
		}
		input, err := inputFromIRString(b.Input)
		if err != nil {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.input: %w", path, err)
		}
		if err := requireJSONObject(input, path+".input"); err != nil {
			return BlockWire{}, nil, false, err
		}
		var sigLosses []ir.Loss
		if b.Signature != "" {
			sigLosses = append(sigLosses, partSignatureLoss(path+".signature"))
		}
		return BlockWire{Type: BlockTypeToolUse, ID: b.ID, Name: b.Name, Input: input}, sigLosses, true, nil
	case ir.CustomToolUseBlock:
		if b.ID == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.id is required", path)
		}
		if b.Name == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.name is required", path)
		}
		var inputStr string
		if err := json.Unmarshal(b.Input, &inputStr); err != nil {
			inputStr = string(b.Input)
		}
		wrapped, _ := json.Marshal(map[string]string{"input": inputStr})
		return BlockWire{Type: BlockTypeToolUse, ID: b.ID, Name: b.Name, Input: wrapped}, nil, true, nil
	case ir.CustomToolResultBlock:
		if b.ToolUseID == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.tool_use_id is required", path)
		}
		if b.Output.Text != nil {
			return BlockWire{Type: BlockTypeToolResult, ToolUseID: b.ToolUseID, Content: *b.Output.Text, Status: b.Status}, nil, true, nil
		}
		content := make([]BlockWire, 0, len(b.Output.Content))
		var losses []ir.Loss
		for j, inner := range b.Output.Content {
			innerPath := fmt.Sprintf("%s.output[%d]", path, j)
			switch ib := inner.(type) {
			case ir.TextBlock:
				bw := BlockWire{Type: BlockTypeText, Text: ib.Text}
				if cc := getBlockCacheControl(ib); len(cc) > 0 {
					bw.CacheControl = cc
				}
				losses = append(losses, ir.PhaseOmissions(innerPath+".phase", ib.Phase)...)
				content = append(content, bw)
			case ir.ImageBlock:
				imgWire, imgLosses, ok, err := encodeImageBlock(ib, innerPath)
				if err != nil {
					return BlockWire{}, nil, false, err
				}
				losses = append(losses, imgLosses...)
				if ok {
					if cc := getBlockCacheControl(ib); len(cc) > 0 {
						imgWire.CacheControl = cc
					}
					content = append(content, imgWire)
				}
			case ir.AudioBlock:
				losses = append(losses, ir.Loss{
					Path: innerPath, Field: "type", Reason: ir.LossUnsupportedSemantic,
					Detail: "audio input has no representation on the target face",
				})
			default:
				losses = append(losses, unsupportedBlockLoss(innerPath, inner))
			}
		}
		res := BlockWire{Type: BlockTypeToolResult, ToolUseID: b.ToolUseID, Content: content, Status: b.Status}
		if cc := getBlockCacheControl(b); len(cc) > 0 {
			res.CacheControl = cc
		}
		return res, losses, true, nil
	case ir.ToolResultBlock:
		return encodeToolResultBlock(b, path)
	case ir.ToolReferenceBlock:
		if b.ToolName == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.tool_name is required", path)
		}
		bw := BlockWire{Type: BlockTypeToolReference, ToolName: b.ToolName}
		if cc := getBlockCacheControl(b); len(cc) > 0 {
			bw.CacheControl = cc
		}
		return bw, nil, true, nil
	case ir.ServerToolUseBlock:
		bw, err := encodeServerToolUseBlock(b, path)
		return bw, nil, err == nil, err
	case ir.WebSearchToolResultBlock:
		bw, err := encodeWebSearchToolResultBlock(b, path)
		return bw, nil, err == nil, err
	default:
		return BlockWire{}, []ir.Loss{unsupportedBlockLoss(path, block)}, false, nil
	}
}

// encodeServerToolUseBlock renders an IR server_tool_use history block. The
// Anthropic face only carries the web_search server tool; input is opaque
// canonical JSON text (INV-1) and caller is an optional opaque object.
func encodeServerToolUseBlock(b ir.ServerToolUseBlock, path string) (BlockWire, error) {
	if b.ID == "" {
		return BlockWire{}, fmt.Errorf("anthropic: %s.id is required", path)
	}
	if b.Name == "" {
		return BlockWire{}, fmt.Errorf("anthropic: %s.name is required", path)
	}
	if b.Name != "web_search" {
		return BlockWire{}, fmt.Errorf("anthropic: %s.name must be \"web_search\"", path)
	}
	input, err := irTextFromIRString(b.Input, path+".input")
	if err != nil {
		return BlockWire{}, err
	}
	if err := requireJSONObject(input, path+".input"); err != nil {
		return BlockWire{}, err
	}
	caller, err := callerFromIRText(b.Caller, path+".caller")
	if err != nil {
		return BlockWire{}, err
	}
	return BlockWire{Type: BlockTypeServerToolUse, ID: b.ID, Name: b.Name, Input: input, Caller: caller}, nil
}

// encodeWebSearchToolResultBlock renders an IR web_search_tool_result history
// block. The content payload is opaque JSON text (INV-1) and is carried
// without interpretation; it must however remain a JSON array or object.
func encodeWebSearchToolResultBlock(b ir.WebSearchToolResultBlock, path string) (BlockWire, error) {
	if b.ToolUseID == "" {
		return BlockWire{}, fmt.Errorf("anthropic: %s.tool_use_id is required", path)
	}
	contentText, err := irTextFromIRString(b.Content, path+".content")
	if err != nil {
		return BlockWire{}, err
	}
	content, err := decodeCanonicalJSON(contentText)
	if err != nil {
		return BlockWire{}, fmt.Errorf("anthropic: %s.content must be valid JSON", path)
	}
	switch content.(type) {
	case []any, map[string]any:
	default:
		return BlockWire{}, fmt.Errorf("anthropic: %s.content must be a JSON array or object", path)
	}
	caller, err := callerFromIRText(b.Caller, path+".caller")
	if err != nil {
		return BlockWire{}, err
	}
	return BlockWire{Type: BlockTypeWebSearchToolResult, ToolUseID: b.ToolUseID, Content: content, Caller: caller}, nil
}

// callerFromIRText decodes an optional caller object carried as IR text.
func callerFromIRText(tok json.RawMessage, path string) (json.RawMessage, error) {
	if len(tok) == 0 {
		return nil, nil
	}
	text, err := irTextFromIRString(tok, path)
	if err != nil {
		return nil, err
	}
	if err := requireJSONObject(text, path); err != nil {
		return nil, err
	}
	return json.RawMessage(text), nil
}

func encodeImageBlock(image ir.ImageBlock, path string) (BlockWire, []ir.Loss, bool, error) {
	hasData := image.Data != ""
	hasURL := image.URL != ""
	if hasData == hasURL {
		return BlockWire{}, []ir.Loss{invalidImageLoss(path, "image must contain exactly one of data or url")}, false, nil
	}
	if hasData {
		if image.MediaType == "" {
			return BlockWire{}, []ir.Loss{invalidImageLoss(path, "base64 image data requires media_type")}, false, nil
		}
		return BlockWire{Type: BlockTypeImage, Source: &SourceWire{
			Type: SourceTypeBase64, MediaType: image.MediaType, Data: image.Data,
		}}, nil, true, nil
	}
	if image.MediaType != "" {
		return BlockWire{}, []ir.Loss{invalidImageLoss(path, "URL image must not carry media_type")}, false, nil
	}
	return BlockWire{Type: BlockTypeImage, Source: &SourceWire{Type: SourceTypeURL, URL: image.URL}}, nil, true, nil
}

// encodeDocumentBlock renders an IR DocumentBlock as an Anthropic document
// block (N-AN-16): exactly one of data/url/file_id, base64 requiring
// media_type, with document metadata restored from native annotations.
func encodeDocumentBlock(doc ir.DocumentBlock, path string) (BlockWire, []ir.Loss, bool, error) {
	hasData := doc.Data != ""
	hasURL := doc.URL != ""
	hasFile := doc.FileID != ""
	hasText := doc.Text != ""
	hasContentText := doc.ContentText != ""
	hasContent := len(doc.Content) > 0
	sourceCount := 0
	for _, present := range []bool{hasData, hasURL, hasFile, hasText, hasContentText, hasContent} {
		if present {
			sourceCount++
		}
	}
	if sourceCount != 1 {
		return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "document must contain exactly one of data, url, file_id, text, content_text, or content")}, false, nil
	}
	var wire BlockWire
	var losses []ir.Loss
	switch {
	case hasData:
		if doc.MediaType == "" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "base64 document data requires media_type")}, false, nil
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeBase64, MediaType: doc.MediaType, Data: doc.Data}}
	case hasURL:
		if doc.MediaType != "" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "url document must not carry media_type")}, false, nil
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeURL, URL: doc.URL}}
	case hasFile:
		if doc.MediaType != "" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "file document must not carry media_type")}, false, nil
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeFile, FileID: doc.FileID}}
	case hasText:
		if doc.MediaType != "text/plain" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "plain-text document requires media_type text/plain")}, false, nil
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeText, MediaType: doc.MediaType, Data: doc.Text}}
	case hasContentText:
		if doc.MediaType != "" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "content document must not carry media_type")}, false, nil
		}
		encoded, err := json.Marshal(doc.ContentText)
		if err != nil {
			return BlockWire{}, nil, false, err
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeContent, Content: encoded}}
	default:
		if doc.MediaType != "" {
			return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "content document must not carry media_type")}, false, nil
		}
		items := make([]json.RawMessage, 0, len(doc.Content))
		for i, block := range doc.Content {
			itemPath := fmt.Sprintf("%s.content[%d]", path, i)
			item, itemLosses, ok, err := encodeDocumentContentItem(block, itemPath)
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			if !ok {
				return BlockWire{}, []ir.Loss{invalidDocumentLoss(path, "document content item must be a text or image block")}, false, nil
			}
			raw, err := json.Marshal(item)
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			items = append(items, raw)
			losses = append(losses, itemLosses...)
		}
		encoded, err := json.Marshal(items)
		if err != nil {
			return BlockWire{}, nil, false, err
		}
		wire = BlockWire{Type: BlockTypeDocument, Source: &SourceWire{Type: SourceTypeContent, Content: encoded}}
	}
	return docWireWithMetadata(wire, doc), losses, true, nil
}

func encodeDocumentContentItem(block ir.Block, path string) (BlockWire, []ir.Loss, bool, error) {
	switch b := block.(type) {
	case ir.TextBlock:
		bw := BlockWire{Type: BlockTypeText, Text: b.Text}
		var losses []ir.Loss
		if b.Signature != "" {
			losses = append(losses, partSignatureLoss(path+".signature"))
		}
		losses = append(losses, ir.PhaseOmissions(path+".phase", b.Phase)...)
		if len(b.Citations) > 0 {
			rawCites, citeLosses, err := encodeRequestCitations(b.Citations, path+".citations")
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			bw.Citations = rawCites
			losses = append(losses, citeLosses...)
		}
		if cc := getBlockCacheControl(b); len(cc) > 0 {
			bw.CacheControl = cc
		}
		return bw, losses, true, nil
	case ir.ImageBlock:
		bw, losses, ok, err := encodeImageBlock(b, path)
		if err != nil || !ok {
			return BlockWire{}, losses, ok, err
		}
		if cc := getBlockCacheControl(b); len(cc) > 0 {
			bw.CacheControl = cc
		}
		return bw, losses, true, nil
	default:
		return BlockWire{}, nil, false, nil
	}
}

// docWireWithMetadata restores document-level title/context/citations from
// the block native annotations (spec/15 section 3.5). Malformed values are
// unreachable for IR that passed ValidateNativeRequest; they are skipped.
func docWireWithMetadata(wire BlockWire, doc ir.DocumentBlock) BlockWire {
	for _, n := range doc.Native {
		if n.Source != ir.NativeSourceAnthropic {
			continue
		}
		switch n.Kind {
		case ir.NativeKindDocumentTitle:
			var title string
			if err := json.Unmarshal([]byte(n.Value), &title); err == nil {
				wire.Title = title
				wire.hasTitle = true
			}
		case ir.NativeKindDocumentContext:
			var ctx string
			if err := json.Unmarshal([]byte(n.Value), &ctx); err == nil {
				wire.Context = ctx
				wire.hasContext = true
			}
		case ir.NativeKindDocumentCitations:
			var v json.RawMessage
			if err := json.Unmarshal([]byte(n.Value), &v); err == nil {
				wire.Citations = v
			}
		}
	}
	return wire
}

func invalidDocumentLoss(path, detail string) ir.Loss {
	return ir.Loss{
		Path:   path,
		Field:  "document",
		Reason: ir.LossUnsupportedSemantic,
		Detail: detail,
	}
}

func encodeToolResultBlock(result ir.ToolResultBlock, path string) (BlockWire, []ir.Loss, bool, error) {
	if result.ToolUseID == "" {
		return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.tool_use_id is required", path)
	}
	content := make([]BlockWire, 0, len(result.Content))
	var losses []ir.Loss
	for i, block := range result.Content {
		contentPath := fmt.Sprintf("%s.content[%d]", path, i)
		switch b := block.(type) {
		case ir.RedactedThinkingBlock:
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s: redacted_thinking is not permitted in tool_result", contentPath)
		case ir.TextBlock:
			if len(b.Citations) > 0 {
				return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.citations: citations are not permitted in tool_result", contentPath)
			}
			bw := BlockWire{Type: BlockTypeText, Text: b.Text}
			if cc := getBlockCacheControl(b); len(cc) > 0 {
				bw.CacheControl = cc
			}
			if b.Signature != "" {
				losses = append(losses, partSignatureLoss(contentPath+".signature"))
			}
			losses = append(losses, ir.PhaseOmissions(contentPath+".phase", b.Phase)...)
			content = append(content, bw)
		case ir.ImageBlock:
			image, imageLosses, mapped, err := encodeImageBlock(b, contentPath)
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			if mapped {
				if cc := getBlockCacheControl(b); len(cc) > 0 {
					image.CacheControl = cc
				}
				content = append(content, image)
			}
			losses = append(losses, imageLosses...)
		case ir.AudioBlock:
			losses = append(losses, ir.Loss{
				Path: contentPath, Field: "type", Reason: ir.LossUnsupportedSemantic,
				Detail: "audio input has no representation on the target face",
			})
		case ir.DocumentBlock:
			doc, docLosses, docOK, err := encodeDocumentBlock(b, contentPath)
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			if docOK {
				if cc := getBlockCacheControl(b); len(cc) > 0 {
					doc.CacheControl = cc
				}
				content = append(content, doc)
			}
			losses = append(losses, docLosses...)
		case ir.ToolReferenceBlock:
			if b.ToolName == "" {
				return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.tool_name is required", contentPath)
			}
			bw := BlockWire{Type: BlockTypeToolReference, ToolName: b.ToolName}
			if cc := getBlockCacheControl(b); len(cc) > 0 {
				bw.CacheControl = cc
			}
			content = append(content, bw)
		default:
			losses = append(losses, unsupportedBlockLoss(contentPath, block))
		}
	}
	bw := BlockWire{
		Type: BlockTypeToolResult, ToolUseID: result.ToolUseID, Content: content, IsError: result.IsError,
	}
	if result.Status != "" {
		bw.Status = result.Status
		bw.IsError = false
	}
	if cc := getBlockCacheControl(result); len(cc) > 0 {
		bw.CacheControl = cc
	}
	return bw, losses, true, nil
}

func invalidImageLoss(path, detail string) ir.Loss {
	return ir.Loss{
		Path:   path,
		Field:  "image",
		Reason: ir.LossUnsupportedSemantic,
		Detail: detail,
	}
}

func partSignatureLoss(path string) ir.Loss {
	return ir.Loss{
		Path:   path,
		Field:  "signature",
		Reason: ir.LossUnmappedField,
		Detail: "Anthropic carries no signature field on text or tool_use blocks",
	}
}

func unsupportedBlockLoss(path string, block ir.Block) ir.Loss {
	detail := fmt.Sprintf("IR block type %T has no Anthropic equivalent in this position", block)
	if _, ok := block.(ir.CompactionItemBlock); ok {
		detail = ir.CompactionItemLossDetail
	}
	return ir.Loss{
		Path:   path,
		Field:  "type",
		Reason: ir.LossUnsupportedSemantic,
		Detail: detail,
	}
}

// EncodeResponse converts an IR response to an Anthropic Messages wire
// response (IR -> face). Near-identity; the envelope fields type ("message")
// and role ("assistant") are rendered defaults and record no loss
// (vectors/README.md "From-ir rendering defaults").
func EncodeResponse(resp *ir.Response, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("anthropic: nil response")
	}
	o := newOptions(opts...)
	out := &Response{
		ID:      resp.ID,
		Type:    TypeMessage,
		Role:    RoleAssistant,
		Model:   o.models.Map(resp.Model),
		Content: []BlockWire{},
		Usage: &UsageWire{
			InputTokens:              resp.Usage.InputTokens,
			OutputTokens:             resp.Usage.OutputTokens,
			CacheCreationInputTokens: resp.Usage.CacheCreationInputTokens,
			CacheReadInputTokens:     resp.Usage.CacheReadInputTokens,
		},
	}
	if err := ir.ValidateUsage(resp.Usage); err != nil {
		return nil, nil, fmt.Errorf("anthropic: %w", err)
	}
	var losses []ir.Loss
	var refusalBlock *ir.RefusalBlock
	losses = append(losses, ir.CacheWriteUsageOmissions(resp.Usage)...)
	for i, block := range resp.Content {
		blockPath := fmt.Sprintf("content[%d]", i)
		if err := ir.ValidateBlockStandardFields(block, blockPath); err != nil {
			return nil, nil, fmt.Errorf("anthropic: %w", err)
		}
		if r, ok := block.(ir.RefusalBlock); ok {
			losses = append(losses, ir.PhaseOmissions(blockPath+".phase", r.Phase)...)
			if refusalBlock == nil {
				refusalBlock = &r
			} else {
				losses = append(losses, ir.Loss{
					Path:   fmt.Sprintf("content[%d]", i),
					Field:  "refusal",
					Reason: ir.LossUnsupportedSemantic,
					Detail: "Anthropic stop_details supports only a single refusal; subsequent refusal block dropped",
				})
			}
		}
		encoded, blockLosses, mapped, err := encodeResponseBlock(block, blockPath)
		if err != nil {
			return nil, nil, err
		}
		if mapped {
			out.Content = append(out.Content, encoded)
		}
		losses = append(losses, blockLosses...)
	}
	switch resp.StopReason {
	case ir.StopEndTurn:
		out.StopReason = StopReasonEndTurn
	case ir.StopMaxTokens:
		out.StopReason = StopReasonMaxTokens
	case ir.StopSequence:
		out.StopReason = StopReasonStopSequence
		if resp.StopSequence != "" {
			out.StopSequence = resp.StopSequence
		}
	case ir.StopToolUse:
		out.StopReason = StopReasonToolUse
		hasCustomOrFunction, hasApplyPatch := false, false
		for _, b := range resp.Content {
			switch b.(type) {
			case ir.ToolUseBlock, ir.CustomToolUseBlock:
				hasCustomOrFunction = true
			case ir.ApplyPatchToolUseBlock:
				hasApplyPatch = true
			}
		}
		if hasApplyPatch && !hasCustomOrFunction {
			out.StopReason = StopReasonEndTurn
			losses = append(losses, ir.Loss{Path: "stop_reason", Field: "stop_reason", Reason: ir.LossDegraded, Detail: "apply_patch calls were dropped; tool_use normalized to end_turn"})
		}
	case ir.StopRefusal:
		out.StopReason = StopReasonRefusal
	default:
		return nil, nil, fmt.Errorf("anthropic: stop reason %q has no Anthropic equivalent", resp.StopReason)
	}
	if out.StopReason == StopReasonRefusal || refusalBlock != nil {
		out.StopReason = StopReasonRefusal
		var cat *string
		var expl *string
		if refusalBlock != nil {
			if refusalBlock.Category != "" {
				cat = &refusalBlock.Category
			}
			if refusalBlock.Refusal != "" {
				expl = &refusalBlock.Refusal
			}
		}
		out.StopDetails = &StopDetailsWire{
			Type:        "refusal",
			Category:    cat,
			Explanation: expl,
		}
	}
	if resp.Resumption != nil {
		wireResumption, err := encodeResponseResumption(resp.Resumption)
		if err != nil {
			return nil, nil, err
		}
		if out.StopDetails == nil {
			out.StopDetails = &StopDetailsWire{Type: out.StopReason}
		}
		out.StopDetails.Resumption = wireResumption
	}
	return out, losses, nil
}

func encodeResponseBlock(block ir.Block, path string) (BlockWire, []ir.Loss, bool, error) {
	switch b := block.(type) {
	case ir.RefusalBlock:
		return BlockWire{}, nil, false, nil
	case ir.TextBlock:
		bw := BlockWire{Type: BlockTypeText, Text: b.Text}
		var blockLosses []ir.Loss
		if b.Signature != "" {
			blockLosses = append(blockLosses, partSignatureLoss(path+".signature"))
		}
		blockLosses = append(blockLosses, ir.PhaseOmissions(path+".phase", b.Phase)...)
		if len(b.Citations) > 0 {
			rawCites, citeLosses, err := encodeResponseCitations(b.Citations, path+".citations")
			if err != nil {
				return BlockWire{}, nil, false, err
			}
			bw.Citations = rawCites
			blockLosses = append(blockLosses, citeLosses...)
		}
		return bw, blockLosses, true, nil
	case ir.EncryptedContentBlock:
		return BlockWire{}, []ir.Loss{{
			Path: path, Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.EncryptedContentLossDetail,
		}}, false, nil
	case ir.RedactedThinkingBlock:
		return BlockWire{Type: BlockTypeRedactedThinking, Data: b.Data}, nil, true, nil
	case ir.ThinkingBlock:
		var blockLosses []ir.Loss
		if b.Signature == "" {
			blockLosses = append(blockLosses, ir.Loss{
				Path:   path,
				Field:  "signature",
				Reason: ir.LossDegraded,
				Detail: "unsigned thinking block; Anthropic may reject on replay",
			})
		}
		blockLosses = append(blockLosses, ir.ThinkingKindOmissions(path+".kind", b.Kind)...)
		return BlockWire{
			Type:      BlockTypeThinking,
			Thinking:  b.Thinking,
			Signature: b.Signature,
		}, blockLosses, true, nil
	case ir.ImageBlock:
		return encodeImageBlock(b, path)
	case ir.ToolUseBlock:
		if b.ID == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.id is required", path)
		}
		if b.Name == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.name is required", path)
		}
		input, err := inputFromIRString(b.Input)
		if err != nil {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.input: %w", path, err)
		}
		if err := requireJSONObject(input, path+".input"); err != nil {
			return BlockWire{}, nil, false, err
		}
		var sigLosses []ir.Loss
		if b.Signature != "" {
			sigLosses = append(sigLosses, partSignatureLoss(path+".signature"))
		}
		return BlockWire{Type: BlockTypeToolUse, ID: b.ID, Name: b.Name, Input: input}, sigLosses, true, nil
	case ir.CustomToolUseBlock:
		if b.ID == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.id is required", path)
		}
		if b.Name == "" {
			return BlockWire{}, nil, false, fmt.Errorf("anthropic: %s.name is required", path)
		}
		var inputStr string
		if err := json.Unmarshal(b.Input, &inputStr); err != nil {
			inputStr = string(b.Input)
		}
		wrapped, _ := json.Marshal(map[string]string{"input": inputStr})
		return BlockWire{Type: BlockTypeToolUse, ID: b.ID, Name: b.Name, Input: wrapped}, nil, true, nil
	case ir.ServerToolUseBlock:
		bw, err := encodeServerToolUseBlock(b, path)
		return bw, nil, err == nil, err
	case ir.WebSearchToolResultBlock:
		bw, err := encodeWebSearchToolResultBlock(b, path)
		return bw, nil, err == nil, err
	default:
		return BlockWire{}, []ir.Loss{unsupportedBlockLoss(path, block)}, false, nil
	}
}

func encodeRequestCitations(cites []ir.TextCitation, path string) (json.RawMessage, []ir.Loss, error) {
	var losses []ir.Loss
	var items []json.RawMessage
	hasOpenAI := false
	for i, c := range cites {
		if c.Source == ir.CitationSourceOpenAI {
			hasOpenAI = true
			continue
		}
		if c.Source != ir.CitationSourceAnthropic {
			return nil, nil, fmt.Errorf("anthropic: %s[%d]: unknown citation source %q", path, i, c.Source)
		}
		if err := ir.ValidateCitationValue(c.Value); err != nil {
			return nil, nil, fmt.Errorf("anthropic: %s[%d]: %w", path, i, err)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(c.Value), &obj); err != nil {
			return nil, nil, err
		}
		if fid, ok := obj["file_id"]; ok {
			if fid != nil {
				losses = append(losses, ir.Loss{
					Path:   fmt.Sprintf("%s[%d].file_id", path, i),
					Field:  "file_id",
					Reason: ir.LossUnmappedField,
					Detail: "response citation file_id has no request-side representation",
				})
			}
			delete(obj, "file_id")
		}
		b, err := json.Marshal(obj)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, b)
	}
	if hasOpenAI {
		losses = append(losses, ir.Loss{
			Path:   path,
			Field:  "citations",
			Reason: ir.LossUnsupportedSemantic,
			Detail: "openai text annotations; the target face cannot preserve source locations and replay metadata",
		})
	}
	if len(items) == 0 {
		return nil, losses, nil
	}
	b, err := json.Marshal(items)
	return b, losses, err
}

func encodeResponseCitations(cites []ir.TextCitation, path string) (json.RawMessage, []ir.Loss, error) {
	var items []json.RawMessage
	var losses []ir.Loss
	hasOpenAI := false
	for i, c := range cites {
		if c.Source == ir.CitationSourceOpenAI {
			hasOpenAI = true
			continue
		}
		if c.Source != ir.CitationSourceAnthropic {
			return nil, nil, fmt.Errorf("anthropic: citations[%d]: unknown citation source %q", i, c.Source)
		}
		if err := ir.ValidateCitationValue(c.Value); err != nil {
			return nil, nil, fmt.Errorf("anthropic: citations[%d]: %w", i, err)
		}
		items = append(items, json.RawMessage(c.Value))
	}
	if hasOpenAI {
		losses = append(losses, ir.Loss{
			Path:   path,
			Field:  "citations",
			Reason: ir.LossUnsupportedSemantic,
			Detail: "openai text annotations; the target face cannot preserve source locations and replay metadata",
		})
	}
	if len(items) == 0 {
		return nil, losses, nil
	}
	b, err := json.Marshal(items)
	return b, losses, err
}

func encodeAnthropicMetadata(metadata map[string]string) (any, []ir.Loss, error) {
	if len(metadata) == 0 {
		return nil, nil, nil
	}
	keys := make([]string, 0, len(metadata))
	for key := range metadata {
		if key == "" {
			return nil, nil, fmt.Errorf("anthropic: metadata key cannot be empty")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var losses []ir.Loss
	var userID string
	var hasUserID bool
	for _, key := range keys {
		if key == "user_id" {
			userID = metadata[key]
			hasUserID = true
			continue
		}
		losses = append(losses, ir.Loss{
			Path:   "metadata." + key,
			Field:  key,
			Reason: ir.LossUnmappedField,
			Detail: "Anthropic request metadata only preserves user_id; this IR metadata key is dropped.",
		})
	}
	if !hasUserID {
		return nil, losses, nil
	}
	return map[string]string{"user_id": userID}, losses, nil
}
