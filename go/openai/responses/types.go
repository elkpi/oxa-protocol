// Package responses implements the OpenAI Responses face of the oxa
// conversion library: the non-streaming TEXT/SYSTEM/MULTI-TURN/PARAMS/
// TOOLS/IMAGE subset of this milestone, converted to and from the IR
// (spec/01). Wire types are strictly separate from IR types; this package
// imports ir and the standard library only, never another face.
package responses

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleDeveloper = "developer"

	ToolTypeFunction                      = "function"
	ToolTypeCustom                        = "custom"
	ToolTypeApplyPatch                    = "apply_patch"
	ToolTypeNamespace                     = "namespace"
	ToolTypeToolbox                       = "toolbox"
	ItemTypeCustomToolCall                = "custom_tool_call"
	ItemTypeCustomToolCallOutput          = "custom_tool_call_output"
	ItemTypeApplyPatchCall                = "apply_patch_call"
	ItemTypeApplyPatchCallOutput          = "apply_patch_call_output"
	EventTypeResponseCustomToolInputDelta = "response.custom_tool_call_input.delta"
	EventTypeResponseCustomToolInputDone  = "response.custom_tool_call_input.done"

	ToolChoiceAuto     = "auto"
	ToolChoiceNone     = "none"
	ToolChoiceRequired = "required"

	ItemTypeMessage            = "message"
	ItemTypeFunctionCall       = "function_call"
	ItemTypeFunctionCallOutput = "function_call_output"
	ItemTypeReasoning          = "reasoning"
	ItemTypeAdditionalTools    = "additional_tools"
	ItemTypeWebSearchCall      = "web_search_call"
	ItemTypeCompaction         = "compaction"

	PartTypeInputText     = "input_text"
	PartTypeOutputText    = "output_text"
	PartTypeSummaryText   = "summary_text"
	PartTypeReasoningText = "reasoning_text"
	PartTypeInputImage    = "input_image"
	PartTypeInputFile     = "input_file"

	MessagePhaseCommentary  = "commentary"
	MessagePhaseFinalAnswer = "final_answer"

	StatusInProgress = "in_progress"
	StatusCompleted  = "completed"
	StatusIncomplete = "incomplete"
	StatusFailed     = "failed"

	IncompleteReasonMaxOutputTokens = "max_output_tokens"
	IncompleteReasonContentFilter   = "content_filter"

	ErrorCodeRefusal = "refusal"

	ObjectResponse = "response"

	EventTypeResponseCreated                   = "response.created"
	EventTypeResponseOutputItemAdded           = "response.output_item.added"
	EventTypeResponseOutputItemDone            = "response.output_item.done"
	EventTypeResponseContentPartAdded          = "response.content_part.added"
	EventTypeResponseContentPartDone           = "response.content_part.done"
	EventTypeResponseOutputTextDelta           = "response.output_text.delta"
	EventTypeResponseOutputTextDone            = "response.output_text.done"
	EventTypeResponseReasoningSummaryPartAdded = "response.reasoning_summary_part.added"
	EventTypeResponseReasoningSummaryPartDone  = "response.reasoning_summary_part.done"
	EventTypeResponseReasoningSummaryTextDelta = "response.reasoning_summary_text.delta"
	EventTypeResponseReasoningSummaryTextDone  = "response.reasoning_summary_text.done"
	EventTypeResponseReasoningTextDelta        = "response.reasoning_text.delta"
	EventTypeResponseReasoningTextDone         = "response.reasoning_text.done"
	EventTypeResponseFunctionCallArgsDelta     = "response.function_call_arguments.delta"
	EventTypeResponseFunctionCallArgsDone      = "response.function_call_arguments.done"
	EventTypeResponseCompleted                 = "response.completed"
	EventTypeResponseIncomplete                = "response.incomplete"
	EventTypeResponseFailed                    = "response.failed"

	EventTypeResponseContentPartPrefix          = "response.content_part."
	EventTypeResponseOutputTextPrefix           = "response.output_text."
	EventTypeResponseReasoningSummaryPartPrefix = "response.reasoning_summary_part."
	EventTypeResponseReasoningSummaryTextPrefix = "response.reasoning_summary_text."
	EventTypeResponseReasoningTextPrefix        = "response.reasoning_text."
)

