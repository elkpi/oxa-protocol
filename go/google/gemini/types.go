// Package gemini converts between Google Gemini native generateContent
// payloads and the face-neutral IR. It implements face -> IR and IR -> face
// only; every cross-face conversion composes through the IR (spec/00).
package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Request is the generateContent request body. Fields not listed here are
// captured in Extra for audit and are never re-emitted.
type Request struct {
	Contents          []Content                  `json:"contents,omitempty"`
	SystemInstruction *Content                   `json:"systemInstruction,omitempty"`
	Tools             []Tool                     `json:"tools,omitempty"`
	ToolConfig        *ToolConfig                `json:"toolConfig,omitempty"`
	GenerationConfig  *GenerationConfig          `json:"generationConfig,omitempty"`
	SafetySettings    json.RawMessage            `json:"safetySettings,omitempty"`
	Model             string                     `json:"model,omitempty"`
	CachedContent     string                     `json:"cachedContent,omitempty"`
	Labels            map[string]string          `json:"labels,omitempty"`
	Extra             map[string]json.RawMessage `json:"-"`
}

// Content is one conversation turn.
type Content struct {
	Role  string                     `json:"role,omitempty"`
	Parts []Part                     `json:"parts"`
	Extra map[string]json.RawMessage `json:"-"`
}

// Blob is inline base64 media.
type Blob struct {
	MimeType           string                     `json:"mimeType,omitempty"`
	Data               string                     `json:"data,omitempty"`
	DisplayName        *string                    `json:"displayName,omitempty"`
	displayNamePresent bool                       `json:"-"`
	mimeTypePresent    bool                       `json:"-"`
	Extra              map[string]json.RawMessage `json:"-"`
}

// FileData references provider-hosted media.
type FileData struct {
	MimeType        string                     `json:"mimeType,omitempty"`
	FileURI         string                     `json:"fileUri,omitempty"`
	mimeTypePresent bool                       `json:"-"`
	Extra           map[string]json.RawMessage `json:"-"`
}

// FunctionCall is a model tool invocation.
type FunctionCall struct {
	ID    string                     `json:"id,omitempty"`
	Name  string                     `json:"name"`
	Args  json.RawMessage            `json:"args,omitempty"`
	Extra map[string]json.RawMessage `json:"-"`
}

// FunctionResponse is a caller tool result.
type FunctionResponse struct {
	ID       string                     `json:"id,omitempty"`
	Name     string                     `json:"name"`
	Response json.RawMessage            `json:"response,omitempty"`
	Parts    []Part                     `json:"parts,omitempty"`
	Extra    map[string]json.RawMessage `json:"-"`
}

// Part is one content part. Text is a pointer so an absent field differs from
// an empty string; the wire treats a bare {"text": ""} as a valid part.
type Part struct {
	Text                *string                    `json:"text,omitempty"`
	Thought             *bool                      `json:"thought,omitempty"`
	ThoughtSignature    *string                    `json:"thoughtSignature,omitempty"`
	InlineData          *Blob                      `json:"inlineData,omitempty"`
	FileData            *FileData                  `json:"fileData,omitempty"`
	FunctionCall        *FunctionCall              `json:"functionCall,omitempty"`
	FunctionResponse    *FunctionResponse          `json:"functionResponse,omitempty"`
	ExecutableCode      json.RawMessage            `json:"executableCode,omitempty"`
	CodeExecutionResult json.RawMessage            `json:"codeExecutionResult,omitempty"`
	ToolCall            json.RawMessage            `json:"toolCall,omitempty"`
	ToolResponse        json.RawMessage            `json:"toolResponse,omitempty"`
	Extra               map[string]json.RawMessage `json:"-"`
}

// Tool is one tools[] item. FunctionDeclarations is the only recognized
// member; every other member is preserved in Extra and becomes a native tool.
type Tool struct {
	FunctionDeclarations []FunctionDeclaration      `json:"functionDeclarations,omitempty"`
	Extra                map[string]json.RawMessage `json:"-"`
	memberOrder          []string
}

