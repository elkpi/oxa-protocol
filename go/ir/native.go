package ir

import (
	"encoding/json"
	"fmt"
	"strings"
)

// NativeAnnotation represents a dialect-specific request option preserved across IR (spec/15).
type NativeAnnotation struct {
	Source     string            `json:"source"`
	Kind       string            `json:"kind"`
	Value      string            `json:"value"`
	Omission   *NativeOmission   `json:"omission,omitempty"`
	Projection *NativeProjection `json:"projection,omitempty"`
}

// NativeOmission describes the loss to report if the target face cannot represent this option.
type NativeOmission struct {
	Field  string     `json:"field"`
	Reason LossReason `json:"reason"`
	Detail string     `json:"detail,omitempty"`
}

// NativeProjection tracks the derivation of a common IR parameter from this native option.
type NativeProjection struct {
	Origin string `json:"origin"` // "budget" | "explicit"
	Effort string `json:"effort"`
}

// Known native annotation kinds and sources.
const (
	NativeKindThinkingMode            = "thinking_mode"
	NativeKindThinkingBudget          = "thinking_budget"
	NativeKindThinkingDisplay         = "thinking_display"
	NativeKindOutputEffort            = "output_effort"
	NativeKindCacheControl            = "cache_control"
	NativeKindContextManagement       = "context_management"
	NativeKindDeferLoading            = "defer_loading"
	NativeKindDocumentTitle           = "document_title"
	NativeKindDocumentContext         = "document_context"
	NativeKindDocumentCitations       = "document_citations"
	NativeKindContainer               = "container"
	NativeKindEagerInputStreaming     = "eager_input_streaming"
	NativeKindStore                   = "store"
	NativeKindStream                  = "stream"
	NativeKindStreamOptions           = "stream_options"
	NativeKindMaxCompletionTokens     = "max_completion_tokens"
	NativeKindTopK                    = "top_k"
	NativeKindDisableParallelToolUse  = "disable_parallel_tool_use"
	NativeKindPromptCacheKey          = "prompt_cache_key"
	NativeKindPromptCacheOptions      = "prompt_cache_options"
	NativeKindPromptCacheBreakpoint   = "prompt_cache_breakpoint"
	NativeKindSafetySettings          = "safety_settings"
	NativeKindThinkingIncludeThoughts = "thinking_include_thoughts"
	NativeKindFunctionResponse        = "function_response"
	NativeKindFunctionParameters      = "function_parameters"
	NativeKindResponseSchema          = "response_schema"
	NativeKindResponseJSONSchema      = "response_json_schema"
	NativeKindResponseMimeType        = "response_mime_type"
	NativeKindTextEnumMime            = "text_enum_mime"
	NativeKindThinkingLevel           = "thinking_level"
	NativeKindResumption              = "resumption"
)

// ResumptionLossDetail is the canonical spec/12 N-AN-25 cross-face loss detail
// for an Anthropic resumption token dropped on a target without resumption.
const ResumptionLossDetail = "Anthropic resumption token has no equivalent on the target face"

// ResumptionDecodeLossDetail is the spec/12 N-AN-25 decode loss detail for the
// Anthropic request resumption option.
const ResumptionDecodeLossDetail = "Anthropic resumption has no IR equivalent"

// ResumptionUnknownTypeLossDetail is the spec/12 N-AN-25 loss detail for an
// unknown response resumption type.
const ResumptionUnknownTypeLossDetail = "unknown Anthropic resumption type preserved as written"

// IncompleteContentLossDetail is the spec/12 N-AN-25 view-only loss detail for
// Anthropic incomplete_content.
const IncompleteContentLossDetail = "Anthropic incomplete_content is view-only and has no IR equivalent"

const (
	PromptCacheKeyLossDetail        = "Anthropic Messages has no prompt_cache_key parameter; prompt cache key is dropped"
	PromptCacheOptionsLossDetail    = "Anthropic Messages has no prompt_cache_options parameter; prompt cache options are dropped"
	PromptCacheBreakpointLossDetail = "Anthropic Messages has no prompt_cache_breakpoint parameter; prompt cache breakpoint is dropped"
)

const (
	NativeSourceAnthropic = "anthropic"
	NativeSourceOpenAI    = "openai"
	NativeSourceGoogle    = "google"
)

// LossFingerprint is a value-free, PII-safe structural identification of an ir.Loss.
type LossFingerprint struct {
	Path   string     `json:"path"`
	Field  string     `json:"field"`
	Reason LossReason `json:"reason"`
}

// FingerprintLosses returns value-free loss fingerprints up to limit.
// If limit <= 0 or limit >= len(losses), all fingerprints are returned.
func FingerprintLosses(losses []Loss, limit int) []LossFingerprint {
	n := len(losses)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]LossFingerprint, n)
	for i := 0; i < n; i++ {
		out[i] = LossFingerprint{
			Path:   losses[i].Path,
			Field:  losses[i].Field,
			Reason: losses[i].Reason,
		}
	}
	return out
}

// EagerInputStreamingLossDetail is the canonical spec/15 §3.6 capability-gap detail
// for tool eager input streaming dropped when crossing to a face without eager input streaming.
const EagerInputStreamingLossDetail = "target does not preserve eager tool input streaming semantics"

// StreamOptionsLossDetail is the canonical spec/15 §3.7 capability-gap detail
// for request stream options dropped when crossing to a face without final usage chunk support.
const StreamOptionsLossDetail = "target does not emit the requested final usage chunk"

