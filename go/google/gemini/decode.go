package gemini

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func loss(path, field string, reason ir.LossReason, detail string) ir.Loss {
	return ir.Loss{Path: path, Field: field, Reason: reason, Detail: detail}
}

func unmappedField(path, field string) ir.Loss {
	return loss(path, field, ir.LossUnmappedField,
		fmt.Sprintf("Gemini %s has no IR equivalent", field))
}

const audioLossDetail = "audio input has no representation on the target face"

func audioLoss(path string) ir.Loss {
	return loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)
}

// omittedAudioLoss reports audio dropped from request assistant history with
// the generic unsupported-media loss, and audio dropped from a retained
// response candidate with the audio loss detail (spec/19 N-AUD-3).
func omittedAudioLoss(path string, inResponse bool) ir.Loss {
	if inResponse {
		return audioLoss(path)
	}
	return loss(path, "type", ir.LossUnsupportedSemantic, "Gemini part has no supported IR representation")
}

// DecodeRequest converts a Gemini request body into the IR (spec/18 §3).
func DecodeRequest(wire *Request, opts ...Option) (*ir.Request, []ir.Loss, error) {
	o := newOptions(opts...)
	out := &ir.Request{}
	if wire.Model != "" {
		out.Model = o.models.Map(wire.Model)
	} else {
		out.Model = o.models.Map(o.requestModel)
	}
	var losses []ir.Loss

	if wire.SystemInstruction != nil {
		blocks, l, err := decodeSystem(o, wire.SystemInstruction)
		if err != nil {
			return nil, nil, err
		}
		out.System = blocks
		losses = append(losses, l...)
	}

	calls := &callRegistry{}
	for i := range wire.Contents {
		msg, l, err := decodeContent(o, &wire.Contents[i], i, calls)
		if err != nil {
			return nil, nil, err
		}
		out.Messages = append(out.Messages, msg)
		losses = append(losses, l...)
	}
	out.Messages = mergeScatteredToolResults(out.Messages)
	for i := range out.Messages {
		if len(out.Messages[i].Content) == 0 {
			out.Messages[i].Content = []ir.Block{ir.TextBlock{Text: ""}}
		}
	}
	if err := orderToolResults(out.Messages); err != nil {
		return nil, nil, err
	}

	tools, tl, err := decodeTools(wire.Tools)
	if err != nil {
		return nil, nil, err
	}
	out.Tools = tools
	losses = append(losses, tl...)

	if wire.ToolConfig != nil {
		choice, l, err := decodeToolChoice(wire.ToolConfig)
		if err != nil {
			return nil, nil, err
		}
		out.ToolChoice = choice
		losses = append(losses, l...)
	}

	params, native, pl, err := decodeParams(wire.GenerationConfig)
	if err != nil {
		return nil, nil, err
	}
	out.Params = params
	out.Native = append(out.Native, native...)
	losses = append(losses, pl...)

	if len(wire.SafetySettings) > 0 {
		out.Native = append(out.Native, ir.NativeAnnotation{
			Source: "google", Kind: "safety_settings",
			Value: string(bytes.TrimSpace(wire.SafetySettings)),
		})
	}
	if wire.CachedContent != "" {
		losses = append(losses, unmappedField("cachedContent", "cachedContent"))
	}
	if wire.Labels != nil {
		losses = append(losses, unmappedField("labels", "labels"))
	}
	for key := range wire.Extra {
		losses = append(losses, unmappedField(key, key))
	}
	orderTypedLosses(losses)
	return out, losses, nil
}

// DecodeResponse converts a GenerateContentResponse into the IR (spec/18 §5).
func DecodeResponse(wire *Response, opts ...Option) (*ir.Response, []ir.Loss, error) {
	resp, _, losses, err := decodeResponse(wire, newOptions(opts...), false)
	return resp, losses, err
}

// DecodeResponseWithCitations returns the IR response plus the non-document
// WebCitation companion extracted from groundingMetadata and citationMetadata
// (spec/18 N-GM-63–N-GM-65). Default DecodeResponse is unchanged.
func DecodeResponseWithCitations(wire *Response, opts ...Option) (*ir.Response, []ir.WebCitation, []ir.Loss, error) {
	return decodeResponse(wire, newOptions(opts...), true)
}