// FunctionDeclaration is a function tool declaration.
type FunctionDeclaration struct {
	Name                 string                     `json:"name"`
	Description          *string                    `json:"description,omitempty"`
	Parameters           json.RawMessage            `json:"parameters,omitempty"`
	ParametersJSONSchema json.RawMessage            `json:"parametersJsonSchema,omitempty"`
	Response             json.RawMessage            `json:"response,omitempty"`
	ResponseJSONSchema   json.RawMessage            `json:"responseJsonSchema,omitempty"`
	Extra                map[string]json.RawMessage `json:"-"`
}

// ToolConfig holds the function calling mode.
type ToolConfig struct {
	FunctionCallingConfig *FunctionCallingConfig     `json:"functionCallingConfig,omitempty"`
	Extra                 map[string]json.RawMessage `json:"-"`
}

// FunctionCallingConfig selects tool calling behavior.
type FunctionCallingConfig struct {
	Mode                 string                     `json:"mode,omitempty"`
	AllowedFunctionNames []string                   `json:"allowedFunctionNames,omitempty"`
	Extra                map[string]json.RawMessage `json:"-"`
}

// GenerationConfig carries sampling and output settings.
type GenerationConfig struct {
	Temperature        *float64                   `json:"temperature,omitempty"`
	TopP               *float64                   `json:"topP,omitempty"`
	TopK               *int64                     `json:"topK,omitempty"`
	MaxOutputTokens    *int64                     `json:"maxOutputTokens,omitempty"`
	StopSequences      []string                   `json:"stopSequences,omitempty"`
	CandidateCount     *int64                     `json:"candidateCount,omitempty"`
	Seed               *int64                     `json:"seed,omitempty"`
	PresencePenalty    *float64                   `json:"presencePenalty,omitempty"`
	FrequencyPenalty   *float64                   `json:"frequencyPenalty,omitempty"`
	ResponseMimeType   string                     `json:"responseMimeType,omitempty"`
	ResponseSchema     json.RawMessage            `json:"responseSchema,omitempty"`
	ResponseJSONSchema json.RawMessage            `json:"responseJsonSchema,omitempty"`
	ResponseLogprobs   *bool                      `json:"responseLogprobs,omitempty"`
	Logprobs           *int64                     `json:"logprobs,omitempty"`
	ThinkingConfig     *ThinkingConfig            `json:"thinkingConfig,omitempty"`
	Extra              map[string]json.RawMessage `json:"-"`
}

// ThinkingConfig carries Gemini thinking controls.
type ThinkingConfig struct {
	ThinkingLevel   string                     `json:"thinkingLevel,omitempty"`
	ThinkingBudget  *int64                     `json:"thinkingBudget,omitempty"`
	IncludeThoughts *bool                      `json:"includeThoughts,omitempty"`
	Extra           map[string]json.RawMessage `json:"-"`
}

// Response is one GenerateContentResponse (also one stream chunk).
type Response struct {
	ResponseID     string                     `json:"responseId,omitempty"`
	ModelVersion   string                     `json:"modelVersion,omitempty"`
	Candidates     []Candidate                `json:"candidates,omitempty"`
	PromptFeedback *PromptFeedback            `json:"promptFeedback,omitempty"`
	UsageMetadata  *UsageMetadata             `json:"usageMetadata,omitempty"`
	ModelStatus    string                     `json:"modelStatus,omitempty"`
	ServiceTier    json.RawMessage            `json:"serviceTier,omitempty"`
	Extra          map[string]json.RawMessage `json:"-"`
}

// Candidate is one response candidate.
type Candidate struct {
	Index              int64                      `json:"index"`
	Content            *Content                   `json:"content,omitempty"`
	FinishReason       string                     `json:"finishReason,omitempty"`
	FinishMessage      string                     `json:"finishMessage,omitempty"`
	SafetyRatings      json.RawMessage            `json:"safetyRatings,omitempty"`
	CitationMetadata   json.RawMessage            `json:"citationMetadata,omitempty"`
	GroundingMetadata  json.RawMessage            `json:"groundingMetadata,omitempty"`
	URLContextMetadata json.RawMessage            `json:"urlContextMetadata,omitempty"`
	AvgLogprobs        *float64                   `json:"avgLogprobs,omitempty"`
	LogprobsResult     json.RawMessage            `json:"logprobsResult,omitempty"`
	TokenCount         *int64                     `json:"tokenCount,omitempty"`
	ContinuationToken  string                     `json:"continuationToken,omitempty"`
	Extra              map[string]json.RawMessage `json:"-"`
}