// Request is the Responses wire request for the supported non-streaming
// subset.
type Request struct {
	Model           string    `json:"model"`
	Input           Input     `json:"input"`
	Instructions    *string   `json:"instructions,omitempty"`
	Temperature     *float64  `json:"temperature,omitempty"`
	TopP            *float64  `json:"top_p,omitempty"`
	MaxOutputTokens *int64    `json:"max_output_tokens,omitempty"`
	Tools           []ToolDef `json:"tools,omitempty"`
	ToolChoice      any       `json:"tool_choice,omitempty"` // auto | none | required | ToolChoiceWire
	Metadata        any       `json:"metadata,omitempty"`

	// Text carries output-shaping parameters. Verbosity and Format have no IR
	// equivalent in v1 and are dropped with unmapped-field losses (N-R-8).
	Text *TextParams `json:"text,omitempty"`

	// Reasoning effort configuration has no IR equivalent in v1 and is dropped
	// with an unmapped-field loss (N-R-8).
	Reasoning any `json:"reasoning,omitempty"`

	// ParallelToolCalls has no IR equivalent in v1 and is dropped with an
	// unmapped-field loss (N-R-8).
	ParallelToolCalls  *bool                    `json:"parallel_tool_calls,omitempty"`
	Store              *bool                    `json:"store,omitempty"`
	PromptCacheKey     *string                  `json:"prompt_cache_key,omitempty"`
	PromptCacheOptions any                      `json:"prompt_cache_options,omitempty"`
	ContextManagement  []ContextManagementEntry `json:"context_management,omitempty"`
	TopLogprobs        *int                     `json:"top_logprobs,omitempty"`

	// rawPromptCacheOptions preserves the exact source bytes (including
	// explicit null) captured by UnmarshalJSON so DecodeRequest can
	// distinguish a present null from an absent field.
	rawPromptCacheOptions json.RawMessage
}

func (r *Request) UnmarshalJSON(data []byte) error {
	type shadow struct {
		Model              string                   `json:"model"`
		Input              Input                    `json:"input"`
		Instructions       *string                  `json:"instructions,omitempty"`
		Temperature        *float64                 `json:"temperature,omitempty"`
		TopP               *float64                 `json:"top_p,omitempty"`
		MaxOutputTokens    *int64                   `json:"max_output_tokens,omitempty"`
		Tools              []ToolDef                `json:"tools,omitempty"`
		ToolChoice         any                      `json:"tool_choice,omitempty"`
		Metadata           any                      `json:"metadata,omitempty"`
		Text               *TextParams              `json:"text,omitempty"`
		Reasoning          any                      `json:"reasoning,omitempty"`
		ParallelToolCalls  json.RawMessage          `json:"parallel_tool_calls,omitempty"`
		Store              *bool                    `json:"store,omitempty"`
		PromptCacheKey     json.RawMessage          `json:"prompt_cache_key,omitempty"`
		PromptCacheOptions json.RawMessage          `json:"prompt_cache_options,omitempty"`
		ContextManagement  []ContextManagementEntry `json:"context_management,omitempty"`
		TopLogprobs        *int                     `json:"top_logprobs,omitempty"`
	}
	var s shadow
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	var parallelToolCalls *bool
	if len(s.ParallelToolCalls) > 0 {
		if strings.TrimSpace(string(s.ParallelToolCalls)) == "null" {
			return fmt.Errorf("responses: parallel_tool_calls must be a boolean")
		}
		var value bool
		if err := json.Unmarshal(s.ParallelToolCalls, &value); err != nil {
			return namedRequestMemberError(err, "parallel_tool_calls")
		}
		parallelToolCalls = &value
	}
	var promptCacheKey *string
	if len(s.PromptCacheKey) > 0 {
		if strings.TrimSpace(string(s.PromptCacheKey)) == "null" {
			return fmt.Errorf("responses: prompt_cache_key must be a string")
		}
		var value string
		if err := json.Unmarshal(s.PromptCacheKey, &value); err != nil {
			return namedRequestMemberError(err, "prompt_cache_key")
		}
		promptCacheKey = &value
	}
	var promptCacheOptions any
	var rawPromptCacheOptions json.RawMessage
	if len(s.PromptCacheOptions) > 0 {
		trimmed := strings.TrimSpace(string(s.PromptCacheOptions))
		if trimmed != "null" && (len(trimmed) == 0 || trimmed[0] != '{') {
			return fmt.Errorf("responses: prompt_cache_options must be an object or null")
		}
		rawPromptCacheOptions = s.PromptCacheOptions
		if trimmed != "null" {
			if err := json.Unmarshal(s.PromptCacheOptions, &promptCacheOptions); err != nil {
				return err
			}
		}
	}
	*r = Request{
		Model:                 s.Model,
		Input:                 s.Input,
		Instructions:          s.Instructions,
		Temperature:           s.Temperature,
		TopP:                  s.TopP,
		MaxOutputTokens:       s.MaxOutputTokens,
		Tools:                 s.Tools,
		ToolChoice:            s.ToolChoice,
		Metadata:              s.Metadata,
		Text:                  s.Text,
		Reasoning:             s.Reasoning,
		ParallelToolCalls:     parallelToolCalls,
		Store:                 s.Store,
		PromptCacheKey:        promptCacheKey,
		PromptCacheOptions:    promptCacheOptions,
		ContextManagement:     s.ContextManagement,
		TopLogprobs:           s.TopLogprobs,
		rawPromptCacheOptions: rawPromptCacheOptions,
	}
	return nil
}