func decodeResponse(wire *Response, o *options, withCitations bool) (*ir.Response, []ir.WebCitation, []ir.Loss, error) {
	if len(wire.Candidates) == 0 {
		if wire.PromptFeedback != nil && wire.PromptFeedback.BlockReason != "" {
			var losses []ir.Loss
			losses = append(losses, loss("promptFeedback.blockReason", "blockReason",
				ir.LossDegraded, "promptFeedback block reason degrades to refusal"))
			losses = append(losses, safetyRatingLosses("promptFeedback.safetyRatings", wire.PromptFeedback.SafetyRatings)...)
			for key := range wire.PromptFeedback.Extra {
				losses = append(losses, unmappedField("promptFeedback."+key, key))
			}
			for key := range wire.Extra {
				losses = append(losses, unmappedField(key, key))
			}
			orderTypedLosses(losses)
			return &ir.Response{
				ID: wire.ResponseID, Model: o.models.Map(wire.ModelVersion),
				StopReason: ir.StopRefusal,
			}, nil, losses, nil
		}
		return nil, nil, nil, fmt.Errorf("gemini: response carries no candidates")
	}
	var losses []ir.Loss
	for i := 1; i < len(wire.Candidates); i++ {
		losses = append(losses, loss(fmt.Sprintf("candidates[%d]", i), "type",
			ir.LossUnsupportedSemantic, "additional candidates are not represented"))
	}
	candidate := &wire.Candidates[0]
	out := &ir.Response{ID: wire.ResponseID, Model: o.models.Map(wire.ModelVersion)}
	var partBlocks []ir.Block
	var partBlockIndexes []int
	// Only decode the first candidate's content; additional candidates are already
	// reported as losses above and their content is not validated.
	if candidate.Content != nil {
		calls := &callRegistry{}
		partBlocks = make([]ir.Block, len(candidate.Content.Parts))
		for j := range candidate.Content.Parts {
			block, l, err := decodePart(o, &candidate.Content.Parts[j], 0, j, ir.RoleAssistant, calls, len(out.Content),
				fmt.Sprintf("candidates[0].content.parts[%d]", j), true)
			if err != nil {
				return nil, nil, nil, err
			}
			losses = append(losses, l...)
			partBlocks[j] = block
		}
		out.Content, partBlockIndexes = coalesceSignedEmptyText(partBlocks)
		for key := range candidate.Content.Extra {
			losses = append(losses, unmappedField(fmt.Sprintf("candidates[0].content.%s", key), key))
		}
	}
	stop, l, err := decodeFinishReason(candidate.FinishReason, out.Content)
	if err != nil {
		return nil, nil, nil, err
	}
	out.StopReason = stop
	losses = append(losses, l...)
	for _, key := range []string{"finishMessage", "safetyRatings", "citationMetadata", "groundingMetadata", "urlContextMetadata", "avgLogprobs", "logprobsResult", "tokenCount", "continuationToken"} {
		if withCitations && (key == "citationMetadata" || key == "groundingMetadata") {
			continue
		}
		if candidateFieldPresent(candidate, key) {
			losses = append(losses, loss("candidates[0]."+key, key, ir.LossUnmappedField,
				fmt.Sprintf("Gemini candidate field %s has no IR equivalent", key)))
		}
	}
	var citations []ir.WebCitation
	if withCitations && (len(bytes.TrimSpace(candidate.GroundingMetadata)) > 0 || len(bytes.TrimSpace(candidate.CitationMetadata)) > 0) {
		// N-GM-64 verifies the segment against the part's own text: a part
		// whose empty text N-GM-26 merged into the previous block keeps its
		// empty text, so a range inside it reports L31 instead of validating
		// against the merged block. BlockIndex is still the final IR position.
		parts := make([]citationPart, len(partBlocks))
		for j := range partBlocks {
			part := citationPart{blockIndex: -1}
			if blockIndex := partBlockIndexes[j]; blockIndex >= 0 {
				if text, ok := partBlocks[j].(ir.TextBlock); ok {
					part = citationPart{blockIndex: blockIndex, text: text.Text, isText: true}
				}
			}
			parts[j] = part
		}
		doc := pendingCitationMetadata{grounding: candidate.GroundingMetadata, citation: candidate.CitationMetadata}
		var metadataLosses []ir.Loss
		citations, metadataLosses, err = extractWebCitations([]pendingCitationMetadata{doc}, parts)
		if err != nil {
			return nil, nil, nil, err
		}
		losses = append(losses, metadataLosses...)
	}
	for key := range candidate.Extra {
		losses = append(losses, loss("candidates[0]."+key, key, ir.LossUnmappedField,
			fmt.Sprintf("Gemini candidate field %s has no IR equivalent", key)))
	}
	if wire.UsageMetadata != nil {
		usage, ul, err := decodeUsage(wire.UsageMetadata)
		if err != nil {
			return nil, nil, nil, err
		}
		out.Usage = usage
		losses = append(losses, ul...)
	}
	for key := range wire.Extra {
		losses = append(losses, unmappedField(key, key))
	}
	orderTypedLosses(losses)
	return out, citations, losses, nil
}

// maskExtraCandidates replaces candidates[1:] with empty objects before
// unmarshaling. N-GM-15 maps only candidates[0]; a malformed dropped candidate
// must not fail the retained one. The original raw bytes still drive loss
// ordering and extra-field reporting.
func maskExtraCandidates(raw []byte) ([]byte, error) {
	if masked, ok := maskExtraCandidatesFast(raw); ok {
		return masked, nil
	}
	return maskExtraCandidatesLegacy(raw)
}

func maskExtraCandidatesLegacy(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return raw, nil // Let Response's unmarshaler report invalid roots.
	}
	var output bytes.Buffer
	last := 0
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		start := int(decoder.InputOffset())
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		end := int(decoder.InputOffset())
		if key != "candidates" {
			continue
		}
		var candidates []json.RawMessage
		if err := json.Unmarshal(value, &candidates); err != nil {
			return nil, fmt.Errorf("candidates: %w", err)
		}
		if len(candidates) <= 1 {
			continue
		}
		for start < end && (raw[start] == ':' || raw[start] == ' ' || raw[start] == '\t' || raw[start] == '\r' || raw[start] == '\n') {
			start++
		}
		output.Write(raw[last:start])
		output.WriteByte('[')
		output.Write(candidates[0])
		for range candidates[1:] {
			output.WriteString(",{}")
		}
		output.WriteByte(']')
		last = end
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if last == 0 {
		return raw, nil
	}
	output.Write(raw[last:])
	return output.Bytes(), nil
}

// DecodeResponseJSON parses a response body and converts it.
func DecodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, []ir.Loss, error) {
	resp, _, losses, err := decodeResponseJSON(raw, newOptions(opts...), false)
	return resp, losses, err
}

// DecodeResponseJSONWithCitations parses a response body and returns the IR
// response plus the non-document WebCitation companion (spec/18 N-GM-63–65).
func DecodeResponseJSONWithCitations(raw []byte, opts ...Option) (*ir.Response, []ir.WebCitation, []ir.Loss, error) {
	return decodeResponseJSON(raw, newOptions(opts...), true)
}

func decodeResponseJSON(raw []byte, o *options, withCitations bool) (*ir.Response, []ir.WebCitation, []ir.Loss, error) {
	if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
		return nil, nil, nil, err
	}
	masked, err := maskExtraCandidates(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("gemini: response: %w", err)
	}
	var wire Response
	if err := json.Unmarshal(masked, &wire); err != nil {
		return nil, nil, nil, fmt.Errorf("gemini: response: %w", err)
	}
	resp, citations, losses, err := decodeResponse(&wire, o, withCitations)
	if err == nil {
		ir.OrderJSONLosses(raw, losses)
	}
	return resp, citations, losses, err
}

