package ir

import "fmt"

// ValidateBlockStandardFields validates Responses-specific optional fields on a
// block before a face encoder renders it. An invalid non-empty message phase or
// unknown thinking kind is a structural error (spec/11 N-R-13 / N-R-13a).
func ValidateBlockStandardFields(block Block, path string) error {
	switch value := block.(type) {
	case TextBlock:
		if !ValidMessagePhase(value.Phase) {
			return fmt.Errorf("%s.phase %q is not supported", path, value.Phase)
		}
	case RefusalBlock:
		if !ValidMessagePhase(value.Phase) {
			return fmt.Errorf("%s.phase %q is not supported", path, value.Phase)
		}
	case ThinkingBlock:
		if !ValidThinkingKind(value.Kind) {
			return fmt.Errorf("%s.kind %q is not supported", path, value.Kind)
		}
	case ToolResultBlock:
		return validateBlockStandardFieldsList(value.Content, path+".content")
	case CustomToolResultBlock:
		if value.Output.Text == nil {
			return validateBlockStandardFieldsList(value.Output.Content, path+".output")
		}
	}
	return nil
}

func validateBlockStandardFieldsList(blocks []Block, path string) error {
	for i, block := range blocks {
		if err := ValidateBlockStandardFields(block, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

// ValidateUsage enforces IR usage invariants shared by face codecs: every
// present count is non-negative and input_tokens_details carries cached_tokens
// whenever present (spec/01 §4.2).
func ValidateUsage(usage Usage) error {
	if usage.InputTokens < 0 {
		return fmt.Errorf("usage.input_tokens must be a non-negative integer")
	}
	if usage.OutputTokens < 0 {
		return fmt.Errorf("usage.output_tokens must be a non-negative integer")
	}
	if usage.CacheReadInputTokens != nil && *usage.CacheReadInputTokens < 0 {
		return fmt.Errorf("usage.cache_read_input_tokens must be a non-negative integer")
	}
	if usage.CacheCreationInputTokens != nil && *usage.CacheCreationInputTokens < 0 {
		return fmt.Errorf("usage.cache_creation_input_tokens must be a non-negative integer")
	}
	if err := ValidateInputTokensDetails(usage.InputTokensDetails); err != nil {
		return err
	}
	if details := usage.OutputTokensDetails; details != nil {
		if details.ReasoningTokens == nil {
			return fmt.Errorf("usage.output_tokens_details.reasoning_tokens is required")
		}
		if *details.ReasoningTokens < 0 {
			return fmt.Errorf("usage.output_tokens_details.reasoning_tokens must be a non-negative integer")
		}
	}
	return nil
}

// ValidateInputTokensDetails enforces the IR usage-detail shape shared by all
// face encoders and the IR JSON codec: when the object is present, cached_tokens
// is required and every present count is non-negative (spec/01 §4.2).
func ValidateInputTokensDetails(details *InputTokensDetails) error {
	if details == nil {
		return nil
	}
	if details.CachedTokens == nil {
		return fmt.Errorf("usage.input_tokens_details.cached_tokens is required")
	}
	if *details.CachedTokens < 0 {
		return fmt.Errorf("usage.input_tokens_details.cached_tokens must be a non-negative integer")
	}
	if details.CacheWriteTokens != nil && *details.CacheWriteTokens < 0 {
		return fmt.Errorf("usage.input_tokens_details.cache_write_tokens must be a non-negative integer")
	}
	if cw := details.CacheWriteTokensDetails; cw != nil {
		if cw.TTL30mTokens != nil && *cw.TTL30mTokens < 0 {
			return fmt.Errorf("usage.input_tokens_details.cache_write_tokens_details.ttl_30m_tokens must be a non-negative integer")
		}
		if cw.TTL12hTokens != nil && *cw.TTL12hTokens < 0 {
			return fmt.Errorf("usage.input_tokens_details.cache_write_tokens_details.ttl_12h_tokens must be a non-negative integer")
		}
	}
	return nil
}

// PhaseOmissions reports a Responses message phase omitted by a face that has
// no message-phase field. Empty phases produce no loss.
func PhaseOmissions(path, phase string) []Loss {
	if phase == "" {
		return nil
	}
	return []Loss{{
		Path:   path,
		Field:  "phase",
		Reason: LossUnmappedField,
		Detail: "Responses message phase has no representation on the target face",
	}}
}

// ThinkingKindOmissions reports a Responses reasoning part kind omitted by a
// face whose reasoning channel has no summary/content distinction.
func ThinkingKindOmissions(path, kind string) []Loss {
	if kind == "" {
		return nil
	}
	return []Loss{{
		Path:   path,
		Field:  "kind",
		Reason: LossUnmappedField,
		Detail: "Responses reasoning part kind has no representation on the target face",
	}}
}

// CacheWriteDetailsOmissions reports cache-write token detail breakdowns
// omitted by a face with no equivalent usage detail member.
func CacheWriteDetailsOmissions(usage Usage) []Loss {
	if usage.InputTokensDetails == nil || usage.InputTokensDetails.CacheWriteTokensDetails == nil {
		return nil
	}
	return []Loss{{
		Path:   "usage.input_tokens_details.cache_write_tokens_details",
		Field:  "cache_write_tokens_details",
		Reason: LossUnmappedField,
		Detail: "cache-write token detail breakdown has no representation on the target face",
	}}
}

// CacheWriteUsageOmissions reports cache-write usage fields omitted by a face
// that has no equivalent usage detail members.
func CacheWriteUsageOmissions(usage Usage) []Loss {
	var losses []Loss
	if usage.InputTokensDetails == nil {
		return losses
	}
	if usage.InputTokensDetails.CacheWriteTokens != nil {
		losses = append(losses, Loss{
			Path:   "usage.input_tokens_details.cache_write_tokens",
			Field:  "cache_write_tokens",
			Reason: LossUnmappedField,
			Detail: "cache-write token usage has no representation on the target face",
		})
	}
	return append(losses, CacheWriteDetailsOmissions(usage)...)
}