// namedRequestMemberError gives a type error for a member decoded through an
// intermediate value the same text it would have had when decoded directly
// into the request struct, which names the offending member.
func namedRequestMemberError(err error, member string) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field == "" {
		typeErr.Struct = "shadow"
		typeErr.Field = member
	}
	return err
}

// ContextManagementEntry is one Responses context_management element.
type ContextManagementEntry struct {
	Type             string `json:"type"`
	CompactThreshold *int   `json:"compact_threshold,omitempty"`
}

// TextParams is the Responses text output-shaping object.
type TextParams struct {
	Verbosity *string `json:"verbosity,omitempty"`
	Format    any     `json:"format,omitempty"` // TextFormatWire or map[string]any
}

// TextFormatWire is the wire shape for Responses text.format (spec/11 s3).
type TextFormatWire struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// Input is the Responses request input: either a plain string (the string
// shorthand) or an array of input items. The zero value carries neither and
// is a structural error on decode.
type Input struct {
	Text  *string
	Items []InputItem
}

// UnmarshalJSON accepts the string shorthand or an input-item array.
func (in *Input) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		in.Text = &text
		return nil
	}
	var items []InputItem
	if err := json.Unmarshal(data, &items); err != nil {
		return fmt.Errorf("responses: input is neither string nor item array: %w", err)
	}
	in.Items = items
	return nil
}

// MarshalJSON renders the string shorthand when only text is present and the
// item array otherwise.
func (in Input) MarshalJSON() ([]byte, error) {
	if in.Text != nil && len(in.Items) == 0 {
		return json.Marshal(*in.Text)
	}
	if len(in.Items) == 0 {
		return []byte("null"), nil
	}
	return json.Marshal(in.Items)
}