func candidateFieldPresent(c *Candidate, key string) bool {
	switch key {
	case "finishMessage":
		return c.FinishMessage != ""
	case "safetyRatings":
		return len(c.SafetyRatings) > 0
	case "citationMetadata":
		return len(c.CitationMetadata) > 0
	case "groundingMetadata":
		return len(c.GroundingMetadata) > 0
	case "urlContextMetadata":
		return len(c.URLContextMetadata) > 0
	case "avgLogprobs":
		return c.AvgLogprobs != nil
	case "logprobsResult":
		return len(c.LogprobsResult) > 0
	case "tokenCount":
		return c.TokenCount != nil
	case "continuationToken":
		return c.ContinuationToken != ""
	}
	return false
}

func safetyRatingLosses(path string, raw json.RawMessage) []ir.Loss {
	if len(raw) == 0 {
		return nil
	}
	var ratings []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &ratings); err != nil {
		return nil
	}
	var losses []ir.Loss
	for i, rating := range ratings {
		for key := range rating {
			losses = append(losses, loss(fmt.Sprintf("%s[%d].%s", path, i, key), key,
				ir.LossUnmappedField,
				fmt.Sprintf("Gemini safety rating field %s has no IR equivalent", key)))
		}
	}
	return losses
}

var filterFinishReasons = map[string]bool{
	"SAFETY": true, "RECITATION": true, "LANGUAGE": true, "BLOCKLIST": true,
	"PROHIBITED_CONTENT": true, "SPII": true, "ESCALATION": true,
	"PUP_LIMITED_DISABLED": true,
}

func decodeFinishReason(reason string, content []ir.Block) (ir.StopReason, []ir.Loss, error) {
	if reason == "" {
		return "", nil, fmt.Errorf("gemini: response candidate has no finishReason")
	}
	hasCall := false
	for _, b := range content {
		if _, ok := b.(ir.ToolUseBlock); ok {
			hasCall = true
			break
		}
	}
	switch {
	case reason == "STOP" && hasCall:
		return ir.StopToolUse, nil, nil
	case reason == "STOP":
		return ir.StopEndTurn, nil, nil
	case reason == "MAX_TOKENS":
		return ir.StopMaxTokens, nil, nil
	case filterFinishReasons[reason] || strings.HasPrefix(reason, "IMAGE_"):
		return ir.StopRefusal, []ir.Loss{loss("candidates[0].finishReason", "finishReason",
			ir.LossDegraded, fmt.Sprintf("filtered finish reason %s has no IR equivalent", reason))}, nil
	}
	return ir.StopOther, []ir.Loss{loss("candidates[0].finishReason", "finishReason",
		ir.LossUnmappedValue, fmt.Sprintf("unmapped finish reason %s", reason))}, nil
}

func decodeUsage(u *UsageMetadata) (ir.Usage, []ir.Loss, error) {
	for _, field := range []struct {
		name  string
		value *int64
	}{
		{"promptTokenCount", u.PromptTokenCount},
		{"candidatesTokenCount", u.CandidatesTokenCount},
		{"thoughtsTokenCount", u.ThoughtsTokenCount},
		{"cachedContentTokenCount", u.CachedContentTokenCount},
		{"totalTokenCount", u.TotalTokenCount},
	} {
		if field.value != nil && *field.value < 0 {
			return ir.Usage{}, nil, fmt.Errorf("gemini: usageMetadata.%s must be non-negative", field.name)
		}
	}
	var out ir.Usage
	if u.PromptTokenCount != nil {
		out.InputTokens = *u.PromptTokenCount
	}
	var candidates, thoughts int64
	if u.CandidatesTokenCount != nil {
		candidates = *u.CandidatesTokenCount
	}
	if u.ThoughtsTokenCount != nil {
		thoughts = *u.ThoughtsTokenCount
	}
	if candidates > math.MaxInt64-thoughts {
		return ir.Usage{}, nil, fmt.Errorf("gemini: usageMetadata candidatesTokenCount + thoughtsTokenCount exceeds int64")
	}
	out.OutputTokens = candidates + thoughts
	if thoughts != 0 {
		out.OutputTokensDetails = &ir.OutputTokensDetails{ReasoningTokens: &thoughts}
	}
	if u.CachedContentTokenCount != nil {
		cached := *u.CachedContentTokenCount
		out.InputTokensDetails = &ir.InputTokensDetails{CachedTokens: &cached}
	}
	var losses []ir.Loss
	if u.ToolUsePromptTokenCount != nil {
		losses = append(losses, loss("usageMetadata.toolUsePromptTokenCount", "toolUsePromptTokenCount",
			ir.LossUnmappedField, "Gemini usage field toolUsePromptTokenCount has no IR equivalent"))
	}
	for _, key := range []string{"promptTokensDetails", "candidatesTokensDetails"} {
		if len(usageDetailRaw(u, key)) > 0 {
			losses = append(losses, loss("usageMetadata."+key, key, ir.LossUnmappedField,
				fmt.Sprintf("Gemini usage field %s has no IR equivalent", key)))
		}
	}
	for key := range u.Extra {
		losses = append(losses, loss("usageMetadata."+key, key, ir.LossUnmappedField,
			fmt.Sprintf("Gemini usage field %s has no IR equivalent", key)))
	}
	if err := ir.ValidateUsage(out); err != nil {
		return ir.Usage{}, nil, fmt.Errorf("gemini: %w", err)
	}
	return out, losses, nil
}

func usageDetailRaw(u *UsageMetadata, key string) json.RawMessage {
	if key == "promptTokensDetails" {
		return u.PromptTokensDetails
	}
	return u.CandidatesTokensDetails
}
func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error) {
	if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
		return nil, nil, err
	}
	var wire Request
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, nil, fmt.Errorf("gemini: request: %w", err)
	}
	req, losses, err := DecodeRequest(&wire, opts...)
	if err == nil {
		ir.OrderJSONLosses(raw, losses)
	}
	return req, losses, err
}