// CacheControlLossDetail is the canonical spec/15 §3.2 capability-gap detail for
// Anthropic cache breakpoints dropped when crossing to a face without cache_control.
const CacheControlLossDetail = "anthropic-native cache breakpoint; the target face has no cache_control representation"

// DeferLoadingLossDetail is the canonical spec/15 §3.4 capability-gap detail for
// Anthropic deferred tool loading dropped when crossing to a face without deferred loading.
const DeferLoadingLossDetail = "deferred tool loading is a provider-side context-assembly instruction; the tool definition is unchanged and loads up front when the target has no tool search"

// DocumentTitleLossDetail is the canonical spec/15 §3.5 capability-gap detail
// for Anthropic document titles dropped with their whole block when crossing
// to a face without document support.
const DocumentTitleLossDetail = "anthropic-native document title; the target face has no document representation"

// DocumentContextLossDetail is the canonical spec/15 §3.5 capability-gap
// detail for Anthropic document context dropped with their whole block when
// crossing to a face without document support.
const DocumentContextLossDetail = "anthropic-native document context; the target face has no document representation"

// DocumentCitationsLossDetail is the canonical spec/15 §3.5 capability-gap
// detail for Anthropic document citations dropped with their whole block when
// crossing to a face without document support.
const DocumentCitationsLossDetail = "anthropic-native document citations; citations alter response semantics and the target face has no document representation"

type hostType int

const (
	hostRequest hostType = iota
	hostSystem
	hostContentBlock
	hostTool
)

// ValidateNativeRequest checks structural validity, singleton constraints, valid JSON value,
// and host authorization of all native annotations in the request.
func ValidateNativeRequest(req *Request) error {
	if req == nil {
		return nil
	}

	if err := validateAnnotations(req.Native, hostRequest); err != nil {
		return fmt.Errorf("ir: request native invalid: %w", err)
	}

	var budgetProj *NativeProjection
	var explicitProj *NativeProjection
	for _, n := range req.Native {
		if n.Projection != nil {
			switch n.Projection.Origin {
			case "budget":
				if n.Kind != NativeKindThinkingBudget {
					return fmt.Errorf("ir: budget projection is only allowed on thinking_budget")
				}
				if budgetProj != nil {
					return fmt.Errorf("ir: duplicate budget projection on request")
				}
				budgetProj = n.Projection
			case "explicit":
				if n.Kind != NativeKindOutputEffort {
					return fmt.Errorf("ir: explicit projection is only allowed on output_effort")
				}
				if explicitProj != nil {
					return fmt.Errorf("ir: duplicate explicit projection on request")
				}
				explicitProj = n.Projection
			default:
				return fmt.Errorf("ir: native projection origin %q invalid", n.Projection.Origin)
			}
			switch n.Projection.Effort {
			case "minimal", "low", "medium", "high", "xhigh", "max":
			default:
				return fmt.Errorf("ir: native projection effort %q invalid", n.Projection.Effort)
			}
		}
	}
	if budgetProj != nil && explicitProj != nil {
		return fmt.Errorf("ir: conflicting effort projections on request")
	}

	var hasBetweenTools, hasBudgetOrDisplay bool
	var hasDisableParallel bool
	for _, n := range req.Native {
		if n.Source == NativeSourceAnthropic {
			switch n.Kind {
			case NativeKindThinkingMode:
				if n.Value == `"between_tools"` {
					hasBetweenTools = true
				}
			case NativeKindThinkingBudget, NativeKindThinkingDisplay:
				hasBudgetOrDisplay = true
			case NativeKindDisableParallelToolUse:
				hasDisableParallel = true
			}
		}
	}
	if hasBetweenTools && hasBudgetOrDisplay {
		return fmt.Errorf("anthropic: cannot specify budget_tokens or display with thinking.type between_tools")
	}
	if hasDisableParallel {
		if req.ToolChoice == nil || req.ToolChoice.Mode == ToolChoiceNone {
			return fmt.Errorf("anthropic: cannot specify disable_parallel_tool_use when tool_choice is none or not specified")
		}
	}

	for i, sb := range req.System {
		if err := validateAnnotations(sb.Native, hostSystem); err != nil {
			return fmt.Errorf("ir: system[%d] native invalid: %w", i, err)
		}
	}

	for mIdx, msg := range req.Messages {
		for cIdx, blk := range msg.Content {
			if err := validateBlockAnnotations(blk, fmt.Sprintf("messages[%d].content[%d]", mIdx, cIdx)); err != nil {
				return err
			}
		}
	}

	for tIdx := range req.Tools {
		if err := validateToolNative(&req.Tools[tIdx], fmt.Sprintf("tools[%d]", tIdx)); err != nil {
			return err
		}
	}

	for gIdx, group := range req.ToolChangeGroups {
		for pIdx, part := range group.Parts {
			partPath := fmt.Sprintf("tool_change_groups[%d].parts[%d]", gIdx, pIdx)
			if err := validateNativeAtPath(part.Native, hostContentBlock, partPath); err != nil {
				return err
			}
			if part.Change == nil {
				continue
			}
			if err := validateToolAnnotations(part.Change.Native, partPath+".change"); err != nil {
				return err
			}
			if part.Change.Tool != nil {
				if err := validateToolNative(part.Change.Tool, partPath+".change.tool"); err != nil {
					return err
				}
			}
		}
	}

	for mIdx, msg := range req.Messages {
		for cIdx, blk := range msg.Content {
			compaction, ok := blk.(CompactionBlock)
			if !ok {
				continue
			}
			base := fmt.Sprintf("messages[%d].content[%d]", mIdx, cIdx)
			for k := range compaction.ToolChanges {
				change := &compaction.ToolChanges[k]
				changePath := fmt.Sprintf("%s.tool_changes[%d]", base, k)
				if err := validateToolAnnotations(change.Native, changePath); err != nil {
					return err
				}
				if change.Tool != nil {
					if err := validateToolNative(change.Tool, changePath+".tool"); err != nil {
						return err
					}
				}
			}
		}
	}

	return nil
}