// InputItem is one element of a Responses input array: a message item
// (type absent or "message", role user/assistant/system), a function_call
// item, a function_call_output item, or an unknown type dropped with a loss.
type InputItem struct {
	ID               string                     `json:"id,omitempty"`
	Type             string                     `json:"type,omitempty"`
	Role             string                     `json:"role,omitempty"`
	Content          any                        `json:"content,omitempty"` // string or []ContentPart
	CallID           string                     `json:"call_id,omitempty"`
	Name             string                     `json:"name,omitempty"`
	Namespace        string                     `json:"namespace,omitempty"`
	Arguments        string                     `json:"arguments,omitempty"`
	Output           any                        `json:"output,omitempty"`
	Input            *string                    `json:"input,omitempty"`
	Status           string                     `json:"status,omitempty"`
	Operation        *ApplyPatchOperationWire   `json:"operation,omitempty"`
	Summary          []OutputContent            `json:"summary,omitempty"`
	EncryptedContent string                     `json:"encrypted_content,omitempty"`
	CreatedBy        string                     `json:"created_by,omitempty"`
	Tools            []json.RawMessage          `json:"tools,omitempty"`
	Action           json.RawMessage            `json:"action,omitempty"`
	Phase            *string                    `json:"phase,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

// ContentPart is one element of a parts-array item content: input_text,
// output_text, input_image, or input_file.
type ContentPart struct {
	Type     string  `json:"type"`
	Text     string  `json:"text,omitempty"`
	Refusal  string  `json:"refusal,omitempty"`
	ImageURL string  `json:"image_url,omitempty"`
	AudioURL *string `json:"audio_url,omitempty"`
	// InputAudio holds the nested input_audio member verbatim. It is parsed
	// only where audio is a recognized request input, so a malformed payload
	// at another position is dropped with its loss instead of failing the
	// request (spec/19 N-AUD-2).
	InputAudio            json.RawMessage `json:"input_audio,omitempty"`
	FileData              *string         `json:"file_data,omitempty"`
	FileURL               *string         `json:"file_url,omitempty"`
	FileID                *string         `json:"file_id,omitempty"`
	Filename              *string         `json:"filename,omitempty"`
	Detail                *string         `json:"detail,omitempty"`
	PromptCacheBreakpoint json.RawMessage `json:"prompt_cache_breakpoint,omitempty"`

	audioURLPresent   bool
	fileIDPresent     bool
	inputAudioPresent bool
}

// AudioInputWire is the nested Responses input-audio payload: the same
// {data, format} object Chat Completions uses.
type AudioInputWire struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

// decodeNestedAudio parses the raw input_audio member. It reports whether the
// member was present, and whether it is a JSON object; a member that is
// present but not an object, or an object whose data/format are not strings,
// is a structural error raised by the caller.
func (c ContentPart) decodeNestedAudio() (AudioInputWire, bool, error) {
	trimmed := bytes.TrimSpace(c.InputAudio)
	if !c.inputAudioPresent && len(trimmed) == 0 {
		return AudioInputWire{}, false, nil
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return AudioInputWire{}, true, fmt.Errorf("input_audio must be an object")
	}
	var fields struct {
		Data   json.RawMessage `json:"data"`
		Format json.RawMessage `json:"format"`
	}
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return AudioInputWire{}, true, fmt.Errorf("input_audio must be an object")
	}
	var nested AudioInputWire
	if len(fields.Data) == 0 || string(fields.Data) == "null" {
		return AudioInputWire{}, true, fmt.Errorf("input_audio requires data and format")
	}
	if err := json.Unmarshal(fields.Data, &nested.Data); err != nil {
		return AudioInputWire{}, true, fmt.Errorf("input_audio.data must be a string")
	}
	if len(fields.Format) == 0 || string(fields.Format) == "null" {
		return AudioInputWire{}, true, fmt.Errorf("input_audio requires data and format")
	}
	if err := json.Unmarshal(fields.Format, &nested.Format); err != nil {
		return AudioInputWire{}, true, fmt.Errorf("input_audio.format must be a string")
	}
	if nested.Data == "" || nested.Format == "" {
		return AudioInputWire{}, true, fmt.Errorf("input_audio requires data and format")
	}
	return nested, true, nil
}

func (c ContentPart) MarshalJSON() ([]byte, error) {
	if c.Type == "refusal" {
		return json.Marshal(struct {
			Type    string `json:"type"`
			Refusal string `json:"refusal"`
		}{
			Type:    c.Type,
			Refusal: c.Refusal,
		})
	}
	type shadow ContentPart
	if c.Type == PartTypeInputText && c.Text == "" {
		return json.Marshal(struct {
			shadow
			Text string `json:"text"`
		}{shadow: shadow(c), Text: c.Text})
	}
	return json.Marshal(shadow(c))
}

func (c *ContentPart) UnmarshalJSON(data []byte) error {
	type shadow ContentPart
	// The audio source members are captured verbatim so an input_audio part
	// keeps a wrong-typed source for decodeAudioPart to reject at a position
	// where audio is a request input, while the same value at another position
	// is absorbed by the part's loss (spec/19 N-AUD-2).
	var probe struct {
		shadow
		AudioURL json.RawMessage `json:"audio_url"`
		FileID   json.RawMessage `json:"file_id"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	s := probe.shadow
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	audioPart := s.Type == "input_audio"
	audioString := func(encoded json.RawMessage, dst **string) error {
		if string(bytes.TrimSpace(encoded)) == "null" {
			return nil
		}
		var value string
		if err := json.Unmarshal(encoded, &value); err != nil {
			if audioPart {
				return nil
			}
			return err
		}
		*dst = &value
		return nil
	}
	if encoded, ok := raw["audio_url"]; ok {
		s.audioURLPresent = true
		if err := audioString(encoded, &s.AudioURL); err != nil {
			return err
		}
	}
	if encoded, ok := raw["file_id"]; ok {
		s.fileIDPresent = true
		if err := audioString(encoded, &s.FileID); err != nil {
			return err
		}
	}
	if rawPCB, ok := raw["prompt_cache_breakpoint"]; ok {
		trimmed := strings.TrimSpace(string(rawPCB))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return fmt.Errorf("responses: prompt_cache_breakpoint must be an object")
		}
		s.PromptCacheBreakpoint = rawPCB
	}
	if s.Type == "refusal" {
		ref, present := raw["refusal"]
		if !present {
			return fmt.Errorf("responses: refusal content part requires refusal string")
		}
		var str string
		if err := json.Unmarshal(ref, &str); err != nil {
			return fmt.Errorf("responses: refusal content part requires string refusal: %w", err)
		}
		s.Refusal = str
	}
	_, s.inputAudioPresent = raw["input_audio"]
	*c = ContentPart(s)
	return nil
}