func decodeSystem(o *options, c *Content) ([]ir.SystemBlock, []ir.Loss, error) {
	var out []ir.SystemBlock
	var losses []ir.Loss
	if c.Role == "model" {
		return nil, nil, fmt.Errorf("gemini: systemInstruction must not carry role %q", c.Role)
	}
	for j := range c.Parts {
		p := &c.Parts[j]
		if p.Text == nil || (p.Thought != nil && *p.Thought) {
			return nil, nil, fmt.Errorf("gemini: systemInstruction parts must be text")
		}
		out = append(out, ir.SystemBlock{Text: *p.Text})
		losses = append(losses, partFieldLosses(fmt.Sprintf("systemInstruction.parts[%d]", j), p)...)
	}
	for key := range c.Extra {
		losses = append(losses, unmappedField("systemInstruction."+key, key))
	}
	return out, losses, nil
}

type decodeCall struct {
	id       string
	name     string
	nativeID string
	matched  bool
}

type callRegistry struct {
	calls []*decodeCall
}

func (r *callRegistry) add(id, name, nativeID string) {
	r.calls = append(r.calls, &decodeCall{id: id, name: name, nativeID: nativeID})
}

// resolve pairs a functionResponse with its call (spec/18 N-GM-9).
func (r *callRegistry) resolve(id, name string) (string, error) {
	if id != "" {
		for _, c := range r.calls {
			if c.nativeID != id || c.matched {
				continue
			}
			if c.name != name {
				return "", fmt.Errorf("gemini: functionResponse name %q conflicts with call %q", name, id)
			}
			c.matched = true
			return c.id, nil
		}
	}
	for _, c := range r.calls {
		if c.name == name && !c.matched && (id == "" || c.nativeID == "") {
			c.matched = true
			return c.id, nil
		}
	}
	if id != "" {
		return "", fmt.Errorf("gemini: functionResponse id %q has no matching call", id)
	}
	return "", fmt.Errorf("gemini: functionResponse name %q has no matching call", name)
}

func decodeContent(o *options, c *Content, index int, calls *callRegistry) (ir.Message, []ir.Loss, error) {
	role := c.Role
	if role == "" {
		if index != 0 {
			return ir.Message{}, nil, fmt.Errorf("gemini: contents[%d] has no role", index)
		}
		role = "user"
	}
	irRole := ir.RoleUser
	switch role {
	case "user":
	case "model":
		irRole = ir.RoleAssistant
	default:
		return ir.Message{}, nil, fmt.Errorf("gemini: contents[%d] has unsupported role %q", index, role)
	}
	msg := ir.Message{Role: irRole}
	var losses []ir.Loss
	for j := range c.Parts {
		block, l, err := decodePart(o, &c.Parts[j], index, j, irRole, calls, len(msg.Content),
			fmt.Sprintf("contents[%d].parts[%d]", index, j), false)
		if err != nil {
			return ir.Message{}, nil, err
		}
		losses = append(losses, l...)
		if block != nil {
			msg.Content = append(msg.Content, block)
		}
	}
	for key := range c.Extra {
		losses = append(losses, unmappedField(fmt.Sprintf("contents[%d].%s", index, key), key))
	}
	return msg, losses, nil
}

func partFieldLosses(path string, p *Part) []ir.Loss {
	var losses []ir.Loss
	for key := range p.Extra {
		losses = append(losses, unmappedField(path+"."+key, key))
	}
	if p.FunctionCall != nil {
		for key := range p.FunctionCall.Extra {
			losses = append(losses, unmappedField(path+".functionCall."+key, key))
		}
	}
	if p.FunctionResponse != nil {
		for key := range p.FunctionResponse.Extra {
			losses = append(losses, unmappedField(path+".functionResponse."+key, key))
		}
	}
	return losses
}

func mediaExtraLosses(path, member string, extra map[string]json.RawMessage) []ir.Loss {
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	losses := make([]ir.Loss, 0, len(keys))
	for _, key := range keys {
		losses = append(losses, unmappedField(path+"."+member+"."+key, key))
	}
	return losses
}

// isAudioMIME reports whether a media MIME type names audio, ignoring ASCII case.
func isAudioMIME(media string) bool {
	return strings.HasPrefix(strings.ToLower(media), "audio/")
}

// inlineMediaLosses audits members of an inlineData object: displayName is a
// known field that has no IR equivalent, and every other unmapped member is
// reported at its exact source path.
func inlineMediaLosses(path string, blob *Blob) []ir.Loss {
	losses := mediaExtraLosses(path, "inlineData", blob.Extra)
	if blob.DisplayName != nil || blob.displayNamePresent {
		losses = append(losses, unmappedField(path+".inlineData.displayName", "displayName"))
	}
	return losses
}