// PromptFeedback describes a blocked prompt.
type PromptFeedback struct {
	BlockReason   string                     `json:"blockReason,omitempty"`
	SafetyRatings json.RawMessage            `json:"safetyRatings,omitempty"`
	Extra         map[string]json.RawMessage `json:"-"`
}

// UsageMetadata is cumulative usage.
type UsageMetadata struct {
	PromptTokenCount        *int64                     `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    *int64                     `json:"candidatesTokenCount,omitempty"`
	TotalTokenCount         *int64                     `json:"totalTokenCount,omitempty"`
	ThoughtsTokenCount      *int64                     `json:"thoughtsTokenCount,omitempty"`
	ToolUsePromptTokenCount *int64                     `json:"toolUsePromptTokenCount,omitempty"`
	CachedContentTokenCount *int64                     `json:"cachedContentTokenCount,omitempty"`
	PromptTokensDetails     json.RawMessage            `json:"promptTokensDetails,omitempty"`
	CandidatesTokensDetails json.RawMessage            `json:"candidatesTokensDetails,omitempty"`
	Extra                   map[string]json.RawMessage `json:"-"`
}

func unknownKeys(raw map[string]json.RawMessage, known ...string) map[string]json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	knownSet := make(map[string]struct{}, len(known))
	for _, k := range known {
		knownSet[k] = struct{}{}
	}
	var out map[string]json.RawMessage
	for k, v := range raw {
		if _, ok := knownSet[k]; ok {
			continue
		}
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		out[k] = v
	}
	return out
}

func captureExtra(data []byte, extra *map[string]json.RawMessage, known ...string) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return fmt.Errorf("gemini: value must be a JSON object")
	}
	*extra = unknownKeys(raw, known...)
	return nil
}

func (r *Request) UnmarshalJSON(data []byte) error {
	type plain Request
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*r = Request(v)
	return captureExtra(data, &r.Extra,
		"contents", "systemInstruction", "tools", "toolConfig",
		"generationConfig", "safetySettings", "model", "cachedContent", "labels")
}

func (c *Content) UnmarshalJSON(data []byte) error {
	type plain Content
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*c = Content(v)
	return captureExtra(data, &c.Extra, "role", "parts")
}

func (b *Blob) UnmarshalJSON(data []byte) error {
	type plain Blob
	var v plain
	wire := struct {
		*plain
		MimeType    json.RawMessage `json:"mimeType"`
		DisplayName json.RawMessage `json:"displayName"`
	}{plain: &v}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if len(wire.MimeType) != 0 {
		var mime string
		if err := json.Unmarshal(wire.MimeType, &mime); err != nil || bytes.Equal(bytes.TrimSpace(wire.MimeType), []byte("null")) {
			return fmt.Errorf("gemini: mimeType must be a string")
		}
		v.MimeType = mime
	}
	*b = Blob(v)
	b.mimeTypePresent = len(wire.MimeType) != 0
	b.displayNamePresent = len(wire.DisplayName) != 0
	var name string
	if b.displayNamePresent && json.Unmarshal(wire.DisplayName, &name) == nil && !bytes.Equal(bytes.TrimSpace(wire.DisplayName), []byte("null")) {
		b.DisplayName = &name
	}
	return captureExtra(data, &b.Extra, "mimeType", "data", "displayName")
}

func (f *FileData) UnmarshalJSON(data []byte) error {
	type plain FileData
	var v plain
	wire := struct {
		*plain
		MimeType json.RawMessage `json:"mimeType"`
	}{plain: &v}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if len(wire.MimeType) != 0 {
		var mime string
		if err := json.Unmarshal(wire.MimeType, &mime); err != nil || bytes.Equal(bytes.TrimSpace(wire.MimeType), []byte("null")) {
			return fmt.Errorf("gemini: mimeType must be a string")
		}
		v.MimeType = mime
	}
	*f = FileData(v)
	f.mimeTypePresent = len(wire.MimeType) != 0
	return captureExtra(data, &f.Extra, "mimeType", "fileUri")
}

func (p *Part) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"inlineData", "fileData"} {
		if value, present := fields[key]; present && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("gemini: %s must be an object", key)
		}
	}
	if _, inline := fields["inlineData"]; inline {
		if _, file := fields["fileData"]; file {
			return fmt.Errorf("gemini: part carries multiple media sources")
		}
	}
	type plain Part
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = Part(v)
	return captureExtra(data, &p.Extra,
		"text", "thought", "thoughtSignature", "inlineData", "fileData",
		"functionCall", "functionResponse", "executableCode", "codeExecutionResult",
		"toolCall", "toolResponse")
}

func (c *FunctionCall) UnmarshalJSON(data []byte) error {
	type plain FunctionCall
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*c = FunctionCall(v)
	return captureExtra(data, &c.Extra, "id", "name", "args")
}

func (f *FunctionResponse) UnmarshalJSON(data []byte) error {
	type plain FunctionResponse
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = FunctionResponse(v)
	return captureExtra(data, &f.Extra, "id", "name", "response", "parts")
}

func (t *Tool) UnmarshalJSON(data []byte) error {
	type plain Tool
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*t = Tool(v)
	if err := captureExtra(data, &t.Extra, "functionDeclarations"); err != nil {
		return err
	}
	// Keep source order separately from the lookup map: a wire Tool can
	// contain several built-ins and their order must survive normalization.
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("gemini: tool member key must be a string")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if key != "functionDeclarations" && !seen[key] {
			t.memberOrder = append(t.memberOrder, key)
			seen[key] = true
		}
	}
	return nil
}

func (f *FunctionDeclaration) UnmarshalJSON(data []byte) error {
	type plain FunctionDeclaration
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = FunctionDeclaration(v)
	return captureExtra(data, &f.Extra,
		"name", "description", "parameters", "parametersJsonSchema",
		"response", "responseJsonSchema")
}

func (t *ToolConfig) UnmarshalJSON(data []byte) error {
	type plain ToolConfig
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*t = ToolConfig(v)
	return captureExtra(data, &t.Extra, "functionCallingConfig")
}

func (f *FunctionCallingConfig) UnmarshalJSON(data []byte) error {
	type plain FunctionCallingConfig
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = FunctionCallingConfig(v)
	return captureExtra(data, &f.Extra, "mode", "allowedFunctionNames")
}

func (g *GenerationConfig) UnmarshalJSON(data []byte) error {
	type plain GenerationConfig
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*g = GenerationConfig(v)
	return captureExtra(data, &g.Extra,
		"temperature", "topP", "topK", "maxOutputTokens", "stopSequences",
		"candidateCount", "seed", "presencePenalty", "frequencyPenalty",
		"responseMimeType", "responseSchema", "responseJsonSchema",
		"responseLogprobs", "logprobs", "thinkingConfig")
}

func (t *ThinkingConfig) UnmarshalJSON(data []byte) error {
	type plain ThinkingConfig
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*t = ThinkingConfig(v)
	return captureExtra(data, &t.Extra, "thinkingLevel", "thinkingBudget", "includeThoughts")
}

func (r *Response) UnmarshalJSON(data []byte) error {
	type plain Response
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*r = Response(v)
	return captureExtra(data, &r.Extra,
		"responseId", "modelVersion", "candidates", "promptFeedback",
		"usageMetadata", "modelStatus", "serviceTier")
}

func (c *Candidate) UnmarshalJSON(data []byte) error {
	type plain Candidate
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*c = Candidate(v)
	return captureExtra(data, &c.Extra,
		"index", "content", "finishReason", "finishMessage", "safetyRatings",
		"citationMetadata", "groundingMetadata", "urlContextMetadata",
		"avgLogprobs", "logprobsResult", "tokenCount", "continuationToken")
}

func (p *PromptFeedback) UnmarshalJSON(data []byte) error {
	type plain PromptFeedback
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = PromptFeedback(v)
	return captureExtra(data, &p.Extra, "blockReason", "safetyRatings")
}

func (u *UsageMetadata) UnmarshalJSON(data []byte) error {
	type plain UsageMetadata
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*u = UsageMetadata(v)
	return captureExtra(data, &u.Extra,
		"promptTokenCount", "candidatesTokenCount", "totalTokenCount",
		"thoughtsTokenCount", "toolUsePromptTokenCount", "cachedContentTokenCount",
		"promptTokensDetails", "candidatesTokensDetails")
}