// ToolDef is one element of a wire tools array.
type ToolDef struct {
	Type          string                `json:"type"`
	Name          string                `json:"name,omitempty"`
	Description   string                `json:"description,omitempty"`
	Parameters    json.RawMessage       `json:"parameters,omitempty"`
	Strict        *bool                 `json:"strict,omitempty"`
	Format        *CustomToolFormatWire `json:"format,omitempty"`
	DeferLoading  *bool                 `json:"defer_loading,omitempty"`
	Tools         []json.RawMessage     `json:"tools,omitempty"`
	RawDefinition string                `json:"-"`
}

func (td ToolDef) MarshalJSON() ([]byte, error) {
	if td.RawDefinition != "" {
		return []byte(td.RawDefinition), nil
	}
	type Alias ToolDef
	return json.Marshal((Alias)(td))
}

func (td *ToolDef) UnmarshalJSON(data []byte) error {
	td.RawDefinition = string(data)
	type Alias ToolDef
	var a Alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*td = ToolDef(a)
	td.RawDefinition = string(data)
	return nil
}

type ApplyPatchOperationWire struct {
	Type string `json:"type"`
	Path any    `json:"path,omitempty"`
	Diff any    `json:"diff,omitempty"`
}

type CustomToolFormatWire struct {
	Type       string  `json:"type"`
	Syntax     string  `json:"syntax,omitempty"`
	Definition *string `json:"definition,omitempty"`
}

// ToolChoiceWire forces one named function or custom or apply_patch tool.
type ToolChoiceWire struct {
	Type      string `json:"type"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// Response is the Responses wire response object.
type Response struct {
	ID                string          `json:"id"`
	Object            string          `json:"object"`
	Status            string          `json:"status"`
	Model             string          `json:"model"`
	Output            []OutputItem    `json:"output"`
	Usage             *UsageWire      `json:"usage,omitempty"`
	IncompleteDetails *IncompleteWire `json:"incomplete_details,omitempty"`
	Error             *ErrorWire      `json:"error,omitempty"`
}

// IncompleteWire explains why a response stopped early.
type IncompleteWire struct {
	Reason string `json:"reason,omitempty"`
}

// ErrorWire carries a failed response's error.
type ErrorWire struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// OutputItem is one element of a wire response's output array: a message
// item, a function_call item, or a reasoning item (dropped with a loss).
type OutputItem struct {
	Type             string                     `json:"type"`
	ID               string                     `json:"id,omitempty"`
	Status           string                     `json:"status,omitempty"`
	Role             string                     `json:"role,omitempty"`
	Content          []OutputContent            `json:"content,omitempty"`
	CallID           string                     `json:"call_id,omitempty"`
	Name             string                     `json:"name,omitempty"`
	Namespace        string                     `json:"namespace,omitempty"`
	Arguments        string                     `json:"arguments,omitempty"`
	Input            *string                    `json:"input,omitempty"`
	Output           any                        `json:"output,omitempty"` // string or custom-tool content list
	Operation        *ApplyPatchOperationWire   `json:"operation,omitempty"`
	Summary          []OutputContent            `json:"summary,omitempty"`
	EncryptedContent string                     `json:"encrypted_content,omitempty"`
	CreatedBy        string                     `json:"created_by,omitempty"`
	Action           json.RawMessage            `json:"action,omitempty"`
	Phase            *string                    `json:"phase,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

// OutputContent is one element of a message output item's content array.
type OutputContent struct {
	Type        string            `json:"type"`
	Text        string            `json:"text"`
	Refusal     string            `json:"refusal,omitempty"`
	Annotations []json.RawMessage `json:"annotations"`
	Logprobs    json.RawMessage   `json:"logprobs,omitempty"`
}

func (c OutputContent) MarshalJSON() ([]byte, error) {
	if c.Type == "refusal" {
		return json.Marshal(struct {
			Type    string `json:"type"`
			Refusal string `json:"refusal"`
		}{
			Type:    c.Type,
			Refusal: c.Refusal,
		})
	}
	if c.Type == PartTypeReasoningText {
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{
			Type: c.Type,
			Text: c.Text,
		})
	}
	type shadow OutputContent
	return json.Marshal(shadow(c))
}