func decodePart(o *options, p *Part, contentIndex, partIndex int, role ir.Role, calls *callRegistry, msgPos int, path string, inResponse bool) (ir.Block, []ir.Loss, error) {
	losses := partFieldLosses(path, p)
	isThought := p.Thought != nil && *p.Thought
	kindCount := 0
	if p.Text != nil {
		kindCount++
	}
	if p.InlineData != nil {
		kindCount++
	}
	if p.FileData != nil {
		kindCount++
	}
	if p.FunctionCall != nil {
		kindCount++
	}
	if p.FunctionResponse != nil {
		kindCount++
	}
	if len(p.ExecutableCode) > 0 {
		kindCount++
	}
	if len(p.CodeExecutionResult) > 0 {
		kindCount++
	}
	if len(p.ToolCall) > 0 {
		kindCount++
	}
	if len(p.ToolResponse) > 0 {
		kindCount++
	}
	if kindCount == 0 {
		return nil, nil, fmt.Errorf("gemini: %s carries no content", path)
	}
	if kindCount > 1 {
		return nil, nil, fmt.Errorf("gemini: %s carries more than one content member", path)
	}

	if p.Text != nil {
		if isThought {
			if role != ir.RoleAssistant {
				return nil, nil, fmt.Errorf("gemini: %s thought part outside a model content", path)
			}
			b := ir.ThinkingBlock{Thinking: *p.Text}
			if p.ThoughtSignature != nil {
				b.Signature = *p.ThoughtSignature
			}
			return b, losses, nil
		}
		b := ir.TextBlock{Text: *p.Text}
		if p.ThoughtSignature != nil {
			b.Signature = *p.ThoughtSignature
		}
		return b, losses, nil
	}
	if p.InlineData != nil {
		if p.ThoughtSignature != nil {
			return nil, nil, fmt.Errorf("gemini: %s media part must not carry a signature", path)
		}
		media := p.InlineData.MimeType
		if media == "" {
			return nil, nil, fmt.Errorf("gemini: %s inlineData requires mimeType", path)
		}
		if role != ir.RoleUser && isAudioMIME(media) {
			return nil, []ir.Loss{omittedAudioLoss(path, inResponse)}, nil
		}
		switch {
		case role == ir.RoleUser && isAudioMIME(media):
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return decodeAudioSource(ir.AudioSource{Type: "inline", MediaType: media, Data: p.InlineData.Data}, path, losses)
		case strings.HasPrefix(media, "image/"):
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return ir.ImageBlock{MediaType: media, Data: p.InlineData.Data}, losses, nil
		case media == "application/pdf":
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return ir.DocumentBlock{MediaType: media, Data: p.InlineData.Data}, losses, nil
		}
		return nil, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic,
			"Gemini part has no supported IR representation")}, nil
	}
	if p.FileData != nil {
		if p.ThoughtSignature != nil {
			return nil, nil, fmt.Errorf("gemini: %s media part must not carry a signature", path)
		}
		media := p.FileData.MimeType
		if media == "" {
			return nil, nil, fmt.Errorf("gemini: %s fileData requires mimeType", path)
		}
		if role != ir.RoleUser && isAudioMIME(media) {
			return nil, []ir.Loss{omittedAudioLoss(path, inResponse)}, nil
		}
		switch {
		case role == ir.RoleUser && isAudioMIME(media):
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return decodeAudioSource(ir.AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: p.FileData.FileURI, MediaType: media}, path, losses)
		case strings.HasPrefix(media, "image/"):
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return ir.ImageBlock{MediaType: media, URL: p.FileData.FileURI}, losses, nil
		case media == "application/pdf":
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return ir.DocumentBlock{URL: p.FileData.FileURI}, losses, nil
		}
		return nil, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic,
			"Gemini part has no supported IR representation")}, nil
	}
	if len(p.ExecutableCode) > 0 || len(p.CodeExecutionResult) > 0 || len(p.ToolCall) > 0 || len(p.ToolResponse) > 0 {
		return nil, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic,
			"Gemini server tool history has no IR equivalent")}, nil
	}
	if p.FunctionCall != nil {
		call := p.FunctionCall
		if call.Name == "" {
			return nil, nil, fmt.Errorf("gemini: %s functionCall requires a name", path)
		}
		input := "{}"
		if len(call.Args) > 0 {
			if trimmed := bytes.TrimSpace(call.Args); len(trimmed) == 0 || trimmed[0] != '{' {
				return nil, nil, fmt.Errorf("gemini: %s functionCall args must be a JSON object", path)
			} else {
				input = string(trimmed)
			}
		}
		id := call.ID
		if id == "" {
			id = o.toolID(ToolUseIDContext{
				ContentIndex: contentIndex, PartIndex: partIndex,
				Name: call.Name, Input: input,
			})
		}
		inputToken, err := json.Marshal(input)
		if err != nil {
			return nil, nil, fmt.Errorf("gemini: %s functionCall args: %w", path, err)
		}
		b := ir.ToolUseBlock{ID: id, Name: call.Name, Input: inputToken}
		if p.ThoughtSignature != nil {
			b.Signature = *p.ThoughtSignature
		}
		calls.add(b.ID, b.Name, call.ID)
		return b, losses, nil
	}
	// functionResponse
	fr := p.FunctionResponse
	if fr.Name == "" {
		return nil, nil, fmt.Errorf("gemini: %s functionResponse requires a name", path)
	}
	if len(fr.Response) == 0 {
		return nil, nil, fmt.Errorf("gemini: %s functionResponse requires response", path)
	}
	trimmed := bytes.TrimSpace(fr.Response)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil, fmt.Errorf("gemini: %s functionResponse.response must be a JSON object", path)
	}
	callID, err := calls.resolve(fr.ID, fr.Name)
	if err != nil {
		return nil, nil, err
	}
	text, isErr, err := decodeFunctionResponseText(trimmed)
	if err != nil {
		return nil, nil, fmt.Errorf("gemini: %s functionResponse.response: %w", path, err)
	}
	var content []ir.Block
	if text != "" || len(fr.Parts) == 0 {
		content = append(content, ir.TextBlock{Text: text})
	}
	for k := range fr.Parts {
		partPath := fmt.Sprintf("%s.functionResponse.parts[%d]", path, k)
		block, partLosses, err := decodeToolResultPart(&fr.Parts[k], partPath, role == ir.RoleUser, inResponse)
		if err != nil {
			return nil, nil, err
		}
		if block != nil {
			content = append(content, block)
		}
		losses = append(losses, partLosses...)
	}
	// Response content cannot carry native annotations (spec/15 §2), so the
	// original response text is remembered only on request decode.
	var native []ir.NativeAnnotation
	if role == ir.RoleUser {
		native = []ir.NativeAnnotation{{
			Source: "google", Kind: "function_response", Value: string(trimmed),
		}}
	}
	b := ir.ToolResultBlock{
		ToolUseID: callID,
		Content:   content,
		IsError:   isErr,
		Native:    native,
	}
	return b, losses, nil
}

