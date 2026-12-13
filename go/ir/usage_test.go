package ir

import (
	"math"
	"testing"
)

func TestValidateUsage(t *testing.T) {
	if err := ValidateUsage(&Usage{}); err != nil {
		t.Fatalf("zero usage: %v", err)
	}
	cached := int64(-1)
	cases := []struct {
		name  string
		usage Usage
	}{
		{"input", Usage{InputTokens: -1}},
		{"output", Usage{OutputTokens: -1}},
		{"cache read", Usage{CacheReadInputTokens: &cached}},
		{"cache creation", Usage{CacheCreationInputTokens: &cached}},
		{"cached detail", Usage{InputTokensDetails: &InputTokensDetails{CachedTokens: &cached}}},
		{"reasoning detail", Usage{OutputTokensDetails: &OutputTokensDetails{ReasoningTokens: &cached}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.usage
			if err := ValidateUsage(&u); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestDerivedUsageTotal(t *testing.T) {
	if total, err := DerivedUsageTotal(2, 3); err != nil || total != 5 {
		t.Fatalf("total = %d, err = %v", total, err)
	}
	if _, err := DerivedUsageTotal(-1, 0); err == nil {
		t.Fatal("negative input: want error")
	}
	if _, err := DerivedUsageTotal(math.MaxInt64, 1); err == nil {
		t.Fatal("overflow: want error")
	}
}