func (c *OutputContent) UnmarshalJSON(data []byte) error {
	type shadow OutputContent
	var s shadow
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s.Type == "refusal" {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		ref, present := raw["refusal"]
		if !present {
			return fmt.Errorf("responses: refusal content part requires refusal string")
		}
		var str string
		if err := json.Unmarshal(ref, &str); err != nil {
			return fmt.Errorf("responses: refusal content part requires string refusal: %w", err)
		}
		s.Refusal = str
	}
	*c = OutputContent(s)
	return nil
}

// UsageWire is the wire usage object. total_tokens is derived (input +
// output) and recomputed on encode, so its absence on the IR side carries no
// loss (vectors/README.md loss conventions, DERIVED fields).
type UsageWire struct {
	InputTokens        int64                   `json:"input_tokens"`
	OutputTokens       int64                   `json:"output_tokens"`
	TotalTokens        int64                   `json:"total_tokens"`
	InputTokenDetails  *InputTokenDetailsWire  `json:"input_tokens_details,omitempty"`
	OutputTokenDetails *OutputTokenDetailsWire `json:"output_tokens_details,omitempty"`
}

// UnmarshalJSON accepts the usage detail members under the protocol's
// spelling (input_tokens_details, output_tokens_details) and under the
// earlier input_token_details and output_token_details spelling that earlier
// revisions of spec/11 used (spec/11 s4).
func (u *UsageWire) UnmarshalJSON(data []byte) error {
	type shadow UsageWire
	var parsed shadow
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return err
	}
	for _, name := range []string{"input_tokens", "output_tokens"} {
		if value, ok := members[name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("responses: usage.%s must be a non-negative integer", name)
		}
	}
	inputLegacy, inputLegacyPresent, err := legacyUsageDetail[InputTokenDetailsWire](members, "input_token_details")
	if err != nil {
		return fmt.Errorf("responses: usage.input_token_details: %w", err)
	}
	outputLegacy, outputLegacyPresent, err := legacyUsageDetail[OutputTokenDetailsWire](members, "output_token_details")
	if err != nil {
		return fmt.Errorf("responses: usage.output_token_details: %w", err)
	}
	// A null member is absent; two non-null spellings for one detail are
	// ambiguous (spec/11 s4).
	if parsed.InputTokenDetails != nil && inputLegacyPresent {
		return fmt.Errorf("responses: usage has both input_tokens_details and input_token_details")
	}
	if parsed.OutputTokenDetails != nil && outputLegacyPresent {
		return fmt.Errorf("responses: usage has both output_tokens_details and output_token_details")
	}
	if parsed.InputTokenDetails == nil {
		parsed.InputTokenDetails = inputLegacy
	}
	if parsed.OutputTokenDetails == nil {
		parsed.OutputTokenDetails = outputLegacy
	}
	*u = UsageWire(parsed)
	return nil
}

// legacyUsageDetail decodes an earlier-spelling usage detail member, which is
// absent from the wire struct and therefore ignored by the typed decode. A
// null member is absent.
func legacyUsageDetail[T any](members map[string]json.RawMessage, name string) (*T, bool, error) {
	raw, present := members[name]
	if !present || string(bytes.TrimSpace(raw)) == "null" {
		return nil, false, nil
	}
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false, err
	}
	return &value, true, nil
}

// InputTokenDetailsWire carries fine-grained input token counts.
type InputTokenDetailsWire struct {
	CachedTokens            int64                        `json:"cached_tokens"`
	CacheWriteTokens        *int64                       `json:"cache_write_tokens,omitempty"`
	CacheWriteTokensDetails *CacheWriteTokensDetailsWire `json:"cache_write_tokens_details,omitempty"`
}

// CacheWriteTokensDetailsWire is the cache-write retention breakdown.
type CacheWriteTokensDetailsWire struct {
	TTL30mTokens *int64 `json:"ttl_30m_tokens,omitempty"`
	TTL12hTokens *int64 `json:"ttl_12h_tokens,omitempty"`
}

func parseCacheWriteTokensDetails(data []byte, object string) (*CacheWriteTokensDetailsWire, error) {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return nil, fmt.Errorf("%s must be an object", object)
	}
	details := &CacheWriteTokensDetailsWire{}
	if raw, ok := members["ttl_30m_tokens"]; ok {
		if err := unmarshalOptionalUsageCount(raw, object, "ttl_30m_tokens", &details.TTL30mTokens); err != nil {
			return nil, err
		}
	}
	if raw, ok := members["ttl_12h_tokens"]; ok {
		if err := unmarshalOptionalUsageCount(raw, object, "ttl_12h_tokens", &details.TTL12hTokens); err != nil {
			return nil, err
		}
	}
	return details, nil
}

