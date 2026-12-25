package chatcompletions

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeResponseWithCitations converts an IR response and a non-document
// WebCitation companion into a Chat Completions wire response (spec/10
// N-CC-19). Default EncodeResponse is unchanged and reads no companion.
func EncodeResponseWithCitations(resp *ir.Response, citations []ir.WebCitation, opts ...Option) (*Response, []ir.Loss, error) {
	if resp == nil {
		return nil, nil, fmt.Errorf("chatcompletions: nil response")
	}
	if err := ir.ValidateWebCitations(resp.Content, citations); err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: content citations: %w", err)
	}
	return encodeResponse(resp, citations, opts...)
}

// encodeWebCitationAnnotations shifts each companion citation from its bound
// TextBlock into the concatenated assistant message.content (N-CC-8), then
// writes the range in UTF-16 code units (N-CC-19).
func encodeWebCitationAnnotations(blocks []ir.Block, citations []ir.WebCitation) ([]Annotation, error) {
	if len(citations) == 0 {
		return nil, nil
	}
	prefix := make([]int, len(blocks))
	var content strings.Builder
	scalars := 0
	for i, block := range blocks {
		prefix[i] = scalars
		if textBlock, ok := block.(ir.TextBlock); ok {
			content.WriteString(textBlock.Text)
			scalars += utf8.RuneCountInString(textBlock.Text)
		}
	}
	fullText := content.String()
	out := make([]Annotation, 0, len(citations))
	for _, citation := range citations {
		if err := ir.ValidateWebCitation(citation); err != nil {
			return nil, fmt.Errorf("chatcompletions: content citations: %w", err)
		}
		base := prefix[citation.BlockIndex]
		start := utf16Offset(fullText, base+citation.StartIndex)
		end := utf16Offset(fullText, base+citation.EndIndex)
		out = append(out, Annotation{
			Type: "url_citation",
			URLCitation: URLCitation{
				StartIndex: int64(start),
				EndIndex:   int64(end),
				Title:      citation.Title,
				URL:        citation.URL,
			},
		})
	}
	return out, nil
}

func utf16Offset(text string, scalarOffset int) int {
	index := 0
	units := 0
	for _, r := range text {
		if index == scalarOffset {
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
