package responses

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func decodeMessagePhase(phase *string, path string) (string, []ir.Loss) {
	if phase == nil {
		return "", nil
	}
	switch *phase {
	case MessagePhaseCommentary, MessagePhaseFinalAnswer:
		return *phase, nil
	default:
		return "", []ir.Loss{loss(
			path+".phase", "phase", ir.LossUnmappedValue,
			fmt.Sprintf("unknown Responses message phase %q", *phase),
		)}
	}
}

func applyPhaseToBlocks(blocks []ir.Block, phase string) bool {
	if phase == "" {
		return false
	}
	applied := false
	for i, block := range blocks {
		switch value := block.(type) {
		case ir.TextBlock:
			value.Phase = phase
			blocks[i] = value
			applied = true
		case ir.RefusalBlock:
			value.Phase = phase
			blocks[i] = value
			applied = true
		}
	}
	return applied
}

func messagePhaseNoCarrierLoss(path string) ir.Loss {
	return loss(path+".phase", "phase", ir.LossUnmappedField,
		"Responses message phase has no text or refusal block carrier")
}

func phasePtr(phase string) *string {
	if phase == "" {
		return nil
	}
	return &phase
}

type phaseRun[T any] struct {
	phase string
	items []T
}

func appendPhaseRun[T any](runs []phaseRun[T], phase string, item T) []phaseRun[T] {
	if len(runs) == 0 || runs[len(runs)-1].phase != phase {
		runs = append(runs, phaseRun[T]{phase: phase})
	}
	runs[len(runs)-1].items = append(runs[len(runs)-1].items, item)
	return runs
}

type indexedBlock struct {
	block ir.Block
	index int
}

type assistantMessagePart struct {
	part      ContentPart
	text      string
	isText    bool
	isRefusal bool
}

func thinkingPart(block ir.ThinkingBlock, text string) OutputContent {
	if block.Kind == ir.ThinkingKindReasoningText {
		return OutputContent{Type: PartTypeReasoningText, Text: text}
	}
	return OutputContent{Type: PartTypeOutputText, Text: text, Annotations: []json.RawMessage{}}
}

func decodeReasoningContent(parts []OutputContent, path string) ([]ir.Block, []ir.Loss) {
	var blocks []ir.Block
	var losses []ir.Loss
	for i, part := range parts {
		partPath := fmt.Sprintf("%s[%d]", path, i)
		if part.Type != PartTypeReasoningText {
			losses = append(losses, loss(partPath, "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses reasoning content type %q has no IR equivalent", part.Type)))
			continue
		}
		blocks = append(blocks, ir.ThinkingBlock{Thinking: part.Text, Kind: ir.ThinkingKindReasoningText})
	}
	return blocks, losses
}

func inputReasoningContent(item InputItem) ([]OutputContent, error) {
	if item.Content == nil {
		return nil, nil
	}
	switch value := item.Content.(type) {
	case []OutputContent:
		return value, nil
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("responses: reasoning content is not an array: %w", err)
		}
		var parts []OutputContent
		if err := json.Unmarshal(encoded, &parts); err != nil {
			return nil, fmt.Errorf("responses: reasoning content is not an array: %w", err)
		}
		return parts, nil
	}
}

func decodeUsage(wire *UsageWire) (ir.Usage, error) {
	var usage ir.Usage
	if wire == nil {
		return usage, nil
	}
	usage = ir.Usage{InputTokens: wire.InputTokens, OutputTokens: wire.OutputTokens}
	if wire.InputTokenDetails != nil {
		cached := wire.InputTokenDetails.CachedTokens
		details := &ir.InputTokensDetails{CachedTokens: &cached}
		if wire.InputTokenDetails.CacheWriteTokens != nil {
			value := *wire.InputTokenDetails.CacheWriteTokens
			details.CacheWriteTokens = &value
		}
		if wire.InputTokenDetails.CacheWriteTokensDetails != nil {
			nested := wire.InputTokenDetails.CacheWriteTokensDetails
			parsed := &ir.CacheWriteTokensDetails{}
			if nested.TTL30mTokens != nil {
				value := *nested.TTL30mTokens
				parsed.TTL30mTokens = &value
			}
			if nested.TTL12hTokens != nil {
				value := *nested.TTL12hTokens
				parsed.TTL12hTokens = &value
			}
			details.CacheWriteTokensDetails = parsed
		}
		usage.InputTokensDetails = details
	}
	if wire.OutputTokenDetails != nil {
		reasoning := wire.OutputTokenDetails.ReasoningTokens
		usage.OutputTokensDetails = &ir.OutputTokensDetails{ReasoningTokens: &reasoning}
	}
	if err := ir.ValidateUsage(usage); err != nil {
		return usage, fmt.Errorf("responses: %w", err)
	}
	return usage, nil
}

func encodeUsage(usage ir.Usage) (*UsageWire, error) {
	if err := ir.ValidateUsage(usage); err != nil {
		return nil, fmt.Errorf("responses: %w", err)
	}
	total, err := derivedTotalTokens(usage.InputTokens, usage.OutputTokens)
	if err != nil {
		return nil, err
	}
	wire := &UsageWire{
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		TotalTokens:  total,
	}
	if details := usage.InputTokensDetails; details != nil {
		wireDetails := &InputTokenDetailsWire{CachedTokens: *details.CachedTokens}
		if details.CacheWriteTokens != nil {
			value := *details.CacheWriteTokens
			wireDetails.CacheWriteTokens = &value
		}
		if details.CacheWriteTokensDetails != nil {
			nested := &CacheWriteTokensDetailsWire{}
			if details.CacheWriteTokensDetails.TTL30mTokens != nil {
				value := *details.CacheWriteTokensDetails.TTL30mTokens
				nested.TTL30mTokens = &value
			}
			if details.CacheWriteTokensDetails.TTL12hTokens != nil {
				value := *details.CacheWriteTokensDetails.TTL12hTokens
				nested.TTL12hTokens = &value
			}
			wireDetails.CacheWriteTokensDetails = nested
		}
		wire.InputTokenDetails = wireDetails
	}
	if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.ReasoningTokens != nil {
		wire.OutputTokenDetails = &OutputTokenDetailsWire{ReasoningTokens: *usage.OutputTokensDetails.ReasoningTokens}
	}
	return wire, nil
}