// UnmarshalJSON requires an object and an integer count; a present null or a
// non-integer value is a structural error (spec/11 s4).
func (d *InputTokenDetailsWire) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return fmt.Errorf("responses: input_tokens_details must be an object")
	}
	var parsed InputTokenDetailsWire
	if err := unmarshalRequiredUsageCount(members, "responses: input_tokens_details", "cached_tokens", &parsed.CachedTokens); err != nil {
		return err
	}
	if raw, ok := members["cache_write_tokens"]; ok {
		if err := unmarshalOptionalUsageCount(raw, "responses: input_tokens_details", "cache_write_tokens", &parsed.CacheWriteTokens); err != nil {
			return err
		}
	}
	if raw, ok := members["cache_write_tokens_details"]; ok {
		details, err := parseCacheWriteTokensDetails(raw, "responses: input_tokens_details.cache_write_tokens_details")
		if err != nil {
			return err
		}
		parsed.CacheWriteTokensDetails = details
	}
	*d = parsed
	return nil
}

// UnmarshalJSON parses a cache-write retention breakdown.
func (d *CacheWriteTokensDetailsWire) UnmarshalJSON(data []byte) error {
	parsed, err := parseCacheWriteTokensDetails(data, "responses: input_tokens_details.cache_write_tokens_details")
	if err != nil {
		return err
	}
	if parsed == nil {
		return fmt.Errorf("responses: input_tokens_details.cache_write_tokens_details must be an object")
	}
	*d = *parsed
	return nil
}

func unmarshalRequiredUsageCount(members map[string]json.RawMessage, object, name string, dst *int64) error {
	encoded, present := members[name]
	if !present {
		return fmt.Errorf("%s.%s must be an integer", object, name)
	}
	if string(bytes.TrimSpace(encoded)) == "null" {
		return fmt.Errorf("%s.%s must be an integer", object, name)
	}
	if err := json.Unmarshal(encoded, dst); err != nil {
		return fmt.Errorf("%s.%s must be an integer", object, name)
	}
	if *dst < 0 {
		return fmt.Errorf("%s.%s must be a non-negative integer", object, name)
	}
	return nil
}

func unmarshalOptionalUsageCount(encoded json.RawMessage, object, name string, dst **int64) error {
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var value int64
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return fmt.Errorf("%s.%s must be an integer", object, name)
	}
	if value < 0 {
		return fmt.Errorf("%s.%s must be a non-negative integer", object, name)
	}
	*dst = &value
	return nil
}

// OutputTokenDetailsWire carries fine-grained output token counts.
type OutputTokenDetailsWire struct {
	ReasoningTokens int64 `json:"reasoning_tokens"`
}

// UnmarshalJSON requires an object and an integer count (spec/11 s4).
func (d *OutputTokenDetailsWire) UnmarshalJSON(data []byte) error {
	return unmarshalUsageCount(data, "responses: output_tokens_details", "reasoning_tokens", &d.ReasoningTokens)
}

func unmarshalUsageCount(data []byte, object, name string, dst *int64) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil || members == nil {
		return fmt.Errorf("%s must be an object", object)
	}
	return unmarshalRequiredUsageCount(members, object, name, dst)
}

// StreamEvent is one OpenAI Responses streaming SSE event. Type is the
// discriminating head. The payload fields model response and output-item
// lifecycles, text content parts, and function-call argument deltas and
// completion validation. SequenceNumber is an envelope field and has no IR
// equivalent.
type StreamEvent struct {
	Type           string         `json:"type"`
	Response       *Response      `json:"response,omitempty"`
	ItemID         string         `json:"item_id,omitempty"`
	OutputIndex    int            `json:"output_index,omitempty"`
	ContentIndex   int            `json:"content_index,omitempty"`
	Item           *OutputItem    `json:"item,omitempty"`
	Part           *OutputContent `json:"part,omitempty"`
	Delta          string         `json:"delta,omitempty"`
	Text           string         `json:"text,omitempty"`
	CallID         string         `json:"call_id,omitempty"`
	Name           string         `json:"name,omitempty"`
	Arguments      string         `json:"arguments,omitempty"`
	Input          *string        `json:"input,omitempty"`
	SequenceNumber int64          `json:"sequence_number,omitempty"`
}

