package chatcompletions

import "github.com/elkpi/oxa-protocol/go/v4/ir"

func decodePromptTokensDetails(details *PromptTokensDetailsWire) *ir.InputTokensDetails {
	if details == nil {
		return nil
	}
	cached := details.CachedTokens
	out := &ir.InputTokensDetails{CachedTokens: &cached}
	if details.CacheWriteTokens != nil {
		value := *details.CacheWriteTokens
		out.CacheWriteTokens = &value
	}
	return out
}

func encodePromptTokensDetails(usage ir.Usage) (*PromptTokensDetailsWire, []ir.Loss) {
	details := usage.InputTokensDetails
	if details == nil {
		return nil, nil
	}
	wireDetails := &PromptTokensDetailsWire{CachedTokens: *details.CachedTokens}
	if details.CacheWriteTokens != nil {
		value := *details.CacheWriteTokens
		wireDetails.CacheWriteTokens = &value
	}
	return wireDetails, ir.CacheWriteDetailsOmissions(usage)
}