// decodeToolResultPart maps one functionResponse.parts[] item. Only text and
// media map to IR; everything else is an unsupported-semantic loss.
func decodeToolResultPart(p *Part, path string, allowAudio, inResponse bool) (ir.Block, []ir.Loss, error) {
	if p.InlineData != nil && p.FileData != nil {
		return nil, nil, fmt.Errorf("gemini: %s carries multiple media sources", path)
	}
	losses := partFieldLosses(path, p)
	if p.Text != nil {
		return ir.TextBlock{Text: *p.Text}, losses, nil
	}
	if p.InlineData != nil {
		media := p.InlineData.MimeType
		if media == "" {
			return nil, nil, fmt.Errorf("gemini: %s inlineData requires mimeType", path)
		}
		switch {
		case isAudioMIME(media):
			if !allowAudio {
				return nil, []ir.Loss{omittedAudioLoss(path, inResponse)}, nil
			}
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return decodeAudioSource(ir.AudioSource{Type: "inline", MediaType: media, Data: p.InlineData.Data}, path, losses)
		case strings.HasPrefix(media, "image/"):
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return ir.ImageBlock{MediaType: media, Data: p.InlineData.Data}, losses, nil
		case media == "application/pdf":
			losses = append(losses, inlineMediaLosses(path, p.InlineData)...)
			return ir.DocumentBlock{MediaType: media, Data: p.InlineData.Data}, losses, nil
		}
	}
	if p.FileData != nil {
		media := p.FileData.MimeType
		if media == "" {
			return nil, nil, fmt.Errorf("gemini: %s fileData requires mimeType", path)
		}
		switch {
		case isAudioMIME(media):
			if !allowAudio {
				return nil, []ir.Loss{omittedAudioLoss(path, inResponse)}, nil
			}
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return decodeAudioSource(ir.AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: p.FileData.FileURI, MediaType: media}, path, losses)
		case strings.HasPrefix(media, "image/"):
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return ir.ImageBlock{MediaType: media, URL: p.FileData.FileURI}, losses, nil
		case media == "application/pdf":
			losses = append(losses, mediaExtraLosses(path, "fileData", p.FileData.Extra)...)
			return ir.DocumentBlock{URL: p.FileData.FileURI}, losses, nil
		}
	}
	return nil, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic,
		"Gemini part has no supported IR representation")}, nil
}

func decodeAudioSource(source ir.AudioSource, path string, losses []ir.Loss) (ir.Block, []ir.Loss, error) {
	if err := source.Validate(); err != nil {
		return nil, nil, fmt.Errorf("gemini: %s: %w", path, err)
	}
	return ir.AudioBlock{Source: source}, losses, nil
}

func decodeFunctionResponseText(raw []byte) (string, bool, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", false, err
	}
	if obj == nil {
		return "", false, fmt.Errorf("response must be a JSON object")
	}
	for _, key := range []string{"output", "error"} {
		if inner, ok := obj[key]; ok {
			trimmed := bytes.TrimSpace(inner)
			var text string
			if len(trimmed) > 0 && trimmed[0] == '"' && json.Unmarshal(inner, &text) == nil {
				return text, key == "error", nil
			}
			return canonicalText(inner), key == "error", nil
		}
	}
	return canonicalText(raw), false, nil
}

func canonicalText(raw []byte) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err == nil {
		return buf.String()
	}
	return string(bytes.TrimSpace(raw))
}

// coalesceSignedEmptyText folds a trailing empty signed text part into the
// preceding text block (spec/18 N-GM-4, F4) and returns each input part's
// final block index (-1 when the part produced no retained block).
func coalesceSignedEmptyText(partBlocks []ir.Block) ([]ir.Block, []int) {
	out := make([]ir.Block, 0, len(partBlocks))
	indexes := make([]int, len(partBlocks))
	for j := range indexes {
		indexes[j] = -1
	}
	for j, block := range partBlocks {
		if block == nil {
			continue
		}
		text, ok := block.(ir.TextBlock)
		if ok && text.Text == "" && text.Signature != "" && len(out) > 0 {
			if prev, prevOK := out[len(out)-1].(ir.TextBlock); prevOK && prev.Signature == "" {
				prev.Signature = text.Signature
				out[len(out)-1] = prev
				indexes[j] = len(out) - 1
				continue
			}
		}
		indexes[j] = len(out)
		out = append(out, block)
	}
	return out, indexes
}

// mergeScatteredToolResults groups each consecutive user run in one pass.
func mergeScatteredToolResults(messages []ir.Message) []ir.Message {
	out := make([]ir.Message, 0, len(messages))
	for start := 0; start < len(messages); {
		if messages[start].Role != ir.RoleUser {
			out = append(out, messages[start])
			start++
			continue
		}
		end, first, last := start, -1, -1
		for end < len(messages) && messages[end].Role == ir.RoleUser {
			if hasToolResult(messages[end].Content) {
				if first < 0 {
					first = end
				}
				last = end
			}
			end++
		}
		if first < 0 {
			out = append(out, messages[start:end]...)
		} else {
			mergeStart := first
			if mergeStart > start {
				mergeStart--
			}
			out = append(out, messages[start:mergeStart]...)
			merged := ir.Message{Role: ir.RoleUser}
			for i := mergeStart; i <= last; i++ {
				merged.Content = append(merged.Content, messages[i].Content...)
			}
			out = append(out, merged)
			out = append(out, messages[last+1:end]...)
		}
		start = end
	}
	return out
}

// orderToolResults restores call order inside an answering user message
// (INV-3): wire responses may arrive in any order, but IR tool results must
// follow the preceding assistant's tool_use order.
func orderToolResults(messages []ir.Message) error {
	const mismatch = "gemini: function responses do not match the preceding assistant calls"
	var order []string
	for i, message := range messages {
		if message.Role != ir.RoleUser {
			if len(order) > 0 || hasToolResult(message.Content) {
				return errors.New(mismatch)
			}
			for _, block := range message.Content {
				if call, ok := block.(ir.ToolUseBlock); ok {
					order = append(order, call.ID)
				}
			}
			continue
		}
		byID := make(map[string]ir.ToolResultBlock, len(messages[i].Content))
		var slots []int
		for j, block := range messages[i].Content {
			if result, ok := block.(ir.ToolResultBlock); ok {
				byID[result.ToolUseID] = result
				slots = append(slots, j)
			}
		}
		if len(slots) != len(order) || len(byID) != len(order) {
			return errors.New(mismatch)
		}
		if len(order) == 0 {
			continue
		}
		ordered := make([]ir.ToolResultBlock, 0, len(order))
		seen := make(map[string]bool, len(order))
		for _, id := range order {
			if seen[id] {
				return fmt.Errorf("gemini: duplicate function call IDs")
			}
			seen[id] = true
			result, ok := byID[id]
			if !ok {
				ordered = nil
				break
			}
			ordered = append(ordered, result)
		}
		if ordered == nil {
			return fmt.Errorf("gemini: function response belongs to another turn")
		}
		for k, slot := range slots {
			messages[i].Content[slot] = ordered[k]
		}
		order = order[:0]
	}
	if len(order) > 0 {
		return errors.New(mismatch)
	}
	return nil
}

