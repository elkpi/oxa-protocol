package ir

import (
	"fmt"
	"unicode/utf8"
)

// WebCitation is non-document companion data for an explicit response entry
// (spec/01 §4.3). It is never serialized into IR JSON. StartIndex is inclusive
// and EndIndex exclusive, both in Unicode scalar values relative to the bound
// TextBlock.Text.
type WebCitation struct {
	BlockIndex int
	URL        string
	Title      string
	StartIndex int
	EndIndex   int
}

// ValidateWebCitation checks the fields that do not depend on response
// content.
func ValidateWebCitation(c WebCitation) error {
	if c.BlockIndex < 0 {
		return fmt.Errorf("ir: web citation block index must be non-negative")
	}
	if c.URL == "" {
		return fmt.Errorf("ir: web citation URL cannot be empty")
	}
	if c.StartIndex < 0 || c.EndIndex <= c.StartIndex {
		return fmt.Errorf("ir: web citation range must satisfy 0 <= start < end")
	}
	return nil
}

// ValidateWebCitations validates a companion against the response content
// (spec/01 §4.3). A malformed companion is structural error.
func ValidateWebCitations(blocks []Block, citations []WebCitation) error {
	for _, c := range citations {
		if err := ValidateWebCitation(c); err != nil {
			return err
		}
		if c.BlockIndex >= len(blocks) {
			return fmt.Errorf("ir: web citation block index %d is out of range", c.BlockIndex)
		}
		text, ok := blocks[c.BlockIndex].(TextBlock)
		if !ok {
			return fmt.Errorf("ir: web citation block %d is not a text block", c.BlockIndex)
		}
		if c.EndIndex > utf8.RuneCountInString(text.Text) {
			return fmt.Errorf("ir: web citation range is out of bounds")
		}
	}
	return nil
}
