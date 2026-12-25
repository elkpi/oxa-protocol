package chatcompletions

import (
	"fmt"
	"sort"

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

type webCitationOffsetRequest struct {
	annotation int
	end        bool
	scalar     int
}

// encodeWebCitationAnnotations resolves each companion citation's scalar range
// directly in its bound TextBlock and shifts it by the UTF-16 code-unit length
// of every earlier TextBlock (spec/10 N-CC-19). It scans each TextBlock once
// and trusts ir.ValidateWebCitations for the companion invariants.
func encodeWebCitationAnnotations(blocks []ir.Block, citations []ir.WebCitation) []Annotation {
	annotations := make([]Annotation, len(citations))
	groups := make([][]webCitationOffsetRequest, len(blocks))
	for index, citation := range citations {
		annotations[index] = Annotation{
			Type: "url_citation",
			URLCitation: URLCitation{
				Title: citation.Title,
				URL:   citation.URL,
			},
		}
		groups[citation.BlockIndex] = append(groups[citation.BlockIndex],
			webCitationOffsetRequest{annotation: index, scalar: citation.StartIndex},
			webCitationOffsetRequest{annotation: index, end: true, scalar: citation.EndIndex},
		)
	}
	for index := range groups {
		requests := groups[index]
		sort.Slice(requests, func(a, b int) bool { return requests[a].scalar < requests[b].scalar })
	}
	base := int64(0)
	for blockIndex, block := range blocks {
		textBlock, ok := block.(ir.TextBlock)
		if !ok {
			continue
		}
		requests := groups[blockIndex]
		next := 0
		scalar := 0
		localUnits := int64(0)
		resolve := func() {
			for next < len(requests) && requests[next].scalar == scalar {
				offset := base + localUnits
				citation := &annotations[requests[next].annotation].URLCitation
				if requests[next].end {
					citation.EndIndex = offset
				} else {
					citation.StartIndex = offset
				}
				next++
			}
		}
		for _, character := range textBlock.Text {
			resolve()
			if character > 0xFFFF {
				localUnits += 2
			} else {
				localUnits++
			}
			scalar++
		}
		resolve()
		base += localUnits
	}
	return annotations
}