func decodeTools(tools []Tool) ([]ir.Tool, []ir.Loss, error) {
	var out []ir.Tool
	var losses []ir.Loss
	for i := range tools {
		item := &tools[i]
		for j := range item.FunctionDeclarations {
			tool, l, err := decodeFunctionDeclaration(&item.FunctionDeclarations[j], i, j)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, tool)
			losses = append(losses, l...)
		}
		if len(item.FunctionDeclarations) == 0 && len(item.Extra) == 0 {
			return nil, nil, fmt.Errorf("gemini: tools[%d] carries no member", i)
		}
		keys := append([]string(nil), item.memberOrder...)
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			seen[key] = true
		}
		// Typed in-memory tools have no source order. Process any such keys
		// deterministically, after keys captured from a JSON source.
		var remaining []string
		for key := range item.Extra {
			if !seen[key] {
				remaining = append(remaining, key)
			}
		}
		sort.Strings(remaining)
		keys = append(keys, remaining...)
		for _, key := range keys {
			value, ok := item.Extra[key]
			if !ok {
				continue
			}
			// Build the one-member definition by hand: json.Marshal would
			// compact the raw value and lose the source number/escape spelling.
			var definition bytes.Buffer
			definition.WriteByte('{')
			keyJSON, err := json.Marshal(key)
			if err != nil {
				return nil, nil, err
			}
			definition.Write(keyJSON)
			definition.WriteByte(':')
			definition.Write(bytes.TrimSpace(value))
			definition.WriteByte('}')
			out = append(out, ir.Tool{
				Type: ir.ToolTypeNative, Name: key, Source: "google", Definition: definition.String(),
			})
		}
	}
	return out, losses, nil
}

func decodeFunctionDeclaration(decl *FunctionDeclaration, toolIndex, declIndex int) (ir.Tool, []ir.Loss, error) {
	path := fmt.Sprintf("tools[%d].functionDeclarations[%d]", toolIndex, declIndex)
	if decl.Name == "" {
		return ir.Tool{}, nil, fmt.Errorf("gemini: %s requires a name", path)
	}
	if len(decl.Parameters) > 0 && len(decl.ParametersJSONSchema) > 0 {
		return ir.Tool{}, nil, fmt.Errorf("gemini: %s carries both parameters and parametersJsonSchema", path)
	}
	if len(decl.Response) > 0 && len(decl.ResponseJSONSchema) > 0 {
		return ir.Tool{}, nil, fmt.Errorf("gemini: %s carries both response and responseJsonSchema", path)
	}
	tool := ir.Tool{Type: ir.ToolTypeFunction, Name: decl.Name}
	if decl.Description != nil {
		tool.Description = *decl.Description
	}
	var schemaParam string
	switch {
	case len(decl.Parameters) > 0:
		tool.InputSchema = append(json.RawMessage(nil), bytes.TrimSpace(decl.Parameters)...)
		schemaParam = "parameters"
	case len(decl.ParametersJSONSchema) > 0:
		tool.InputSchema = append(json.RawMessage(nil), bytes.TrimSpace(decl.ParametersJSONSchema)...)
		schemaParam = "parametersJsonSchema"
	default:
		tool.InputSchema = nil
	}
	var losses []ir.Loss
	if schemaParam != "" {
		tool.Native = append(tool.Native, ir.NativeAnnotation{
			Source: "google", Kind: "function_parameters",
			Value: strconv.Quote(schemaParam),
		})
	}
	if len(decl.Response) > 0 {
		tool.Native = append(tool.Native, ir.NativeAnnotation{
			Source: "google", Kind: "response_schema",
			Value: string(bytes.TrimSpace(decl.Response)),
		})
	}
	if len(decl.ResponseJSONSchema) > 0 {
		tool.Native = append(tool.Native, ir.NativeAnnotation{
			Source: "google", Kind: "response_json_schema",
			Value: string(bytes.TrimSpace(decl.ResponseJSONSchema)),
		})
	}
	for key := range decl.Extra {
		losses = append(losses, unmappedField(path+"."+key, key))
	}
	return tool, losses, nil
}

func decodeToolChoice(cfg *ToolConfig) (*ir.ToolChoice, []ir.Loss, error) {
	var losses []ir.Loss
	for key := range cfg.Extra {
		losses = append(losses, unmappedField("toolConfig."+key, key))
	}
	if cfg.FunctionCallingConfig == nil {
		return nil, losses, nil
	}
	fc := cfg.FunctionCallingConfig
	for key := range fc.Extra {
		losses = append(losses, unmappedField("toolConfig.functionCallingConfig."+key, key))
	}
	switch fc.Mode {
	case "", "AUTO", "MODE_UNSPECIFIED":
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, losses, nil
	case "NONE":
		return &ir.ToolChoice{Mode: ir.ToolChoiceNone}, losses, nil
	case "ANY":
		if len(fc.AllowedFunctionNames) == 1 {
			return &ir.ToolChoice{Mode: ir.ToolChoiceTool, Name: fc.AllowedFunctionNames[0]}, losses, nil
		}
		if len(fc.AllowedFunctionNames) > 1 {
			losses = append(losses, loss("toolConfig.functionCallingConfig.allowedFunctionNames",
				"allowedFunctionNames", ir.LossDegraded,
				"multiple allowed function names degrade to any"))
		}
		return &ir.ToolChoice{Mode: ir.ToolChoiceAny}, losses, nil
	case "VALIDATED":
		losses = append(losses, loss("toolConfig.functionCallingConfig.mode", "mode",
			ir.LossDegraded, "VALIDATED tool mode degrades to auto"))
		return &ir.ToolChoice{Mode: ir.ToolChoiceAuto}, losses, nil
	}
	return nil, nil, fmt.Errorf("gemini: unknown toolConfig mode %q", fc.Mode)
}