// validateToolNative applies tool-host annotation rules to one tool, including
// the defer_loading/cache_control mutual exclusion (spec/15 s3.4). path is the
// IR path of the tool host for error messages.
func validateToolNative(tool *Tool, path string) error {
	return validateToolAnnotations(tool.Native, path)
}

func validateToolAnnotations(native []NativeAnnotation, path string) error {
	if err := validateNativeAtPath(native, hostTool, path); err != nil {
		return err
	}
	var hasCacheControl, hasDeferLoading bool
	for _, n := range native {
		if n.Source == NativeSourceAnthropic {
			switch n.Kind {
			case NativeKindCacheControl:
				hasCacheControl = true
			case NativeKindDeferLoading:
				hasDeferLoading = true
			}
		}
	}
	if hasCacheControl && hasDeferLoading {
		return fmt.Errorf("ir: %s: cannot specify both defer_loading and cache_control", path)
	}
	return nil
}

func validateNativeAtPath(annotations []NativeAnnotation, host hostType, path string) error {
	if err := validateAnnotations(annotations, host); err == nil {
		return nil
	}
	for i := range annotations {
		if err := validateAnnotations(annotations[:i+1], host); err != nil {
			return fmt.Errorf("ir: %s.native[%d]: invalid native annotation", path, i)
		}
	}
	return fmt.Errorf("ir: %s.native: invalid native annotations", path)
}

