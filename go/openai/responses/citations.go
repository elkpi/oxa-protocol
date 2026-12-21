package responses

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeResponseWithCitations converts an IR response and a non-document
// WebCitation companion into a Responses wire response (spec/11 N-R-25).
// Default EncodeResponse is unchanged and reads no companion.
func EncodeResponseWithCitations(resp *ir.Response, citations []ir.WebCitation, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("responses: nil response")
	}
	if err := ir.ValidateWebCitations(resp.Content, citations); err != nil {
		return nil, nil, fmt.Errorf("responses: content citations: %w", err)
	}
	return encodeResponse(resp, citations, opts...)
}

func utf16Offset(text string, codePointOffset int) int {
	index := 0
	units := 0
	for _, r := range text {
		if index == codePointOffset {
			return units
		}
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
		index++
	}
	return units
}

func encodeWebCitationAnnotation(text string, c ir.WebCitation) (json.RawMessage, error) {
	if err := ir.ValidateWebCitation(c); err != nil {
		return nil, err
	}
	if c.EndIndex > utf8.RuneCountInString(text) {
		return nil, fmt.Errorf("responses: web citation range is out of bounds for block %d", c.BlockIndex)
	}
	start := utf16Offset(text, c.StartIndex)
	end := utf16Offset(text, c.EndIndex)
	encoded, err := json.Marshal(map[string]any{
		"type":        "url_citation",
		"url":         c.URL,
		"title":       c.Title,
		"start_index": start,
		"end_index":   end,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}