func budgetEffort(budget int64) string {
	switch {
	case budget <= 1024:
		return ir.ReasoningEffortMinimal
	case budget <= 2048:
		return ir.ReasoningEffortLow
	case budget <= 8192:
		return ir.ReasoningEffortMedium
	}
	return ir.ReasoningEffortHigh
}

func decodeParams(cfg *GenerationConfig) (ir.Params, []ir.NativeAnnotation, []ir.Loss, error) {
	var params ir.Params
	var native []ir.NativeAnnotation
	var losses []ir.Loss
	if cfg == nil {
		return params, native, nil, nil
	}
	params.Temperature = cfg.Temperature
	params.TopP = cfg.TopP
	params.MaxTokens = cfg.MaxOutputTokens
	params.StopSequences = append([]string(nil), cfg.StopSequences...)
	params.Logprobs = cfg.ResponseLogprobs
	if cfg.Logprobs != nil {
		top := int(*cfg.Logprobs)
		params.TopLogprobs = &top
	}
	if cfg.TopK != nil {
		native = append(native, ir.NativeAnnotation{
			Source: "google", Kind: "top_k", Value: strconv.FormatInt(*cfg.TopK, 10),
		})
	}
	if cfg.ThinkingConfig != nil {
		tc := cfg.ThinkingConfig
		if tc.ThinkingLevel != "" {
			level, ok := strings.ToLower(tc.ThinkingLevel), true
			switch level {
			case "minimal", "low", "medium", "high", "xhigh":
				params.ReasoningEffort = level
			default:
				ok = false
			}
			if !ok {
				return params, nil, nil, fmt.Errorf("gemini: unknown thinkingLevel %q", tc.ThinkingLevel)
			}
			native = append(native, ir.NativeAnnotation{
				Source: "google", Kind: "thinking_level", Value: strconv.Quote(tc.ThinkingLevel),
			})
		}
		if tc.ThinkingBudget != nil {
			ann := ir.NativeAnnotation{
				Source: "google", Kind: "thinking_budget",
				Value: strconv.FormatInt(*tc.ThinkingBudget, 10),
			}
			// N-NAT-3 §3.1: a budget without an explicit level approximates
			// Params.ReasoningEffort and records the projection so the same
			// face can restore the exact budget on re-encode.
			if tc.ThinkingLevel == "" {
				mapped := budgetEffort(*tc.ThinkingBudget)
				params.ReasoningEffort = mapped
				ann.Projection = &ir.NativeProjection{Origin: "budget", Effort: mapped}
			}
			native = append(native, ann)
		}
		if tc.IncludeThoughts != nil {
			native = append(native, ir.NativeAnnotation{
				Source: "google", Kind: "thinking_include_thoughts",
				Value: strconv.FormatBool(*tc.IncludeThoughts),
			})
		}
		for key := range tc.Extra {
			losses = append(losses, unmappedField("generationConfig.thinkingConfig."+key, key))
		}
	}
	if len(cfg.ResponseSchema) > 0 && len(cfg.ResponseJSONSchema) > 0 {
		return params, nil, nil, fmt.Errorf("gemini: generationConfig carries both responseSchema and responseJsonSchema")
	}
	if len(cfg.ResponseSchema) > 0 || len(cfg.ResponseJSONSchema) > 0 {
		schema := cfg.ResponseSchema
		kind := "response_schema"
		if len(cfg.ResponseJSONSchema) > 0 {
			schema = cfg.ResponseJSONSchema
			kind = "response_json_schema"
		}
		params.ResponseFormat = &ir.ResponseFormat{
			Type:   "json_schema",
			Schema: append(json.RawMessage(nil), bytes.TrimSpace(schema)...),
		}
		native = append(native, ir.NativeAnnotation{
			Source: "google", Kind: kind, Value: string(bytes.TrimSpace(schema)),
		})
	}
	switch cfg.ResponseMimeType {
	case "":
	case "application/json":
		if params.ResponseFormat == nil {
			params.ResponseFormat = &ir.ResponseFormat{Type: "json_object"}
		}
	case "text/plain":
		params.ResponseFormat = &ir.ResponseFormat{Type: "text"}
	case "text/x.enum":
		native = append(native, ir.NativeAnnotation{
			Source: "google", Kind: "text_enum_mime", Value: strconv.Quote(cfg.ResponseMimeType),
		})
	default:
		losses = append(losses, unmappedField("generationConfig.responseMimeType", "responseMimeType"))
	}
	if cfg.CandidateCount != nil {
		losses = append(losses, unmappedField("generationConfig.candidateCount", "candidateCount"))
	}
	if cfg.Seed != nil {
		losses = append(losses, unmappedField("generationConfig.seed", "seed"))
	}
	if cfg.PresencePenalty != nil {
		losses = append(losses, unmappedField("generationConfig.presencePenalty", "presencePenalty"))
	}
	if cfg.FrequencyPenalty != nil {
		losses = append(losses, unmappedField("generationConfig.frequencyPenalty", "frequencyPenalty"))
	}
	for key := range cfg.Extra {
		losses = append(losses, unmappedField("generationConfig."+key, key))
	}
	return params, native, losses, nil
}

// DecodeResponseWithSignatureBindings returns DecodeResponse's result plus
// non-document bindings at final response block positions.
func DecodeResponseWithSignatureBindings(wire *Response, opts ...Option) (*ir.Response, []ir.SignatureBinding, []ir.Loss, error) {
	resp, losses, err := DecodeResponse(wire, opts...)
	if err != nil {
		return nil, nil, losses, err
	}
	return resp, ir.ResponseSignatureBindings(resp, ir.SignatureOriginGenerateContent), losses, nil
}

// DecodeResponseJSONWithSignatureBindings returns DecodeResponseJSON's result plus
// non-document bindings at final response block positions.
func DecodeResponseJSONWithSignatureBindings(raw []byte, opts ...Option) (*ir.Response, []ir.SignatureBinding, []ir.Loss, error) {
	resp, losses, err := DecodeResponseJSON(raw, opts...)
	if err != nil {
		return nil, nil, losses, err
	}
	return resp, ir.ResponseSignatureBindings(resp, ir.SignatureOriginGenerateContent), losses, nil
}