func validateAnnotations(annotations []NativeAnnotation, host hostType) error {
	seen := make(map[string]bool)
	for i, ann := range annotations {
		if ann.Source == "" {
			return fmt.Errorf("annotation[%d] source cannot be empty", i)
		}
		if ann.Kind == "" {
			return fmt.Errorf("annotation[%d] kind cannot be empty", i)
		}
		if !validJSONTextString(ann.Value) {
			var js json.RawMessage
			if err := json.Unmarshal([]byte(ann.Value), &js); err != nil {
				return fmt.Errorf("annotation[%d] value is not valid JSON text: %w", i, err)
			}
		}
		if ann.Omission != nil {
			if ann.Omission.Field == "" {
				return fmt.Errorf("annotation[%d] omission field cannot be empty", i)
			}
			switch ann.Omission.Reason {
			case LossUnmappedField, LossUnmappedValue, LossUnsupportedSemantic, LossDegraded:
			default:
				return fmt.Errorf("annotation[%d] omission reason %q invalid", i, ann.Omission.Reason)
			}
		}

		key := ann.Source + ":" + ann.Kind
		if seen[key] {
			return fmt.Errorf("duplicate native annotation for %s", key)
		}
		seen[key] = true

		switch ann.Source {
		case NativeSourceAnthropic:
			switch ann.Kind {
			case NativeKindThinkingMode:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var str string
				if err := json.Unmarshal([]byte(ann.Value), &str); err != nil {
					return fmt.Errorf("anthropic thinking_mode value must be a JSON string: %w", err)
				}
				if str != "adaptive" && str != "enabled" && str != "disabled" && str != "between_tools" {
					return fmt.Errorf("invalid thinking_mode %q", str)
				}
			case NativeKindTopK:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var k int64
				if err := json.Unmarshal([]byte(ann.Value), &k); err != nil || k < 0 || k > 9007199254740991 {
					return fmt.Errorf("invalid top_k %s", ann.Value)
				}
			case NativeKindDisableParallelToolUse:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var b bool
				if err := json.Unmarshal([]byte(ann.Value), &b); err != nil {
					return fmt.Errorf("invalid disable_parallel_tool_use %s", ann.Value)
				}
			case NativeKindThinkingBudget:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var budget int64
				if err := json.Unmarshal([]byte(ann.Value), &budget); err != nil || budget <= 0 {
					return fmt.Errorf("anthropic thinking_budget must be a positive integer")
				}
			case NativeKindThinkingDisplay:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var str string
				if err := json.Unmarshal([]byte(ann.Value), &str); err != nil || (str != "summarized" && str != "omitted" && str != "updates") {
					return fmt.Errorf("invalid thinking_display %s", ann.Value)
				}
			case NativeKindOutputEffort:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var str string
				if err := json.Unmarshal([]byte(ann.Value), &str); err != nil || (str != "low" && str != "medium" && str != "high" && str != "xhigh" && str != "max") {
					return fmt.Errorf("invalid output_effort %s", ann.Value)
				}
			case NativeKindContextManagement:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var obj map[string]any
				if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil {
					return fmt.Errorf("invalid context_management %s", ann.Value)
				}
				if _, ok := obj["edits"].([]any); !ok {
					return fmt.Errorf("context_management requires edits array")
				}
			case NativeKindCacheControl:
				var obj map[string]any
				if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil || obj["type"] != "ephemeral" {
					return fmt.Errorf("invalid cache_control object")
				}
				if ttl, ok := obj["ttl"]; ok {
					if ttl != "5m" && ttl != "1h" {
						return fmt.Errorf("invalid cache_control ttl")
					}
				}
			case NativeKindDocumentTitle, NativeKindDocumentContext:
				if host != hostContentBlock {
					return fmt.Errorf("anthropic %s is only allowed on content blocks", ann.Kind)
				}
				var parsed any
				if err := json.Unmarshal([]byte(ann.Value), &parsed); err != nil {
					return fmt.Errorf("anthropic %s value must be a JSON string", ann.Kind)
				}
				if _, isString := parsed.(string); !isString {
					return fmt.Errorf("anthropic %s value must be a JSON string", ann.Kind)
				}
			case NativeKindDocumentCitations:
				if host != hostContentBlock {
					return fmt.Errorf("anthropic %s is only allowed on content blocks", ann.Kind)
				}
				var parsed any
				if err := json.Unmarshal([]byte(ann.Value), &parsed); err != nil {
					return fmt.Errorf("anthropic %s value must be a JSON object", ann.Kind)
				}
				obj, isObject := parsed.(map[string]any)
				if !isObject {
					return fmt.Errorf("anthropic %s value must be a JSON object", ann.Kind)
				}
				if enabled, ok := obj["enabled"]; ok {
					if _, isBool := enabled.(bool); !isBool {
						return fmt.Errorf("anthropic %s enabled must be a boolean", ann.Kind)
					}
				}
			case NativeKindDeferLoading:
				if host != hostTool {
					return fmt.Errorf("anthropic %s is only allowed on Tool", ann.Kind)
				}
				var b bool
				if err := json.Unmarshal([]byte(ann.Value), &b); err != nil || !b {
					return fmt.Errorf("invalid defer_loading %s", ann.Value)
				}
			case NativeKindEagerInputStreaming:
				if host != hostTool {
					return fmt.Errorf("anthropic %s is only allowed on Tool", ann.Kind)
				}
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed != "true" && trimmed != "false" {
					return fmt.Errorf("invalid eager_input_streaming %s", ann.Value)
				}
			case NativeKindResumption:
				if host != hostRequest {
					return fmt.Errorf("anthropic %s is only allowed on Request", ann.Kind)
				}
				var obj map[string]json.RawMessage
				if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil || obj == nil {
					return fmt.Errorf("invalid resumption %s", ann.Value)
				}
				for k := range obj {
					if k != "type" && k != "token" {
						return fmt.Errorf("invalid resumption member %q", k)
					}
				}
				var typ string
				if err := json.Unmarshal(obj["type"], &typ); err != nil || (typ != "enabled" && typ != "disabled") {
					return fmt.Errorf("invalid resumption type %s", ann.Value)
				}
				if rawToken, ok := obj["token"]; ok {
					if typ == "disabled" {
						return fmt.Errorf("resumption token is not allowed with disabled")
					}
					var token string
					if err := json.Unmarshal(rawToken, &token); err != nil {
						return fmt.Errorf("invalid resumption token %s", ann.Value)
					}
				}
			default:
			}
		case NativeSourceOpenAI:
			switch ann.Kind {
			case NativeKindMaxCompletionTokens:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				if strings.TrimSpace(ann.Value) != "true" {
					return fmt.Errorf("invalid max_completion_tokens %s", ann.Value)
				}
			case NativeKindStore:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed != "true" && trimmed != "false" && trimmed != "null" {
					return fmt.Errorf("invalid store %s", ann.Value)
				}
			case NativeKindStream:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed != "true" && trimmed != "false" && trimmed != "null" {
					return fmt.Errorf("invalid stream %s", ann.Value)
				}
			case NativeKindStreamOptions:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed == "null" {
					// explicit null is allowed
				} else {
					var obj map[string]json.RawMessage
					if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil || obj == nil {
						return fmt.Errorf("invalid stream_options %s", ann.Value)
					}
					for k, v := range obj {
						vTrimmed := strings.TrimSpace(string(v))
						if k == "include_usage" || k == "include_obfuscation" {
							if vTrimmed != "true" && vTrimmed != "false" {
								return fmt.Errorf("invalid stream_options %s: %s must be a boolean", ann.Value, k)
							}
						}
					}
				}
			case NativeKindPromptCacheKey:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				var str *string
				if err := json.Unmarshal([]byte(ann.Value), &str); err != nil || str == nil {
					return fmt.Errorf("invalid prompt_cache_key %s", ann.Value)
				}
			case NativeKindPromptCacheOptions:
				if host != hostRequest {
					return fmt.Errorf("openai %s is only allowed on Request", ann.Kind)
				}
				trimmed := strings.TrimSpace(ann.Value)
				if trimmed != "null" {
					var obj map[string]any
					if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil {
						return fmt.Errorf("invalid prompt_cache_options %s", ann.Value)
					}
				}
			case NativeKindPromptCacheBreakpoint:
				if host != hostContentBlock && host != hostSystem {
					return fmt.Errorf("openai %s is only allowed on content or system blocks", ann.Kind)
				}
				var obj map[string]any
				if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil || obj == nil {
					return fmt.Errorf("invalid prompt_cache_breakpoint %s", ann.Value)
				}
			case NativeKindContainer:
				if host != hostTool {
					return fmt.Errorf("openai container is only allowed on Tool")
				}
				if !validContainerAnnotationString(ann.Value) {
					var obj struct {
						Path []struct {
							Type        string `json:"type"`
							Name        string `json:"name"`
							Description string `json:"description,omitempty"`
						} `json:"path"`
					}
					if err := json.Unmarshal([]byte(ann.Value), &obj); err != nil {
						var str string
						if err := json.Unmarshal([]byte(ann.Value), &str); err != nil {
							return fmt.Errorf("openai container value must be valid JSON: %w", err)
						}
					}
				}
			case NativeKindDeferLoading:
				if host != hostTool {
					return fmt.Errorf("openai defer_loading is only allowed on Tool")
				}
				var b bool
				if err := json.Unmarshal([]byte(ann.Value), &b); err != nil || !b {
					return fmt.Errorf("invalid defer_loading %s", ann.Value)
				}
			default:
			}
		}
	}
	return nil
}

