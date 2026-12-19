package ir

import "fmt"

// ValidateUsage asserts every present usage counter is a non-negative int64
// (spec/01 §4.2). A nil usage is treated as the zero value.
func ValidateUsage(usage *Usage) error {
	if usage == nil {
		return nil
	}
	for _, counter := range []struct {
		value int64
		path  string
	}{
		{usage.InputTokens, "usage.input_tokens"},
		{usage.OutputTokens, "usage.output_tokens"},
	} {
		if counter.value < 0 {
			return fmt.Errorf("ir: %s must be a non-negative integer", counter.path)
		}
	}
	if usage.CacheReadInputTokens != nil && *usage.CacheReadInputTokens < 0 {
		return fmt.Errorf("ir: usage.cache_read_input_tokens must be a non-negative integer")
	}
	if usage.CacheCreationInputTokens != nil && *usage.CacheCreationInputTokens < 0 {
		return fmt.Errorf("ir: usage.cache_creation_input_tokens must be a non-negative integer")
	}
	if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens != nil &&
		*usage.InputTokensDetails.CachedTokens < 0 {
		return fmt.Errorf("ir: usage.input_tokens_details.cached_tokens must be a non-negative integer")
	}
	if usage.OutputTokensDetails != nil && usage.OutputTokensDetails.ReasoningTokens != nil &&
		*usage.OutputTokensDetails.ReasoningTokens < 0 {
		return fmt.Errorf("ir: usage.output_tokens_details.reasoning_tokens must be a non-negative integer")
	}
	return nil
}

// DerivedUsageTotal sums the input and output token counts, rejecting negative
// inputs and a total beyond signed int64 (spec/01 §4.2).
func DerivedUsageTotal(input, output int64) (int64, error) {
	if input < 0 || output < 0 {
		return 0, fmt.Errorf("ir: usage tokens must be non-negative")
	}
	total := input + output
	if total < input {
		return 0, fmt.Errorf("ir: derived total_tokens exceeds int64")
	}
	return total, nil
}
