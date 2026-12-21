package ir

import "fmt"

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