// ValidatePromptCacheOptionsObject checks the known prompt_cache_options
// attributes (spec/15 §3.7): mode must be "implicit" or "explicit" when
// present and ttl must be "30m" when present. Face decoders wrap the error
// with their own face prefix.
func ValidatePromptCacheOptionsObject(m map[string]any) error {
	if mode, ok := m["mode"]; ok {
		s, isStr := mode.(string)
		if !isStr {
			return fmt.Errorf("prompt_cache_options.mode must be a string")
		}
		if s != "implicit" && s != "explicit" {
			return fmt.Errorf("prompt_cache_options.mode must be 'implicit' or 'explicit'")
		}
	}
	if ttl, ok := m["ttl"]; ok {
		s, isStr := ttl.(string)
		if !isStr {
			return fmt.Errorf("prompt_cache_options.ttl must be a string")
		}
		if s != "30m" {
			return fmt.Errorf("prompt_cache_options.ttl must be '30m'")
		}
	}
	return nil
}

// ValidatePromptCacheBreakpointObject checks the known
// prompt_cache_breakpoint attributes (spec/15 §3.7): mode must be "explicit"
// when present and ttl must be "30m" or "12h" when present.
func ValidatePromptCacheBreakpointObject(m map[string]any) error {
	if mode, ok := m["mode"]; ok {
		s, isStr := mode.(string)
		if !isStr {
			return fmt.Errorf("prompt_cache_breakpoint.mode must be a string")
		}
		if s != "explicit" {
			return fmt.Errorf("prompt_cache_breakpoint.mode must be 'explicit'")
		}
	}
	if ttl, ok := m["ttl"]; ok {
		s, isStr := ttl.(string)
		if !isStr {
			return fmt.Errorf("prompt_cache_breakpoint.ttl must be a string")
		}
		if s != "30m" && s != "12h" {
			return fmt.Errorf("prompt_cache_breakpoint.ttl must be '30m' or '12h'")
		}
	}
	return nil
}

func validateBlockAnnotations(b Block, path string) error {
	var nat []NativeAnnotation
	allowBreakpoint := true
	switch blk := b.(type) {
	case TextBlock:
		nat = blk.Native
	case ImageBlock:
		nat = blk.Native
	case DocumentBlock:
		nat = blk.Native
	case AudioBlock:
		nat = blk.Native
		allowBreakpoint = false
	case ToolUseBlock:
		nat = blk.Native
		allowBreakpoint = false
	case ToolResultBlock:
		nat = blk.Native
		allowBreakpoint = false
		for k, child := range blk.Content {
			if err := validateBlockAnnotations(child, fmt.Sprintf("%s.content[%d]", path, k)); err != nil {
				return err
			}
		}
	case ThinkingBlock:
		nat = blk.Native
		allowBreakpoint = false
	case RedactedThinkingBlock:
		nat = blk.Native
		allowBreakpoint = false
	case EncryptedContentBlock:
		nat = blk.Native
		allowBreakpoint = false
	case ToolReferenceBlock:
		nat = blk.Native
		allowBreakpoint = false
	case CompactionBlock:
		nat = blk.Native
		allowBreakpoint = false
	case CustomToolUseBlock:
		nat = blk.Native
		allowBreakpoint = false
	case CustomToolResultBlock:
		nat = blk.Native
		allowBreakpoint = false
		for k, child := range blk.Output.Content {
			if err := validateBlockAnnotations(child, fmt.Sprintf("%s.output.content[%d]", path, k)); err != nil {
				return err
			}
		}
	case ApplyPatchToolUseBlock:
		nat = blk.Native
		allowBreakpoint = false
	case ApplyPatchToolResultBlock:
		nat = blk.Native
		allowBreakpoint = false
	}
	if err := validateAnnotations(nat, hostContentBlock); err != nil {
		return fmt.Errorf("ir: %s native invalid: %w", path, err)
	}
	if !allowBreakpoint {
		for i, n := range nat {
			if n.Source == NativeSourceOpenAI && n.Kind == NativeKindPromptCacheBreakpoint {
				return fmt.Errorf("ir: %s.native[%d]: openai prompt_cache_breakpoint is only allowed on text, image, or document blocks", path, i)
			}
		}
	}
	return nil
}

// OmittedNativeRequestLosses computes all losses resulting from omitting unsupported native annotations
// when targeting a face (such as "chatcompletions" or "responses").
func OmittedNativeRequestLosses(req *Request, target string) ([]Loss, error) {
	if req == nil {
		return nil, nil
	}
	if err := ValidateNativeRequest(req); err != nil {
		return nil, err
	}

	var losses []Loss

	// Check if request has an active, unedited budget projection
	hasActiveBudgetProj := false
	for _, n := range req.Native {
		if n.Source == NativeSourceAnthropic && n.Kind == NativeKindThinkingBudget && n.Projection != nil {
			if n.Projection.Origin == "budget" && n.Projection.Effort == req.Params.ReasoningEffort {
				hasActiveBudgetProj = true
				break
			}
		}
	}

	// 1. Request.Native
	for i, ann := range req.Native {
		path := fmt.Sprintf("native[%d]", i)
		losses = appendAnnotationLoss(losses, ann, path, hasActiveBudgetProj, req.Params.ReasoningEffort, target, false)
	}

	// 2. System blocks
	for sIdx, sb := range req.System {
		for i, ann := range sb.Native {
			path := fmt.Sprintf("system[%d].native[%d]", sIdx, i)
			losses = appendAnnotationLoss(losses, ann, path, false, "", target, true)
		}
	}

	// 3. Messages & Content blocks (depth-first)
	for mIdx, msg := range req.Messages {
		for cIdx, blk := range msg.Content {
			basePath := fmt.Sprintf("messages[%d].content[%d]", mIdx, cIdx)
			if _, ok := blk.(DocumentBlock); ok && msg.Role != RoleUser {
				continue
			}
			losses = collectBlockOmissionLosses(losses, blk, basePath, target, msg.Role == RoleUser)
		}
	}

	// 4. Tools
	for tIdx, tool := range req.Tools {
		for i, ann := range tool.Native {
			path := fmt.Sprintf("tools[%d].native[%d]", tIdx, i)
			losses = appendAnnotationLoss(losses, ann, path, false, "", target, false)
		}
	}

	return losses, nil
}