// MarshalJSON renders each typed event's native wire envelope. Index zero is
// meaningful for output_index and content_index, but must not appear on event
// types which do not use indexes.
func (e StreamEvent) MarshalJSON() ([]byte, error) {
	type sequence struct {
		SequenceNumber int64 `json:"sequence_number,omitempty"`
	}
	switch e.Type {
	case EventTypeResponseCreated, EventTypeResponseCompleted, EventTypeResponseIncomplete, EventTypeResponseFailed:
		if e.Response == nil {
			return nil, fmt.Errorf("responses: %s without response", e.Type)
		}
		return json.Marshal(struct {
			Type     string    `json:"type"`
			Response *Response `json:"response"`
			sequence
		}{Type: e.Type, Response: e.Response, sequence: sequence{e.SequenceNumber}})
	case EventTypeResponseOutputItemAdded, EventTypeResponseOutputItemDone:
		if e.Item == nil {
			return nil, fmt.Errorf("responses: %s without item", e.Type)
		}
		return json.Marshal(struct {
			Type        string      `json:"type"`
			OutputIndex int         `json:"output_index"`
			Item        *OutputItem `json:"item"`
			sequence
		}{Type: e.Type, OutputIndex: e.OutputIndex, Item: e.Item, sequence: sequence{e.SequenceNumber}})
	case EventTypeResponseContentPartAdded, EventTypeResponseContentPartDone,
		EventTypeResponseReasoningSummaryPartAdded, EventTypeResponseReasoningSummaryPartDone:
		if e.Part == nil {
			return nil, fmt.Errorf("responses: %s without part", e.Type)
		}
		return json.Marshal(struct {
			Type         string         `json:"type"`
			ItemID       string         `json:"item_id"`
			OutputIndex  int            `json:"output_index"`
			ContentIndex int            `json:"content_index"`
			Part         *OutputContent `json:"part"`
			sequence
		}{
			Type: e.Type, ItemID: e.ItemID, OutputIndex: e.OutputIndex,
			ContentIndex: e.ContentIndex, Part: e.Part, sequence: sequence{e.SequenceNumber},
		})
	case EventTypeResponseCustomToolInputDone:
		if e.Input == nil {
			return nil, fmt.Errorf("responses: custom input.done requires input")
		}
		return json.Marshal(struct {
			Type        string `json:"type"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			Input       string `json:"input"`
			sequence
		}{e.Type, e.ItemID, e.OutputIndex, *e.Input, sequence{e.SequenceNumber}})
	case EventTypeResponseFunctionCallArgsDelta, EventTypeResponseCustomToolInputDelta:
		return json.Marshal(struct {
			Type        string `json:"type"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			Delta       string `json:"delta"`
			sequence
		}{
			Type: e.Type, ItemID: e.ItemID, OutputIndex: e.OutputIndex,
			Delta: e.Delta, sequence: sequence{e.SequenceNumber},
		})
	case EventTypeResponseFunctionCallArgsDone:
		return json.Marshal(struct {
			Type        string `json:"type"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			CallID      string `json:"call_id"`
			Name        string `json:"name"`
			Arguments   string `json:"arguments"`
			sequence
		}{
			Type: e.Type, ItemID: e.ItemID, OutputIndex: e.OutputIndex,
			CallID: e.CallID, Name: e.Name, Arguments: e.Arguments,
			sequence: sequence{e.SequenceNumber},
		})
	case EventTypeResponseOutputTextDelta, EventTypeResponseReasoningSummaryTextDelta, EventTypeResponseReasoningTextDelta:
		return json.Marshal(struct {
			Type         string `json:"type"`
			ItemID       string `json:"item_id"`
			OutputIndex  int    `json:"output_index"`
			ContentIndex int    `json:"content_index"`
			Delta        string `json:"delta"`
			sequence
		}{
			Type: e.Type, ItemID: e.ItemID, OutputIndex: e.OutputIndex,
			ContentIndex: e.ContentIndex, Delta: e.Delta, sequence: sequence{e.SequenceNumber},
		})
	case EventTypeResponseOutputTextDone, EventTypeResponseReasoningSummaryTextDone, EventTypeResponseReasoningTextDone:
		return json.Marshal(struct {
			Type         string `json:"type"`
			ItemID       string `json:"item_id"`
			OutputIndex  int    `json:"output_index"`
			ContentIndex int    `json:"content_index"`
			Text         string `json:"text"`
			sequence
		}{
			Type: e.Type, ItemID: e.ItemID, OutputIndex: e.OutputIndex,
			ContentIndex: e.ContentIndex, Text: e.Text, sequence: sequence{e.SequenceNumber},
		})
	default:
		type plainStreamEvent StreamEvent
		return json.Marshal(plainStreamEvent(e))
	}
}