// audioRetainedOnTarget reports whether the source survives the target
// encoder. A dropped audio block absorbs its annotations into the block loss;
// a retained one reports them individually (spec/15 §4.1).
func audioRetainedOnTarget(source AudioSource, target string) bool {
	switch target {
	case "responses":
		return source.Type == "inline" || isOpenAIFileReference(source)
	case "gemini":
		return source.Type == "inline" || isGeminiFileReference(source)
	case "interactions":
		return source.Type == "inline"
	case "chatcompletions":
		if source.Type != "inline" {
			return false
		}
		switch strings.ToLower(source.MediaType) {
		case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave",
			"audio/mpeg", "audio/mp3":
			return true
		}
	}
	return false
}

func collectBlockOmissionLosses(losses []Loss, b Block, path string, target string, breakpointHost bool) []Loss {
	var nat []NativeAnnotation
	var children []Block
	switch blk := b.(type) {
	case TextBlock:
		nat = blk.Native
	case ImageBlock:
		nat = blk.Native
	case DocumentBlock:
		alt := blk.Text != "" || blk.ContentText != "" || len(blk.Content) > 0
		switch target {
		case "chatcompletions":
			if alt || blk.URL != "" || (blk.MediaType != "" && blk.MediaType != "application/pdf") {
				return losses
			}
		case "responses":
			if alt {
				return losses
			}
		}
		nat = blk.Native
	case AudioBlock:
		if !audioRetainedOnTarget(blk.Source, target) {
			return losses
		}
		nat = blk.Native
	case ToolUseBlock:
		nat = blk.Native
	case ToolResultBlock:
		nat = blk.Native
		children = blk.Content
	case ThinkingBlock:
		nat = blk.Native
	case RedactedThinkingBlock:
		nat = blk.Native
	case EncryptedContentBlock:
		nat = blk.Native
	case ToolReferenceBlock:
		// N-AN-21: when the whole block is dropped crossing to a face
		// without tool reference support, its annotations are part of the
		// whole-block loss and are not reported a second time.
		if target != "anthropic" {
			return losses
		}
		nat = blk.Native
	case CompactionBlock:
		if target != "anthropic" {
			return losses
		}
		nat = blk.Native
	case CustomToolUseBlock:
		nat = blk.Native
	case CustomToolResultBlock:
		nat = blk.Native
		children = blk.Output.Content
	case ApplyPatchToolUseBlock:
		nat = blk.Native
	case ApplyPatchToolResultBlock:
		nat = blk.Native
	}

	for i, ann := range nat {
		p := fmt.Sprintf("%s.native[%d]", path, i)
		host := false
		if breakpointHost {
			switch b.(type) {
			case TextBlock, ImageBlock, DocumentBlock:
				host = true
			}
		}
		losses = appendAnnotationLoss(losses, ann, p, false, "", target, host)
	}

	for k, child := range children {
		if _, ok := child.(DocumentBlock); ok {
			continue
		}
		if _, ok := child.(AudioBlock); ok && (target == "chatcompletions" || target == "interactions") {
			continue // These faces drop tool-result audio regardless of MIME.
		}
		childPath := fmt.Sprintf("%s.content[%d]", path, k)
		if _, ok := b.(CustomToolResultBlock); ok {
			childPath = fmt.Sprintf("%s.output[%d]", path, k)
		}
		losses = collectBlockOmissionLosses(losses, child, childPath, target, false)
	}
	return losses
}

// AudioNativeOmissionLosses reports annotations on a retained audio block.
func AudioNativeOmissionLosses(block AudioBlock, path, target string) []Loss {
	return collectBlockOmissionLosses(nil, block, path, target, false)
}

func appendAnnotationLoss(losses []Loss, ann NativeAnnotation, path string, hasActiveBudgetProj bool, currentEffort string, target string, breakpointHost bool) []Loss {
	if ann.Source == NativeSourceOpenAI {
		switch ann.Kind {
		case NativeKindMaxCompletionTokens, NativeKindStream:
			return losses
		case NativeKindStore:
			if target == "chatcompletions" || target == "responses" {
				return losses
			}
			var b bool
			if err := json.Unmarshal([]byte(ann.Value), &b); err == nil && b {
				field := "store"
				reason := LossUnsupportedSemantic
				detail := "target does not support output retention"
				if ann.Omission != nil {
					if ann.Omission.Field != "" {
						field = ann.Omission.Field
					}
					if ann.Omission.Reason != "" {
						reason = ann.Omission.Reason
					}
					if ann.Omission.Detail != "" {
						detail = ann.Omission.Detail
					}
				}
				return append(losses, Loss{
					Path:   path,
					Field:  field,
					Reason: reason,
					Detail: detail,
				})
			}
			return losses
		case NativeKindStreamOptions:
			if target == "chatcompletions" {
				return losses
			}
			var so struct {
				IncludeUsage *bool `json:"include_usage"`
			}
			if err := json.Unmarshal([]byte(ann.Value), &so); err == nil && so.IncludeUsage != nil && *so.IncludeUsage {
				field := "stream_options"
				reason := LossDegraded
				detail := StreamOptionsLossDetail
				if ann.Omission != nil {
					if ann.Omission.Field != "" {
						field = ann.Omission.Field
					}
					if ann.Omission.Reason != "" {
						reason = ann.Omission.Reason
					}
					if ann.Omission.Detail != "" {
						detail = ann.Omission.Detail
					}
				}
				return append(losses, Loss{
					Path:   path,
					Field:  field,
					Reason: reason,
					Detail: detail,
				})
			}
			return losses
		case NativeKindPromptCacheKey:
			if target == "chatcompletions" || target == "responses" {
				return losses
			}
			field := "prompt_cache_key"
			reason := LossUnmappedField
			detail := PromptCacheKeyLossDetail
			if ann.Omission != nil {
				if ann.Omission.Field != "" {
					field = ann.Omission.Field
				}
				if ann.Omission.Reason != "" {
					reason = ann.Omission.Reason
				}
				if ann.Omission.Detail != "" {
					detail = ann.Omission.Detail
				}
			}
			return append(losses, Loss{
				Path:   path,
				Field:  field,
				Reason: reason,
				Detail: detail,
			})
		case NativeKindPromptCacheOptions:
			if target == "chatcompletions" || target == "responses" {
				return losses
			}
			field := "prompt_cache_options"
			reason := LossUnmappedField
			detail := PromptCacheOptionsLossDetail
			if ann.Omission != nil {
				if ann.Omission.Field != "" {
					field = ann.Omission.Field
				}
				if ann.Omission.Reason != "" {
					reason = ann.Omission.Reason
				}
				if ann.Omission.Detail != "" {
					detail = ann.Omission.Detail
				}
			}
			return append(losses, Loss{
				Path:   path,
				Field:  field,
				Reason: reason,
				Detail: detail,
			})
		case NativeKindPromptCacheBreakpoint:
			if target == "chatcompletions" || target == "responses" {
				return losses
			}
			if target == "anthropic" && breakpointHost {
				return append(losses, BreakpointTranslationLosses(ann.Value, path)...)
			}
			field := "prompt_cache_breakpoint"
			reason := LossUnmappedField
			detail := PromptCacheBreakpointLossDetail
			if ann.Omission != nil {
				if ann.Omission.Field != "" {
					field = ann.Omission.Field
				}
				if ann.Omission.Reason != "" {
					reason = ann.Omission.Reason
				}
				if ann.Omission.Detail != "" {
					detail = ann.Omission.Detail
				}
			}
			return append(losses, Loss{
				Path:   path,
				Field:  field,
				Reason: reason,
				Detail: detail,
			})
		default:
			if target == "responses" {
				return losses
			}
			if ann.Omission != nil {
				return append(losses, Loss{
					Path:   path,
					Field:  ann.Omission.Field,
					Reason: ann.Omission.Reason,
					Detail: ann.Omission.Detail,
				})
			}
			return losses
		}
	}
	if ann.Source == NativeSourceGoogle {
		switch ann.Kind {
		case NativeKindFunctionResponse, NativeKindFunctionParameters,
			NativeKindResponseSchema, NativeKindResponseJSONSchema,
			NativeKindResponseMimeType, NativeKindTextEnumMime, NativeKindThinkingLevel:
			return losses
		case NativeKindSafetySettings:
			return append(losses, Loss{Path: path, Field: "safety_settings",
				Reason: LossUnsupportedSemantic,
				Detail: "Gemini safety settings have no target equivalent"})
		case NativeKindThinkingIncludeThoughts:
			return append(losses, Loss{Path: path, Field: "thinking_include_thoughts",
				Reason: LossUnmappedField,
				Detail: "Gemini thinking includeThoughts has no target equivalent"})
		case NativeKindTopK:
			if target == "anthropic" {
				return losses
			}
			return append(losses, Loss{Path: path, Field: "top_k",
				Reason: LossUnmappedField, Detail: "Gemini topK has no target equivalent"})
		case NativeKindThinkingBudget:
			if ann.Projection != nil && ann.Projection.Origin == "budget" {
				return append(losses, Loss{Path: path, Field: "thinking_budget",
					Reason: LossDegraded, Detail: "thinking budget was projected to a reasoning effort"})
			}
			return append(losses, Loss{Path: path, Field: "thinking_budget",
				Reason: LossUnmappedField, Detail: "thinking budget has no field when a thinking level is set"})
		}
		return losses
	}
	if ann.Source != NativeSourceAnthropic {
		// Unknown source
		return append(losses, Loss{
			Path:   path,
			Field:  "source",
			Reason: LossUnsupportedSemantic,
			Detail: fmt.Sprintf("unsupported native option source %q", ann.Source),
		})
	}

	switch ann.Kind {
	case NativeKindOutputEffort:
		// Effort is mapped to common IR ReasoningEffort; no omission loss.
		return losses

	case NativeKindResumption:
		if target == "anthropic" {
			return losses
		}
		if ann.Omission != nil {
			field := ann.Omission.Field
			if field == "" {
				field = "resumption"
			}
			reason := ann.Omission.Reason
			if reason == "" {
				reason = LossUnsupportedSemantic
			}
			detail := ann.Omission.Detail
			if detail == "" {
				detail = ResumptionLossDetail
			}
			return append(losses, Loss{Path: path, Field: field, Reason: reason, Detail: detail})
		}
		return append(losses, Loss{Path: path, Field: "resumption",
			Reason: LossUnsupportedSemantic, Detail: ResumptionLossDetail})

	case NativeKindThinkingMode:
		if hasActiveBudgetProj {
			// Mode loss is covered by the budget degraded loss.
			return losses
		}
		if ann.Omission != nil {
			return append(losses, Loss{
				Path:   path,
				Field:  ann.Omission.Field,
				Reason: ann.Omission.Reason,
				Detail: ann.Omission.Detail,
			})
		}
		return append(losses, Loss{
			Path:   path,
			Field:  "type",
			Reason: LossUnmappedField,
		})

	case NativeKindThinkingBudget:
		if ann.Projection != nil && ann.Projection.Origin == "budget" {
			if ann.Projection.Effort == currentEffort {
				// Valid budget projection: emit budget degraded loss
				if ann.Omission != nil {
					return append(losses, Loss{
						Path:   path,
						Field:  ann.Omission.Field,
						Reason: ann.Omission.Reason,
						Detail: ann.Omission.Detail,
					})
				}
			}
			// If edited (ann.Projection.Effort != currentEffort), stale budget is suppressed.
			return losses
		}
		// Enabled budget + explicit effort: emit omission loss (unmapped-field)
		if ann.Omission != nil {
			return append(losses, Loss{
				Path:   path,
				Field:  ann.Omission.Field,
				Reason: ann.Omission.Reason,
				Detail: ann.Omission.Detail,
			})
		}

	case NativeKindCacheControl:
		if breakpointHost && (target == "chatcompletions" || target == "responses") {
			return append(losses, CacheControlTranslationLosses(ann.Value, path)...)
		}
		field := "cache_control"
		reason := LossUnmappedField
		detail := CacheControlLossDetail
		if ann.Omission != nil {
			if ann.Omission.Field != "" {
				field = ann.Omission.Field
			}
			if ann.Omission.Reason != "" {
				reason = ann.Omission.Reason
			}
			if ann.Omission.Detail != "" {
				detail = ann.Omission.Detail
			}
		}
		return append(losses, Loss{
			Path:   path,
			Field:  field,
			Reason: reason,
			Detail: detail,
		})

	case NativeKindDeferLoading:
		if target == "responses" || target == "anthropic" {
			return losses
		}
		field := "defer_loading"
		reason := LossDegraded
		detail := DeferLoadingLossDetail
		if ann.Omission != nil {
			if ann.Omission.Field != "" {
				field = ann.Omission.Field
			}
			if ann.Omission.Reason != "" {
				reason = ann.Omission.Reason
			}
			if ann.Omission.Detail != "" {
				detail = ann.Omission.Detail
			}
		}
		return append(losses, Loss{
			Path:   path,
			Field:  field,
			Reason: reason,
			Detail: detail,
		})

	case NativeKindEagerInputStreaming:
		if target == "anthropic" {
			return losses
		}
		var b bool
		if err := json.Unmarshal([]byte(ann.Value), &b); err == nil && b {
			field := "eager_input_streaming"
			reason := LossDegraded
			detail := EagerInputStreamingLossDetail
			if ann.Omission != nil {
				if ann.Omission.Field != "" {
					field = ann.Omission.Field
				}
				if ann.Omission.Reason != "" {
					reason = ann.Omission.Reason
				}
				if ann.Omission.Detail != "" {
					detail = ann.Omission.Detail
				}
			}
			return append(losses, Loss{
				Path:   path,
				Field:  field,
				Reason: reason,
				Detail: detail,
			})
		}
		return losses

	case NativeKindTopK:
		field := "top_k"
		reason := LossUnmappedField
		var detail string
		if ann.Omission != nil {
			if ann.Omission.Field != "" {
				field = ann.Omission.Field
			}
			if ann.Omission.Reason != "" {
				reason = ann.Omission.Reason
			}
			if ann.Omission.Detail != "" {
				detail = ann.Omission.Detail
			}
		}
		return append(losses, Loss{
			Path:   path,
			Field:  field,
			Reason: reason,
			Detail: detail,
		})

	case NativeKindDisableParallelToolUse:
		field := "disable_parallel_tool_use"
		reason := LossUnmappedField
		var detail string
		if ann.Omission != nil {
			if ann.Omission.Field != "" {
				field = ann.Omission.Field
			}
			if ann.Omission.Reason != "" {
				reason = ann.Omission.Reason
			}
			if ann.Omission.Detail != "" {
				detail = ann.Omission.Detail
			}
		}
		return append(losses, Loss{
			Path:   path,
			Field:  field,
			Reason: reason,
			Detail: detail,
		})

	case NativeKindThinkingDisplay, NativeKindContextManagement, NativeKindDocumentTitle, NativeKindDocumentContext, NativeKindDocumentCitations:
		if ann.Omission != nil {
			return append(losses, Loss{
				Path:   path,
				Field:  ann.Omission.Field,
				Reason: ann.Omission.Reason,
				Detail: ann.Omission.Detail,
			})
		}

	default:
		// Source known ("anthropic") but kind unknown
		return append(losses, Loss{
			Path:   path,
			Field:  "kind",
			Reason: LossUnsupportedSemantic,
			Detail: fmt.Sprintf("unsupported native option kind %q", ann.Kind),
		})
	}

	return losses
}
