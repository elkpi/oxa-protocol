package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// SpecVersion is the spec version stamped on every IR document on marshal and
// const-checked on unmarshal. It mirrors the specVersion const pinned by
// spec/schema/ir.schema.json; the schema-alignment test in json_test.go
// verifies the agreement.
const SpecVersion = "0.3.0"

// ---- blocks ---------------------------------------------------------------

type wireTextCitation struct {
	Source string `json:"source"`
	Value  string `json:"value"`
}

type wireTextBlock struct {
	Type      string             `json:"type"`
	Text      string             `json:"text"`
	Citations []wireTextCitation `json:"citations,omitempty"`
	Logprobs  string             `json:"logprobs,omitempty"`
	Signature string             `json:"signature,omitempty"`
	Phase     string             `json:"phase,omitempty"`
}

type wireRedactedThinkingBlock struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

type wireImageBlock struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

type wireToolUseBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Signature string          `json:"signature,omitempty"`
}

type wireToolResultBlock struct {
	Type      string            `json:"type"`
	ToolUseID string            `json:"tool_use_id"`
	Content   []json.RawMessage `json:"content"`
	IsError   bool              `json:"is_error,omitempty"`
	Status    string            `json:"status,omitempty"`
}

type wireThinkingBlock struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking"`
	Signature string `json:"signature,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

type wireToolReferenceBlock struct {
	Type     string `json:"type"`
	ToolName string `json:"tool_name"`
}

func hasNative(b Block) bool {
	switch v := b.(type) {
	case TextBlock:
		return len(v.Native) > 0
	case ThinkingBlock:
		return len(v.Native) > 0
	case RedactedThinkingBlock:
		return len(v.Native) > 0
	case EncryptedContentBlock:
		return len(v.Native) > 0
	case ServerToolUseBlock:
		return len(v.Native) > 0
	case WebSearchToolResultBlock:
		return len(v.Native) > 0
	case ToolReferenceBlock:
		return len(v.Native) > 0
	case ImageBlock:
		return len(v.Native) > 0
	case DocumentBlock:
		return len(v.Native) > 0
	case AudioBlock:
		return len(v.Native) > 0
	case ToolUseBlock:
		return len(v.Native) > 0
	case ToolResultBlock:
		if len(v.Native) > 0 {
			return true
		}
		for _, c := range v.Content {
			if hasNative(c) {
				return true
			}
		}
	case CustomToolUseBlock:
		return len(v.Native) > 0
	case CustomToolResultBlock:
		if len(v.Native) > 0 {
			return true
		}
		for _, c := range v.Output.Content {
			if hasNative(c) {
				return true
			}
		}
	case ApplyPatchToolUseBlock:
		return len(v.Native) > 0
	case ApplyPatchToolResultBlock:
		return len(v.Native) > 0
	case CompactionBlock:
		return len(v.Native) > 0
	}
	return false
}

// MarshalBlock renders one block in its canonical type-discriminated form.
func MarshalBlock(b Block) (json.RawMessage, error) {
	if value, ok := b.(WebSearchCallBlock); ok {
		return marshalWebSearchCall(value)
	}
	if hasNative(b) {
		return nil, fmt.Errorf("ir: native annotations are forbidden in response and event content blocks (spec/15)")
	}
	switch v := b.(type) {
	case ApplyPatchToolUseBlock:
		return marshalApplyPatchUse(v)
	case ApplyPatchToolResultBlock:
		return marshalApplyPatchResult(v)
	case CustomToolUseBlock:
		if v.ID == "" || v.Name == "" {
			return nil, fmt.Errorf("ir: custom call requires id/name")
		}
		if err := validateOpaqueString(v.Input); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			CustomToolUseBlock
		}{BlockTypeCustomToolUse, v})
	case CustomToolResultBlock:
		if v.ToolUseID == "" {
			return nil, fmt.Errorf("ir: custom result requires tool_use_id")
		}
		if err := validateCustomToolResultStatus(v.Status); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			CustomToolResultBlock
		}{BlockTypeCustomToolResult, v})
	case TextBlock:
		if err := validateMessagePhase(v.Phase); err != nil {
			return nil, err
		}
		var cites []wireTextCitation
		for _, c := range v.Citations {
			cites = append(cites, wireTextCitation(c))
		}
		return json.Marshal(wireTextBlock{Type: BlockTypeText, Text: v.Text, Citations: cites, Logprobs: v.Logprobs, Signature: v.Signature, Phase: v.Phase})
	case ThinkingBlock:
		if err := validateThinkingKind(v.Kind); err != nil {
			return nil, err
		}
		return json.Marshal(wireThinkingBlock{
			Type: BlockTypeThinking, Thinking: v.Thinking, Signature: v.Signature, Kind: v.Kind,
		})
	case RedactedThinkingBlock:
		return json.Marshal(wireRedactedThinkingBlock{
			Type: BlockTypeRedactedThinking, Data: v.Data,
		})
	case EncryptedContentBlock:
		if v.Data == "" {
			return nil, fmt.Errorf("ir: encrypted_content data is required")
		}
		return json.Marshal(wireRedactedThinkingBlock{
			Type: BlockTypeEncryptedContent, Data: v.Data,
		})
	case CompactionItemBlock:
		if v.EncryptedContent == "" {
			return nil, fmt.Errorf("ir: compaction_item encrypted_content is required")
		}
		return json.Marshal(struct {
			Type             string `json:"type"`
			EncryptedContent string `json:"encrypted_content"`
			ID               string `json:"id,omitempty"`
			CreatedBy        string `json:"created_by,omitempty"`
		}{BlockTypeCompactionItem, v.EncryptedContent, v.ID, v.CreatedBy})
	case ServerToolUseBlock:
		if v.ID == "" || v.Name == "" || len(v.Input) == 0 {
			return nil, fmt.Errorf("ir: server_tool_use requires id, name, and input")
		}
		return json.Marshal(struct {
			Type   string          `json:"type"`
			ID     string          `json:"id"`
			Name   string          `json:"name"`
			Input  json.RawMessage `json:"input"`
			Caller json.RawMessage `json:"caller,omitempty"`
		}{BlockTypeServerToolUse, v.ID, v.Name, v.Input, v.Caller})
	case WebSearchToolResultBlock:
		if v.ToolUseID == "" || len(v.Content) == 0 {
			return nil, fmt.Errorf("ir: web_search_tool_result requires tool_use_id and content")
		}
		return json.Marshal(struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			Caller    json.RawMessage `json:"caller,omitempty"`
		}{BlockTypeWebSearchToolResult, v.ToolUseID, v.Content, v.Caller})
	case ImageBlock:
		return json.Marshal(wireImageBlock{
			Type: BlockTypeImage, MediaType: v.MediaType, Data: v.Data, URL: v.URL,
		})
	case ToolUseBlock:
		if len(v.Input) == 0 {
			return nil, fmt.Errorf("ir: tool_use input is required (INV-1)")
		}
		return json.Marshal(wireToolUseBlock{
			Type: BlockTypeToolUse, ID: v.ID, Name: v.Name, Input: v.Input, Signature: v.Signature,
		})
	case ToolResultBlock:
		if err := validateToolResultStatus(v.Status, v.IsError); err != nil {
			return nil, err
		}
		content, err := marshalBlocks(v.Content)
		if err != nil {
			return nil, err
		}
		return json.Marshal(wireToolResultBlock{
			Type: BlockTypeToolResult, ToolUseID: v.ToolUseID, Content: content, IsError: v.IsError, Status: v.Status,
		})
	case RefusalBlock:
		if err := validateMessagePhase(v.Phase); err != nil {
			return nil, err
		}
		return json.Marshal(wireRefusalBlock{
			Type: BlockTypeRefusal, Refusal: v.Refusal, Category: v.Category, Phase: v.Phase,
		})
	case ToolReferenceBlock:
		if v.ToolName == "" {
			return nil, fmt.Errorf("ir: tool_reference tool_name is required")
		}
		return json.Marshal(wireToolReferenceBlock{
			Type: BlockTypeToolReference, ToolName: v.ToolName,
		})
	default:
		return nil, fmt.Errorf("ir: unknown block type %T", b)
	}
}

func marshalBlocks(blocks []Block) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(blocks))
	for i, b := range blocks {
		raw, err := MarshalBlock(b)
		if err != nil {
			return nil, fmt.Errorf("block[%d]: %w", i, err)
		}
		out = append(out, raw)
	}
	return out, nil
}

// UnmarshalBlock parses one type-discriminated block. The input of a
// tool_use block and the partial_json of an input_json_delta are kept as the
// exact source JSON string token, so decode/encode round-trips are
// byte-faithful (INV-1).
func UnmarshalBlock(data []byte) (Block, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var natCheck struct {
		Native []json.RawMessage `json:"native"`
	}
	if err := json.Unmarshal(data, &natCheck); err == nil && len(natCheck.Native) > 0 {
		return nil, fmt.Errorf("ir: native annotations are forbidden in response and event content blocks (spec/15)")
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case BlockTypeWebSearchCall:
		return unmarshalWebSearchCall(data)
	case BlockTypeApplyPatchToolUse, BlockTypeApplyPatchToolResult:
		return unmarshalApplyPatchBlock(data, head.Type)
	case BlockTypeCustomToolUse:
		var b CustomToolUseBlock
		if err := json.Unmarshal(data, &b); err != nil {
			return nil, err
		}
		if b.ID == "" || b.Name == "" {
			return nil, fmt.Errorf("ir: custom call requires id/name")
		}
		if err := validateOpaqueString(b.Input); err != nil {
			return nil, err
		}
		return b, nil
	case BlockTypeCustomToolResult:
		var w struct {
			ToolUseID string          `json:"tool_use_id"`
			Output    json.RawMessage `json:"output"`
			Status    string          `json:"status,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.ToolUseID == "" {
			return nil, fmt.Errorf("ir: custom result requires tool_use_id")
		}
		if err := validateCustomToolResultStatus(w.Status); err != nil {
			return nil, err
		}
		var output CustomToolOutput
		if err := output.UnmarshalJSON(w.Output); err != nil {
			return nil, err
		}
		return CustomToolResultBlock{ToolUseID: w.ToolUseID, Output: output, Status: w.Status}, nil
	case BlockTypeText:
		var w wireTextBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateMessagePhase(w.Phase); err != nil {
			return nil, err
		}
		var cites []TextCitation
		for _, c := range w.Citations {
			if c.Source != CitationSourceAnthropic && c.Source != CitationSourceOpenAI {
				return nil, fmt.Errorf("ir: unknown citation source %q", c.Source)
			}
			if err := ValidateCitation(c.Source, c.Value); err != nil {
				return nil, err
			}
			cites = append(cites, TextCitation(c))
		}
		return TextBlock{Text: w.Text, Citations: cites, Logprobs: w.Logprobs, Signature: w.Signature, Phase: w.Phase}, nil
	case BlockTypeThinking:
		var w wireThinkingBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateThinkingKind(w.Kind); err != nil {
			return nil, err
		}
		return ThinkingBlock{Thinking: w.Thinking, Signature: w.Signature, Kind: w.Kind}, nil
	case BlockTypeRedactedThinking:
		var w wireRedactedThinkingBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return RedactedThinkingBlock{Data: w.Data}, nil
	case BlockTypeEncryptedContent:
		var w wireRedactedThinkingBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.Data == "" {
			return nil, fmt.Errorf("ir: encrypted_content data is required")
		}
		return EncryptedContentBlock{Data: w.Data}, nil
	case BlockTypeCompactionItem:
		var cw struct {
			EncryptedContent string `json:"encrypted_content"`
			ID               string `json:"id"`
			CreatedBy        string `json:"created_by"`
		}
		if err := json.Unmarshal(data, &cw); err != nil {
			return nil, err
		}
		if cw.EncryptedContent == "" {
			return nil, fmt.Errorf("ir: compaction_item encrypted_content is required")
		}
		return CompactionItemBlock{EncryptedContent: cw.EncryptedContent, ID: cw.ID, CreatedBy: cw.CreatedBy}, nil
	case BlockTypeServerToolUse:
		var sw struct {
			ID     string          `json:"id"`
			Name   string          `json:"name"`
			Input  json.RawMessage `json:"input"`
			Caller json.RawMessage `json:"caller"`
		}
		if err := json.Unmarshal(data, &sw); err != nil {
			return nil, err
		}
		if sw.ID == "" || sw.Name == "" || len(sw.Input) == 0 {
			return nil, fmt.Errorf("ir: server_tool_use requires id, name, and input")
		}
		return ServerToolUseBlock{ID: sw.ID, Name: sw.Name, Input: sw.Input, Caller: sw.Caller}, nil
	case BlockTypeWebSearchToolResult:
		var ww struct {
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			Caller    json.RawMessage `json:"caller"`
		}
		if err := json.Unmarshal(data, &ww); err != nil {
			return nil, err
		}
		if ww.ToolUseID == "" || len(ww.Content) == 0 {
			return nil, fmt.Errorf("ir: web_search_tool_result requires tool_use_id and content")
		}
		return WebSearchToolResultBlock{ToolUseID: ww.ToolUseID, Content: ww.Content, Caller: ww.Caller}, nil
	case BlockTypeImage:
		var w wireImageBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ImageBlock{MediaType: w.MediaType, Data: w.Data, URL: w.URL}, nil
	case BlockTypeToolUse:
		var w wireToolUseBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if len(w.Input) == 0 {
			return nil, fmt.Errorf("ir: tool_use input is required (INV-1)")
		}
		return ToolUseBlock{ID: w.ID, Name: w.Name, Input: w.Input, Signature: w.Signature}, nil
	case BlockTypeToolResult:
		var w wireToolResultBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateToolResultStatus(w.Status, w.IsError); err != nil {
			return nil, err
		}
		content := make([]Block, 0, len(w.Content))
		for i, raw := range w.Content {
			b, err := UnmarshalBlock(raw)
			if err != nil {
				return nil, fmt.Errorf("content[%d]: %w", i, err)
			}
			content = append(content, b)
		}
		return ToolResultBlock{
			ToolUseID: w.ToolUseID, Content: content, IsError: w.IsError, Status: w.Status,
		}, nil
	case BlockTypeRefusal:
		var w wireRefusalBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateMessagePhase(w.Phase); err != nil {
			return nil, err
		}
		return RefusalBlock{Refusal: w.Refusal, Category: w.Category, Phase: w.Phase}, nil
	case BlockTypeToolReference:
		var w wireToolReferenceBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.ToolName == "" {
			return nil, fmt.Errorf("ir: tool_reference tool_name is required")
		}
		return ToolReferenceBlock{ToolName: w.ToolName}, nil
	default:
		if head.Type == BlockTypeWebSearchCall {
			return unmarshalWebSearchCall(data)
		}
		return nil, fmt.Errorf("ir: unknown block type %q", head.Type)
	}
}

func unmarshalBlocks(raws []json.RawMessage) ([]Block, error) {
	out := make([]Block, 0, len(raws))
	for i, raw := range raws {
		b, err := UnmarshalBlock(raw)
		if err != nil {
			return nil, fmt.Errorf("content[%d]: %w", i, err)
		}
		out = append(out, b)
	}
	return out, nil
}

type wireSystemBlock struct {
	Type   string             `json:"type"`
	Text   string             `json:"text"`
	Role   string             `json:"role,omitempty"`
	Native []NativeAnnotation `json:"native,omitempty"`
}

func marshalRequestApplyPatchUse(b ApplyPatchToolUseBlock) (json.RawMessage, error) {
	if b.ID == "" || (b.Status != ApplyPatchCallInProgress && b.Status != ApplyPatchCallCompleted) {
		return nil, fmt.Errorf("ir: apply patch call requires nonempty id and valid call status")
	}
	operation, err := MarshalApplyPatchOperation(b.Operation)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Type      string               `json:"type"`
		ID        string               `json:"id"`
		Status    ApplyPatchCallStatus `json:"status"`
		Operation json.RawMessage      `json:"operation"`
		Native    []NativeAnnotation   `json:"native,omitempty"`
	}{BlockTypeApplyPatchToolUse, b.ID, b.Status, operation, b.Native})
}

func marshalRequestApplyPatchResult(b ApplyPatchToolResultBlock) (json.RawMessage, error) {
	if b.ToolUseID == "" || (b.Status != ApplyPatchResultCompleted && b.Status != ApplyPatchResultFailed) {
		return nil, fmt.Errorf("ir: apply patch result requires nonempty tool_use_id and valid result status")
	}
	return json.Marshal(struct {
		Type      string                 `json:"type"`
		ToolUseID string                 `json:"tool_use_id"`
		Status    ApplyPatchResultStatus `json:"status"`
		Output    *string                `json:"output,omitempty"`
		Native    []NativeAnnotation     `json:"native,omitempty"`
	}{BlockTypeApplyPatchToolResult, b.ToolUseID, b.Status, b.Output, b.Native})
}

func marshalRequestBlock(b Block) (json.RawMessage, error) {
	switch v := b.(type) {
	case WebSearchCallBlock:
		return marshalWebSearchCall(v)
	case ApplyPatchToolUseBlock:
		return marshalRequestApplyPatchUse(v)
	case ApplyPatchToolResultBlock:
		return marshalRequestApplyPatchResult(v)
	case CustomToolUseBlock:
		if v.ID == "" || v.Name == "" {
			return nil, fmt.Errorf("ir: custom call requires id/name")
		}
		if err := validateOpaqueString(v.Input); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			CustomToolUseBlock
		}{BlockTypeCustomToolUse, v})
	case CustomToolResultBlock:
		if v.ToolUseID == "" {
			return nil, fmt.Errorf("ir: custom result requires tool_use_id")
		}
		if err := validateCustomToolResultStatus(v.Status); err != nil {
			return nil, err
		}
		var outputRaw json.RawMessage
		if v.Output.Text != nil {
			b, err := json.Marshal(*v.Output.Text)
			if err != nil {
				return nil, err
			}
			outputRaw = b
		} else {
			raws, err := marshalRequestBlocks(v.Output.Content)
			if err != nil {
				return nil, err
			}
			b, err := json.Marshal(raws)
			if err != nil {
				return nil, err
			}
			outputRaw = b
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			ToolUseID string             `json:"tool_use_id"`
			Output    json.RawMessage    `json:"output"`
			Status    string             `json:"status,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeCustomToolResult, v.ToolUseID, outputRaw, v.Status, v.Native})
	case TextBlock:
		if err := validateMessagePhase(v.Phase); err != nil {
			return nil, err
		}
		var cites []wireTextCitation
		for _, c := range v.Citations {
			cites = append(cites, wireTextCitation(c))
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			Text      string             `json:"text"`
			Citations []wireTextCitation `json:"citations,omitempty"`
			Logprobs  string             `json:"logprobs,omitempty"`
			Signature string             `json:"signature,omitempty"`
			Phase     string             `json:"phase,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeText, v.Text, cites, v.Logprobs, v.Signature, v.Phase, v.Native})
	case ThinkingBlock:
		if err := validateThinkingKind(v.Kind); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			Thinking  string             `json:"thinking"`
			Signature string             `json:"signature,omitempty"`
			Kind      string             `json:"kind,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeThinking, v.Thinking, v.Signature, v.Kind, v.Native})
	case RedactedThinkingBlock:
		return json.Marshal(struct {
			Type   string             `json:"type"`
			Data   string             `json:"data"`
			Native []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeRedactedThinking, v.Data, v.Native})
	case EncryptedContentBlock:
		if v.Data == "" {
			return nil, fmt.Errorf("ir: encrypted_content data is required")
		}
		return json.Marshal(struct {
			Type   string             `json:"type"`
			Data   string             `json:"data"`
			Native []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeEncryptedContent, v.Data, v.Native})
	case CompactionItemBlock:
		if v.EncryptedContent == "" {
			return nil, fmt.Errorf("ir: compaction_item encrypted_content is required")
		}
		return json.Marshal(struct {
			Type             string `json:"type"`
			EncryptedContent string `json:"encrypted_content"`
			ID               string `json:"id,omitempty"`
			CreatedBy        string `json:"created_by,omitempty"`
		}{BlockTypeCompactionItem, v.EncryptedContent, v.ID, v.CreatedBy})
	case ServerToolUseBlock:
		if v.ID == "" || v.Name == "" || len(v.Input) == 0 {
			return nil, fmt.Errorf("ir: server_tool_use requires id, name, and input")
		}
		return json.Marshal(struct {
			Type   string             `json:"type"`
			ID     string             `json:"id"`
			Name   string             `json:"name"`
			Input  json.RawMessage    `json:"input"`
			Caller json.RawMessage    `json:"caller,omitempty"`
			Native []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeServerToolUse, v.ID, v.Name, v.Input, v.Caller, v.Native})
	case WebSearchToolResultBlock:
		if v.ToolUseID == "" || len(v.Content) == 0 {
			return nil, fmt.Errorf("ir: web_search_tool_result requires tool_use_id and content")
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			ToolUseID string             `json:"tool_use_id"`
			Content   json.RawMessage    `json:"content"`
			Caller    json.RawMessage    `json:"caller,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeWebSearchToolResult, v.ToolUseID, v.Content, v.Caller, v.Native})
	case ImageBlock:
		return json.Marshal(struct {
			Type      string             `json:"type"`
			MediaType string             `json:"media_type,omitempty"`
			Data      string             `json:"data,omitempty"`
			URL       string             `json:"url,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeImage, v.MediaType, v.Data, v.URL, v.Native})
	case AudioBlock:
		if err := v.Source.Validate(); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			AudioBlock
		}{BlockTypeAudio, v})
	case DocumentBlock:
		content, err := marshalRequestBlocks(v.Content)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type        string             `json:"type"`
			MediaType   string             `json:"media_type,omitempty"`
			Data        string             `json:"data,omitempty"`
			URL         string             `json:"url,omitempty"`
			FileID      string             `json:"file_id,omitempty"`
			Text        string             `json:"text,omitempty"`
			ContentText string             `json:"content_text,omitempty"`
			Content     []json.RawMessage  `json:"content,omitempty"`
			Native      []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeDocument, v.MediaType, v.Data, v.URL, v.FileID, v.Text, v.ContentText, content, v.Native})
	case ToolUseBlock:
		if len(v.Input) == 0 {
			return nil, fmt.Errorf("ir: tool_use input is required (INV-1)")
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			ID        string             `json:"id"`
			Name      string             `json:"name"`
			Input     json.RawMessage    `json:"input"`
			Signature string             `json:"signature,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeToolUse, v.ID, v.Name, v.Input, v.Signature, v.Native})
	case ToolResultBlock:
		if err := validateToolResultStatus(v.Status, v.IsError); err != nil {
			return nil, err
		}
		content, err := marshalRequestBlocks(v.Content)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type      string             `json:"type"`
			ToolUseID string             `json:"tool_use_id"`
			Content   []json.RawMessage  `json:"content"`
			IsError   bool               `json:"is_error,omitempty"`
			Status    string             `json:"status,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeToolResult, v.ToolUseID, content, v.IsError, v.Status, v.Native})
	case RefusalBlock:
		if err := validateMessagePhase(v.Phase); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type     string             `json:"type"`
			Refusal  string             `json:"refusal"`
			Category string             `json:"category,omitempty"`
			Phase    string             `json:"phase,omitempty"`
			Native   []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeRefusal, v.Refusal, v.Category, v.Phase, v.Native})
	case ToolReferenceBlock:
		if v.ToolName == "" {
			return nil, fmt.Errorf("ir: tool_reference tool_name is required")
		}
		return json.Marshal(struct {
			Type     string             `json:"type"`
			ToolName string             `json:"tool_name"`
			Native   []NativeAnnotation `json:"native,omitempty"`
		}{BlockTypeToolReference, v.ToolName, v.Native})
	case CompactionBlock:
		return marshalCompaction(v, true)
	default:
		return nil, fmt.Errorf("ir: unknown block type %T", b)
	}
}

func marshalRequestBlocks(blocks []Block) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(blocks))
	for i, b := range blocks {
		raw, err := marshalRequestBlock(b)
		if err != nil {
			return nil, fmt.Errorf("block[%d]: %w", i, err)
		}
		out = append(out, raw)
	}
	return out, nil
}

func unmarshalRequestBlock(data []byte) (Block, error) {
	var head struct {
		Type   string             `json:"type"`
		Native []NativeAnnotation `json:"native,omitempty"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case BlockTypeApplyPatchToolUse, BlockTypeApplyPatchToolResult:
		b, err := unmarshalApplyPatchBlock(data, head.Type)
		if err != nil {
			return nil, err
		}
		if len(head.Native) > 0 {
			switch v := b.(type) {
			case ApplyPatchToolUseBlock:
				v.Native = head.Native
				return v, nil
			case ApplyPatchToolResultBlock:
				v.Native = head.Native
				return v, nil
			}
		}
		return b, nil
	case BlockTypeCustomToolUse:
		var b CustomToolUseBlock
		if err := json.Unmarshal(data, &b); err != nil {
			return nil, err
		}
		if b.ID == "" || b.Name == "" {
			return nil, fmt.Errorf("ir: custom call requires id/name")
		}
		if err := validateOpaqueString(b.Input); err != nil {
			return nil, err
		}
		b.Native = head.Native
		return b, nil
	case BlockTypeCustomToolResult:
		var w struct {
			ToolUseID string             `json:"tool_use_id"`
			Output    json.RawMessage    `json:"output"`
			Status    string             `json:"status,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.ToolUseID == "" {
			return nil, fmt.Errorf("ir: custom result requires tool_use_id")
		}
		if err := validateCustomToolResultStatus(w.Status); err != nil {
			return nil, err
		}
		var output CustomToolOutput
		trimmed := bytes.TrimSpace(w.Output)
		if len(trimmed) > 0 && trimmed[0] == '"' {
			var text string
			if err := json.Unmarshal(trimmed, &text); err != nil {
				return nil, err
			}
			output.Text = &text
		} else if len(trimmed) > 0 && trimmed[0] == '[' {
			var raws []json.RawMessage
			if err := json.Unmarshal(trimmed, &raws); err != nil {
				return nil, err
			}
			content, err := unmarshalRequestBlocks(raws)
			if err != nil {
				return nil, err
			}
			output.Content = content
		} else {
			return nil, fmt.Errorf("ir: custom output must be a string or content list")
		}
		return CustomToolResultBlock{ToolUseID: w.ToolUseID, Output: output, Status: w.Status, Native: w.Native}, nil
	case BlockTypeText:
		var w struct {
			Text      string             `json:"text"`
			Citations []wireTextCitation `json:"citations,omitempty"`
			Logprobs  string             `json:"logprobs,omitempty"`
			Signature string             `json:"signature,omitempty"`
			Phase     string             `json:"phase,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateMessagePhase(w.Phase); err != nil {
			return nil, err
		}
		var cites []TextCitation
		for _, c := range w.Citations {
			if c.Source != CitationSourceAnthropic && c.Source != CitationSourceOpenAI {
				return nil, fmt.Errorf("ir: unknown citation source %q", c.Source)
			}
			if err := ValidateCitation(c.Source, c.Value); err != nil {
				return nil, err
			}
			cites = append(cites, TextCitation(c))
		}
		return TextBlock{Text: w.Text, Citations: cites, Native: w.Native, Logprobs: w.Logprobs, Signature: w.Signature, Phase: w.Phase}, nil
	case BlockTypeThinking:
		var w struct {
			Thinking  string             `json:"thinking"`
			Signature string             `json:"signature,omitempty"`
			Kind      string             `json:"kind,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateThinkingKind(w.Kind); err != nil {
			return nil, err
		}
		return ThinkingBlock{Thinking: w.Thinking, Signature: w.Signature, Kind: w.Kind, Native: w.Native}, nil
	case BlockTypeRedactedThinking:
		var w struct {
			Data   string             `json:"data"`
			Native []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return RedactedThinkingBlock{Data: w.Data, Native: w.Native}, nil
	case BlockTypeEncryptedContent:
		var ew struct {
			Data   string             `json:"data"`
			Native []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &ew); err != nil {
			return nil, err
		}
		if ew.Data == "" {
			return nil, fmt.Errorf("ir: encrypted_content data is required")
		}
		return EncryptedContentBlock{Data: ew.Data, Native: ew.Native}, nil
	case BlockTypeCompactionItem:
		var cw struct {
			EncryptedContent string `json:"encrypted_content"`
			ID               string `json:"id"`
			CreatedBy        string `json:"created_by"`
		}
		if err := json.Unmarshal(data, &cw); err != nil {
			return nil, err
		}
		if cw.EncryptedContent == "" {
			return nil, fmt.Errorf("ir: compaction_item encrypted_content is required")
		}
		return CompactionItemBlock{EncryptedContent: cw.EncryptedContent, ID: cw.ID, CreatedBy: cw.CreatedBy}, nil
	case BlockTypeServerToolUse:
		var sw struct {
			ID     string             `json:"id"`
			Name   string             `json:"name"`
			Input  json.RawMessage    `json:"input"`
			Caller json.RawMessage    `json:"caller"`
			Native []NativeAnnotation `json:"native"`
		}
		if err := json.Unmarshal(data, &sw); err != nil {
			return nil, err
		}
		if sw.ID == "" || sw.Name == "" || len(sw.Input) == 0 {
			return nil, fmt.Errorf("ir: server_tool_use requires id, name, and input")
		}
		return ServerToolUseBlock{ID: sw.ID, Name: sw.Name, Input: sw.Input, Caller: sw.Caller, Native: sw.Native}, nil
	case BlockTypeWebSearchToolResult:
		var ww struct {
			ToolUseID string             `json:"tool_use_id"`
			Content   json.RawMessage    `json:"content"`
			Caller    json.RawMessage    `json:"caller"`
			Native    []NativeAnnotation `json:"native"`
		}
		if err := json.Unmarshal(data, &ww); err != nil {
			return nil, err
		}
		if ww.ToolUseID == "" || len(ww.Content) == 0 {
			return nil, fmt.Errorf("ir: web_search_tool_result requires tool_use_id and content")
		}
		return WebSearchToolResultBlock{ToolUseID: ww.ToolUseID, Content: ww.Content, Caller: ww.Caller, Native: ww.Native}, nil
	case BlockTypeImage:
		var w struct {
			MediaType string             `json:"media_type,omitempty"`
			Data      string             `json:"data,omitempty"`
			URL       string             `json:"url,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ImageBlock{MediaType: w.MediaType, Data: w.Data, URL: w.URL, Native: w.Native}, nil
	case BlockTypeAudio:
		var w AudioBlock
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := w.Source.Validate(); err != nil {
			return nil, err
		}
		return w, nil
	case BlockTypeDocument:
		var w struct {
			MediaType   string             `json:"media_type,omitempty"`
			Data        string             `json:"data,omitempty"`
			URL         string             `json:"url,omitempty"`
			FileID      string             `json:"file_id,omitempty"`
			Text        string             `json:"text,omitempty"`
			ContentText string             `json:"content_text,omitempty"`
			Content     []json.RawMessage  `json:"content,omitempty"`
			Native      []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		content := make([]Block, 0, len(w.Content))
		for i, raw := range w.Content {
			b, err := unmarshalRequestBlock(raw)
			if err != nil {
				return nil, fmt.Errorf("ir: document content[%d]: %w", i, err)
			}
			content = append(content, b)
		}
		return DocumentBlock{
			MediaType: w.MediaType, Data: w.Data, URL: w.URL, FileID: w.FileID,
			Text: w.Text, ContentText: w.ContentText, Content: content, Native: w.Native,
		}, nil
	case BlockTypeToolUse:
		var w struct {
			ID        string             `json:"id"`
			Name      string             `json:"name"`
			Input     json.RawMessage    `json:"input"`
			Signature string             `json:"signature,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if len(w.Input) == 0 {
			return nil, fmt.Errorf("ir: tool_use input is required (INV-1)")
		}
		return ToolUseBlock{ID: w.ID, Name: w.Name, Input: w.Input, Native: w.Native, Signature: w.Signature}, nil
	case BlockTypeToolResult:
		var w struct {
			ToolUseID string             `json:"tool_use_id"`
			Content   []json.RawMessage  `json:"content"`
			IsError   bool               `json:"is_error,omitempty"`
			Status    string             `json:"status,omitempty"`
			Native    []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateToolResultStatus(w.Status, w.IsError); err != nil {
			return nil, err
		}
		content := make([]Block, 0, len(w.Content))
		for i, raw := range w.Content {
			b, err := unmarshalRequestBlock(raw)
			if err != nil {
				return nil, fmt.Errorf("content[%d]: %w", i, err)
			}
			content = append(content, b)
		}
		return ToolResultBlock{
			ToolUseID: w.ToolUseID, Content: content, IsError: w.IsError, Status: w.Status, Native: w.Native,
		}, nil
	case BlockTypeRefusal:
		var w struct {
			Refusal  string             `json:"refusal"`
			Category string             `json:"category,omitempty"`
			Phase    string             `json:"phase,omitempty"`
			Native   []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateMessagePhase(w.Phase); err != nil {
			return nil, err
		}
		return RefusalBlock{Refusal: w.Refusal, Category: w.Category, Phase: w.Phase, Native: w.Native}, nil
	case BlockTypeToolReference:
		var w struct {
			ToolName string             `json:"tool_name"`
			Native   []NativeAnnotation `json:"native,omitempty"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.ToolName == "" {
			return nil, fmt.Errorf("ir: tool_reference tool_name is required")
		}
		return ToolReferenceBlock{ToolName: w.ToolName, Native: w.Native}, nil
	case BlockTypeCompaction:
		return unmarshalCompaction(data, true)
	default:
		if head.Type == BlockTypeWebSearchCall {
			return unmarshalWebSearchCall(data)
		}
		return nil, fmt.Errorf("ir: unknown block type %q", head.Type)
	}
}

func unmarshalRequestBlocks(raws []json.RawMessage) ([]Block, error) {
	out := make([]Block, 0, len(raws))
	for i, raw := range raws {
		b, err := unmarshalRequestBlock(raw)
		if err != nil {
			return nil, fmt.Errorf("block[%d]: %w", i, err)
		}
		out = append(out, b)
	}
	return out, nil
}

// ---- request document ------------------------------------------------------

type wireRequest struct {
	SpecVersion      string             `json:"specVersion"`
	Model            string             `json:"model"`
	System           []wireSystemBlock  `json:"system,omitempty"`
	Messages         []wireMessage      `json:"messages"`
	Tools            []wireTool         `json:"tools,omitempty"`
	ToolChoice       *wireToolChoice    `json:"tool_choice,omitempty"`
	Params           *wireParams        `json:"params,omitempty"`
	Metadata         map[string]string  `json:"metadata,omitempty"`
	Native           []NativeAnnotation `json:"native,omitempty"`
	ToolChangeGroups []ToolChangeGroup  `json:"tool_change_groups,omitempty"`
	CompactionItems  []CompactionItem   `json:"compaction_items,omitempty"`
}

type wireMessage struct {
	Role    Role              `json:"role"`
	Content []json.RawMessage `json:"content"`
}

type wireTool struct {
	Name        string             `json:"name,omitempty"`
	Description string             `json:"description,omitempty"`
	InputSchema json.RawMessage    `json:"input_schema,omitempty"`
	Strict      *bool              `json:"strict,omitempty"`
	Type        string             `json:"type,omitempty"`
	Format      *CustomToolFormat  `json:"format,omitempty"`
	Native      []NativeAnnotation `json:"native,omitempty"`
	Source      string             `json:"source,omitempty"`
	Definition  string             `json:"definition,omitempty"`
}

type wireToolChoice struct {
	Mode            string `json:"mode"`
	Name            string `json:"name,omitempty"`
	ToolType        string `json:"tool_type,omitempty"`
	DisableParallel *bool  `json:"disable_parallel,omitempty"`
}

type wireResponseFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

func (rf *wireResponseFormat) UnmarshalJSON(data []byte) error {
	type shadow wireResponseFormat
	var value shadow
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if raw, present := fields["name"]; present && (value.Name == "" || string(raw) == "null") {
		return fmt.Errorf("params.response_format name must be non-empty when present")
	}
	*rf = wireResponseFormat(value)
	return nil
}

type wireParams struct {
	Temperature     *float64            `json:"temperature,omitempty"`
	TopP            *float64            `json:"top_p,omitempty"`
	MaxTokens       *int64              `json:"max_tokens,omitempty"`
	StopSequences   []string            `json:"stop_sequences,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
	Verbosity       string              `json:"verbosity,omitempty"`
	ResponseFormat  *wireResponseFormat `json:"response_format,omitempty"`
	Logprobs        *bool               `json:"logprobs,omitempty"`
	TopLogprobs     *int                `json:"top_logprobs,omitempty"`
}

func (p *wireParams) UnmarshalJSON(data []byte) error {
	type plain wireParams
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if value, present := fields["verbosity"]; present {
		if string(value) == "null" || !validVerbosity(decoded.Verbosity) {
			return fmt.Errorf("ir: invalid params.verbosity")
		}
	}
	if value, present := fields["top_logprobs"]; present {
		if string(value) == "null" || decoded.TopLogprobs == nil || *decoded.TopLogprobs < 0 {
			return fmt.Errorf("ir: invalid params.top_logprobs")
		}
	}
	if value, present := fields["logprobs"]; present && string(value) == "null" {
		return fmt.Errorf("ir: invalid params.logprobs")
	}
	*p = wireParams(decoded)
	return nil
}

type wireRefusalBlock struct {
	Type     string `json:"type"`
	Refusal  string `json:"refusal"`
	Category string `json:"category,omitempty"`
	Phase    string `json:"phase,omitempty"`
}

func validateThinkingKind(kind string) error {
	if !ValidThinkingKind(kind) {
		return fmt.Errorf("ir: unknown thinking kind %q", kind)
	}
	return nil
}

func validateMessagePhase(phase string) error {
	if !ValidMessagePhase(phase) {
		return fmt.Errorf("ir: unknown message phase %q", phase)
	}
	return nil
}

func validVerbosity(value string) bool {
	return value == "low" || value == "medium" || value == "high"
}

func validateWireResponseFormat(rf *wireResponseFormat) error {
	if rf == nil {
		return nil
	}
	switch rf.Type {
	case "text", "json_object":
		return nil
	case "json_schema":
		if len(rf.Schema) == 0 {
			return fmt.Errorf("params.response_format json_schema requires schema")
		}
		var schema map[string]json.RawMessage
		if err := json.Unmarshal(rf.Schema, &schema); err != nil || schema == nil {
			return fmt.Errorf("params.response_format json_schema schema must be an object")
		}
		return nil
	default:
		return fmt.Errorf("invalid params.response_format type %q", rf.Type)
	}
}

// MarshalRequest renders a Request as a canonical IR document, stamping
// specVersion.
func MarshalRequest(req *Request) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("ir: nil request")
	}
	if err := validateCompactionAndToolChangeGroups(req); err != nil {
		return nil, err
	}
	if req.Params.Verbosity != "" && !validVerbosity(req.Params.Verbosity) {
		return nil, fmt.Errorf("ir: invalid params.verbosity")
	}
	if req.Params.TopLogprobs != nil && *req.Params.TopLogprobs < 0 {
		return nil, fmt.Errorf("ir: invalid params.top_logprobs")
	}
	for k := range req.Metadata {
		if k == "" {
			return nil, fmt.Errorf("ir: metadata key cannot be empty")
		}
	}
	if req.Params.ResponseFormat != nil {
		rf := req.Params.ResponseFormat
		if err := validateWireResponseFormat(&wireResponseFormat{
			Type: rf.Type, Name: rf.Name, Description: rf.Description, Schema: rf.Schema, Strict: rf.Strict,
		}); err != nil {
			return nil, err
		}
	}
	system := make([]wireSystemBlock, 0, len(req.System))
	for _, s := range req.System {
		if s.Role != "" && s.Role != SystemRoleDeveloper {
			return nil, fmt.Errorf("ir: system role %q is not supported", s.Role)
		}
		system = append(system, wireSystemBlock{Type: BlockTypeText, Text: s.Text, Role: s.Role, Native: s.Native})
	}
	messages := make([]wireMessage, 0, len(req.Messages))
	for i, m := range req.Messages {
		if m.Role != RoleUser {
			if err := rejectAudioBlocks(m.Content, fmt.Sprintf("messages[%d].content", i)); err != nil {
				return nil, err
			}
		}
		content, err := marshalRequestBlocks(m.Content)
		if err != nil {
			return nil, fmt.Errorf("messages[%d]: %w", i, err)
		}
		messages = append(messages, wireMessage{Role: m.Role, Content: content})
	}
	tools := make([]wireTool, 0, len(req.Tools))
	for _, t := range req.Tools {
		if err := validateTool(t); err != nil {
			return nil, err
		}
		if t.Type == ToolTypeFunction {
			t.Type = ""
		}
		tools = append(tools, wireTool(t))
	}
	if err := validateToolChoice(req.ToolChoice); err != nil {
		return nil, err
	}
	if err := ValidateCustomConversation(req); err != nil {
		return nil, err
	}
	var tc *wireToolChoice
	if req.ToolChoice != nil {
		tc = &wireToolChoice{
			Mode:            req.ToolChoice.Mode,
			Name:            req.ToolChoice.Name,
			ToolType:        req.ToolChoice.ToolType,
			DisableParallel: req.ToolChoice.DisableParallel,
		}
	}
	var params *wireParams
	if req.Params.set() {
		params = &wireParams{
			Temperature:     req.Params.Temperature,
			TopP:            req.Params.TopP,
			MaxTokens:       req.Params.MaxTokens,
			StopSequences:   req.Params.StopSequences,
			ReasoningEffort: req.Params.ReasoningEffort,
			Verbosity:       req.Params.Verbosity,
			Logprobs:        req.Params.Logprobs,
			TopLogprobs:     req.Params.TopLogprobs,
		}
		if req.Params.ResponseFormat != nil {
			params.ResponseFormat = &wireResponseFormat{
				Type:        req.Params.ResponseFormat.Type,
				Name:        req.Params.ResponseFormat.Name,
				Description: req.Params.ResponseFormat.Description,
				Schema:      req.Params.ResponseFormat.Schema,
				Strict:      req.Params.ResponseFormat.Strict,
			}
		}
	}
	data, err := json.Marshal(wireRequest{
		SpecVersion:      SpecVersion,
		Model:            req.Model,
		System:           system,
		Messages:         messages,
		Tools:            tools,
		ToolChoice:       tc,
		Params:           params,
		Metadata:         req.Metadata,
		Native:           req.Native,
		ToolChangeGroups: req.ToolChangeGroups,
		CompactionItems:  req.CompactionItems,
	})
	if err != nil {
		return nil, err
	}
	if rf := req.Params.ResponseFormat; rf != nil && rf.Type == ResponseFormatJSONSchema {
		return replaceRawJSONValue(data, []string{"params", "response_format", "schema"}, rf.Schema)
	}
	return data, nil
}

// UnmarshalRequest parses a canonical IR request document, const-checking
// specVersion.
func UnmarshalRequest(data []byte) (*Request, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var w wireRequest
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	if err := checkSpecVersion(w.SpecVersion); err != nil {
		return nil, err
	}
	if w.Params != nil {
		if err := validateWireResponseFormat(w.Params.ResponseFormat); err != nil {
			return nil, err
		}
	}
	for k := range w.Metadata {
		if k == "" {
			return nil, fmt.Errorf("ir: metadata key cannot be empty")
		}
	}
	req := &Request{Model: w.Model, Metadata: w.Metadata, Native: w.Native}
	for _, s := range w.System {
		if s.Type != "" && s.Type != BlockTypeText {
			return nil, fmt.Errorf("ir: system blocks must be text blocks")
		}
		if s.Role != "" && s.Role != SystemRoleDeveloper {
			return nil, fmt.Errorf("ir: system role %q is not supported", s.Role)
		}
		req.System = append(req.System, SystemBlock{Text: s.Text, Role: s.Role, Native: s.Native})
	}
	for i, m := range w.Messages {
		content, err := unmarshalRequestBlocks(m.Content)
		if err != nil {
			return nil, fmt.Errorf("messages[%d]: %w", i, err)
		}
		if m.Role != RoleUser {
			if err := rejectAudioBlocks(content, fmt.Sprintf("messages[%d].content", i)); err != nil {
				return nil, err
			}
		}
		req.Messages = append(req.Messages, Message{Role: m.Role, Content: content})
	}
	for _, t := range w.Tools {
		tool := Tool(t)
		if err := validateTool(tool); err != nil {
			return nil, err
		}
		req.Tools = append(req.Tools, tool)
	}
	if w.ToolChoice != nil {
		req.ToolChoice = &ToolChoice{
			Mode:            w.ToolChoice.Mode,
			Name:            w.ToolChoice.Name,
			ToolType:        w.ToolChoice.ToolType,
			DisableParallel: w.ToolChoice.DisableParallel,
		}
		if err := validateToolChoice(req.ToolChoice); err != nil {
			return nil, err
		}
	}
	if w.Params != nil {
		req.Params = Params{
			Temperature:     w.Params.Temperature,
			TopP:            w.Params.TopP,
			MaxTokens:       w.Params.MaxTokens,
			StopSequences:   w.Params.StopSequences,
			ReasoningEffort: w.Params.ReasoningEffort,
			Verbosity:       w.Params.Verbosity,
			Logprobs:        w.Params.Logprobs,
			TopLogprobs:     w.Params.TopLogprobs,
		}
		if w.Params.ResponseFormat != nil {
			req.Params.ResponseFormat = &ResponseFormat{
				Type:        w.Params.ResponseFormat.Type,
				Name:        w.Params.ResponseFormat.Name,
				Description: w.Params.ResponseFormat.Description,
				Schema:      w.Params.ResponseFormat.Schema,
				Strict:      w.Params.ResponseFormat.Strict,
			}
		}
	}
	req.ToolChangeGroups = w.ToolChangeGroups
	req.CompactionItems = w.CompactionItems
	for i, item := range req.CompactionItems {
		if item.EncryptedContent == "" {
			return nil, fmt.Errorf("ir: compaction_items[%d].encrypted_content is required", i)
		}
		if item.AfterMessage < -1 || item.AfterMessage >= len(req.Messages) {
			return nil, fmt.Errorf("ir: compaction_items[%d].after_message is out of range", i)
		}
	}
	if err := validateCompactionAndToolChangeGroups(req); err != nil {
		return nil, err
	}
	if err := ValidateCustomConversation(req); err != nil {
		return nil, err
	}
	return req, nil
}

// ---- response document -----------------------------------------------------

type wireResumption struct {
	Type  string  `json:"type"`
	Token *string `json:"token,omitempty"`
}

type wireResponse struct {
	SpecVersion  string            `json:"specVersion"`
	ID           string            `json:"id"`
	Model        string            `json:"model"`
	Content      []json.RawMessage `json:"content"`
	StopReason   StopReason        `json:"stop_reason"`
	StopSequence string            `json:"stop_sequence,omitempty"`
	Usage        wireUsage         `json:"usage"`
	Resumption   *wireResumption   `json:"resumption,omitempty"`
}

type wireUsage struct {
	InputTokens              int64                    `json:"input_tokens"`
	OutputTokens             int64                    `json:"output_tokens"`
	CacheReadInputTokens     *int64                   `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens *int64                   `json:"cache_creation_input_tokens,omitempty"`
	InputTokensDetails       *wireInputTokensDetails  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails      *wireOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

type wireInputTokensDetails struct {
	CachedTokens            *int64                       `json:"cached_tokens,omitempty"`
	CacheWriteTokens        *int64                       `json:"cache_write_tokens,omitempty"`
	CacheWriteTokensDetails *wireCacheWriteTokensDetails `json:"cache_write_tokens_details,omitempty"`
}

type wireCacheWriteTokensDetails struct {
	TTL30mTokens *int64 `json:"ttl_30m_tokens,omitempty"`
	TTL12hTokens *int64 `json:"ttl_12h_tokens,omitempty"`
}

type wireOutputTokensDetails struct {
	ReasoningTokens *int64 `json:"reasoning_tokens,omitempty"`
}

func makeWireUsage(u Usage) wireUsage {
	wu := wireUsage{
		InputTokens:              u.InputTokens,
		OutputTokens:             u.OutputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
	}
	if u.InputTokensDetails != nil {
		wu.InputTokensDetails = &wireInputTokensDetails{
			CachedTokens:     u.InputTokensDetails.CachedTokens,
			CacheWriteTokens: u.InputTokensDetails.CacheWriteTokens,
		}
		if cw := u.InputTokensDetails.CacheWriteTokensDetails; cw != nil {
			wu.InputTokensDetails.CacheWriteTokensDetails = &wireCacheWriteTokensDetails{
				TTL30mTokens: cw.TTL30mTokens,
				TTL12hTokens: cw.TTL12hTokens,
			}
		}
	}
	if u.OutputTokensDetails != nil {
		wu.OutputTokensDetails = &wireOutputTokensDetails{ReasoningTokens: u.OutputTokensDetails.ReasoningTokens}
	}
	return wu
}

func parseWireUsage(w wireUsage) Usage {
	u := Usage{
		InputTokens:              w.InputTokens,
		OutputTokens:             w.OutputTokens,
		CacheReadInputTokens:     w.CacheReadInputTokens,
		CacheCreationInputTokens: w.CacheCreationInputTokens,
	}
	if w.InputTokensDetails != nil {
		u.InputTokensDetails = &InputTokensDetails{
			CachedTokens:     w.InputTokensDetails.CachedTokens,
			CacheWriteTokens: w.InputTokensDetails.CacheWriteTokens,
		}
		if cw := w.InputTokensDetails.CacheWriteTokensDetails; cw != nil {
			u.InputTokensDetails.CacheWriteTokensDetails = &CacheWriteTokensDetails{
				TTL30mTokens: cw.TTL30mTokens,
				TTL12hTokens: cw.TTL12hTokens,
			}
		}
	}
	if w.OutputTokensDetails != nil {
		u.OutputTokensDetails = &OutputTokensDetails{ReasoningTokens: w.OutputTokensDetails.ReasoningTokens}
	}
	return u
}

// MarshalResponse renders a Response as a canonical IR document, stamping
// specVersion.
func MarshalResponse(resp *Response) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("ir: nil response")
	}
	if err := ValidateUsage(resp.Usage); err != nil {
		return nil, fmt.Errorf("usage: %w", err)
	}
	if err := ValidateResumption(resp.Resumption); err != nil {
		return nil, err
	}
	content, err := marshalBlocks(resp.Content)
	if err != nil {
		return nil, fmt.Errorf("content: %w", err)
	}
	var resumption *wireResumption
	if resp.Resumption != nil {
		resumption = &wireResumption{Type: resp.Resumption.Type, Token: resp.Resumption.Token}
	}
	return json.Marshal(wireResponse{
		SpecVersion:  SpecVersion,
		ID:           resp.ID,
		Model:        resp.Model,
		Content:      content,
		StopReason:   resp.StopReason,
		StopSequence: resp.StopSequence,
		Usage:        makeWireUsage(resp.Usage),
		Resumption:   resumption,
	})
}

// UnmarshalResponse parses a canonical IR response document, const-checking
// specVersion.
func UnmarshalResponse(data []byte) (*Response, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var w wireResponse
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	if err := checkSpecVersion(w.SpecVersion); err != nil {
		return nil, err
	}
	content, err := unmarshalBlocks(w.Content)
	if err != nil {
		return nil, fmt.Errorf("content: %w", err)
	}
	usage := parseWireUsage(w.Usage)
	if err := ValidateUsage(usage); err != nil {
		return nil, fmt.Errorf("usage: %w", err)
	}
	var resp Resumption
	if w.Resumption != nil {
		resp = Resumption{Type: w.Resumption.Type, Token: w.Resumption.Token}
		if err := ValidateResumption(&resp); err != nil {
			return nil, err
		}
	}
	var resumption *Resumption
	if w.Resumption != nil {
		resumption = &resp
	}
	return &Response{
		ID:           w.ID,
		Model:        w.Model,
		Content:      content,
		StopReason:   w.StopReason,
		StopSequence: w.StopSequence,
		Usage:        usage,
		Resumption:   resumption,
	}, nil
}

// ---- deltas and events -----------------------------------------------------

type wireTextDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type wireInputJSONDelta struct {
	Type        string          `json:"type"`
	PartialJSON json.RawMessage `json:"partial_json"`
}

type wireThinkingDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type wireSignatureDelta struct {
	Type      string `json:"type"`
	Signature string `json:"signature"`
}

// ValidateCitation validates citation source and value (since 2.5.0).
func ValidateCitation(source, val string) error {
	switch source {
	case CitationSourceAnthropic:
		return ValidateCitationValue(val)
	case CitationSourceOpenAI:
		if val == "" {
			return fmt.Errorf("ir: citation value cannot be empty")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(val), &obj); err != nil {
			return fmt.Errorf("ir: citation value must be a JSON object: %w", err)
		}
		rawType, ok := obj["type"]
		if !ok {
			return fmt.Errorf("ir: citation value requires type field")
		}
		var citeType string
		if err := json.Unmarshal(rawType, &citeType); err != nil || citeType == "" {
			return fmt.Errorf("ir: citation type must be a non-empty string")
		}
		return nil
	default:
		return fmt.Errorf("ir: unknown citation source %q", source)
	}
}

func ValidateCitationValue(val string) error {
	if val == "" {
		return fmt.Errorf("ir: citation value cannot be empty")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(val), &obj); err != nil {
		return fmt.Errorf("ir: citation value must be a JSON object: %w", err)
	}
	rawType, ok := obj["type"]
	if !ok {
		return fmt.Errorf("ir: citation value requires type field")
	}
	var citeType string
	if err := json.Unmarshal(rawType, &citeType); err != nil {
		return fmt.Errorf("ir: citation type must be a string: %w", err)
	}
	switch citeType {
	case "char_location":
		for k := range obj {
			if k != "type" && k != "cited_text" && k != "document_index" && k != "document_title" && k != "start_char_index" && k != "end_char_index" && k != "file_id" {
				return fmt.Errorf("ir: unknown property %q on char_location citation", k)
			}
		}
		if _, ok := obj["cited_text"]; !ok {
			return fmt.Errorf("ir: char_location citation requires cited_text")
		}
		if _, ok := obj["document_index"]; !ok {
			return fmt.Errorf("ir: char_location citation requires document_index")
		}
		if _, ok := obj["document_title"]; !ok {
			return fmt.Errorf("ir: char_location citation requires document_title")
		}
		if _, ok := obj["start_char_index"]; !ok {
			return fmt.Errorf("ir: char_location citation requires start_char_index")
		}
		if _, ok := obj["end_char_index"]; !ok {
			return fmt.Errorf("ir: char_location citation requires end_char_index")
		}
	case "page_location":
		for k := range obj {
			if k != "type" && k != "cited_text" && k != "document_index" && k != "document_title" && k != "start_page_number" && k != "end_page_number" && k != "file_id" {
				return fmt.Errorf("ir: unknown property %q on page_location citation", k)
			}
		}
		if _, ok := obj["cited_text"]; !ok {
			return fmt.Errorf("ir: page_location citation requires cited_text")
		}
		if _, ok := obj["document_index"]; !ok {
			return fmt.Errorf("ir: page_location citation requires document_index")
		}
		if _, ok := obj["document_title"]; !ok {
			return fmt.Errorf("ir: page_location citation requires document_title")
		}
		if _, ok := obj["start_page_number"]; !ok {
			return fmt.Errorf("ir: page_location citation requires start_page_number")
		}
		if _, ok := obj["end_page_number"]; !ok {
			return fmt.Errorf("ir: page_location citation requires end_page_number")
		}
	case "content_block_location":
		for k := range obj {
			if k != "type" && k != "cited_text" && k != "document_index" && k != "document_title" && k != "start_block_index" && k != "end_block_index" && k != "file_id" {
				return fmt.Errorf("ir: unknown property %q on content_block_location citation", k)
			}
		}
		if _, ok := obj["cited_text"]; !ok {
			return fmt.Errorf("ir: content_block_location citation requires cited_text")
		}
		if _, ok := obj["document_index"]; !ok {
			return fmt.Errorf("ir: content_block_location citation requires document_index")
		}
		if _, ok := obj["document_title"]; !ok {
			return fmt.Errorf("ir: content_block_location citation requires document_title")
		}
		if _, ok := obj["start_block_index"]; !ok {
			return fmt.Errorf("ir: content_block_location citation requires start_block_index")
		}
		if _, ok := obj["end_block_index"]; !ok {
			return fmt.Errorf("ir: content_block_location citation requires end_block_index")
		}
	case "web_search_result_location":
		for k := range obj {
			if k != "type" && k != "cited_text" && k != "encrypted_index" && k != "title" && k != "url" {
				return fmt.Errorf("ir: unknown property %q on web_search_result_location citation", k)
			}
		}
		if _, ok := obj["cited_text"]; !ok {
			return fmt.Errorf("ir: web_search_result_location citation requires cited_text")
		}
		if _, ok := obj["encrypted_index"]; !ok {
			return fmt.Errorf("ir: web_search_result_location citation requires encrypted_index")
		}
		if _, ok := obj["title"]; !ok {
			return fmt.Errorf("ir: web_search_result_location citation requires title")
		}
		if _, ok := obj["url"]; !ok {
			return fmt.Errorf("ir: web_search_result_location citation requires url")
		}
	case "search_result_location":
		for k := range obj {
			if k != "type" && k != "cited_text" && k != "search_result_index" && k != "source" && k != "title" && k != "start_block_index" && k != "end_block_index" {
				return fmt.Errorf("ir: unknown property %q on search_result_location citation", k)
			}
		}
		if _, ok := obj["cited_text"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires cited_text")
		}
		if _, ok := obj["search_result_index"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires search_result_index")
		}
		if _, ok := obj["source"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires source")
		}
		if _, ok := obj["title"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires title")
		}
		if _, ok := obj["start_block_index"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires start_block_index")
		}
		if _, ok := obj["end_block_index"]; !ok {
			return fmt.Errorf("ir: search_result_location citation requires end_block_index")
		}
	default:
		return fmt.Errorf("ir: unknown citation type %q", citeType)
	}
	return nil
}

// MarshalDelta renders one delta in its canonical type-discriminated form.
func MarshalDelta(d Delta) (json.RawMessage, error) {
	switch v := d.(type) {
	case CustomToolInputDelta:
		if err := validateOpaqueString(v.Text); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type string          `json:"type"`
			Text json.RawMessage `json:"text"`
		}{DeltaTypeCustomToolInput, v.Text})
	case TextDelta:
		return json.Marshal(wireTextDelta{Type: DeltaTypeTextDelta, Text: v.Text})
	case InputJSONDelta:
		return json.Marshal(wireInputJSONDelta{
			Type: DeltaTypeInputJSONDelta, PartialJSON: v.PartialJSON,
		})
	case ThinkingDelta:
		return json.Marshal(wireThinkingDelta{Type: DeltaTypeThinking, Text: v.Text})
	case SignatureDelta:
		if v.Signature == "" {
			return nil, fmt.Errorf("ir: signature is required in signature_delta")
		}
		return json.Marshal(wireSignatureDelta{Type: DeltaTypeSignature, Signature: v.Signature})
	case CitationDelta:
		if v.Citation.Source != CitationSourceAnthropic && v.Citation.Source != CitationSourceOpenAI {
			return nil, fmt.Errorf("ir: unknown citation source %q", v.Citation.Source)
		}
		if err := ValidateCitation(v.Citation.Source, v.Citation.Value); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Type     string           `json:"type"`
			Citation wireTextCitation `json:"citation"`
		}{DeltaTypeCitation, wireTextCitation{Source: v.Citation.Source, Value: v.Citation.Value}})
	default:
		return nil, fmt.Errorf("ir: unknown delta type %T", d)
	}
}

// UnmarshalDelta parses one type-discriminated delta.
func UnmarshalDelta(data []byte) (Delta, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case DeltaTypeCustomToolInput:
		var w CustomToolInputDelta
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if err := validateOpaqueString(w.Text); err != nil {
			return nil, err
		}
		return w, nil
	case DeltaTypeTextDelta:
		var w wireTextDelta
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return TextDelta{Text: w.Text}, nil
	case DeltaTypeInputJSONDelta:
		var w wireInputJSONDelta
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return InputJSONDelta{PartialJSON: w.PartialJSON}, nil
	case DeltaTypeThinking:
		var w wireThinkingDelta
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ThinkingDelta{Text: w.Text}, nil
	case DeltaTypeSignature:
		var w wireSignatureDelta
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.Signature == "" {
			return nil, fmt.Errorf("ir: signature is required in signature_delta")
		}
		return SignatureDelta{Signature: w.Signature}, nil
	case DeltaTypeCitation:
		var w struct {
			Citation wireTextCitation `json:"citation"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if w.Citation.Source != CitationSourceAnthropic && w.Citation.Source != CitationSourceOpenAI {
			return nil, fmt.Errorf("ir: unknown citation source %q", w.Citation.Source)
		}
		if err := ValidateCitation(w.Citation.Source, w.Citation.Value); err != nil {
			return nil, err
		}
		return CitationDelta{Citation: TextCitation{Source: w.Citation.Source, Value: w.Citation.Value}}, nil
	default:
		return nil, fmt.Errorf("ir: unknown delta type %q", head.Type)
	}
}

// MarshalEvent renders one event in its canonical type-discriminated form.
func MarshalEvent(e Event) (json.RawMessage, error) {
	switch v := e.(type) {
	case MessageStart:
		return json.Marshal(struct {
			Type  string `json:"type"`
			ID    string `json:"id"`
			Model string `json:"model"`
		}{Type: EventTypeMessageStart, ID: v.ID, Model: v.Model})
	case ContentBlockStart:
		block, err := MarshalBlock(v.Block)
		if err != nil {
			return nil, fmt.Errorf("block: %w", err)
		}
		return json.Marshal(struct {
			Type  string          `json:"type"`
			Index int             `json:"index"`
			Block json.RawMessage `json:"block"`
		}{Type: EventTypeContentBlockStart, Index: v.Index, Block: block})
	case ContentBlockDelta:
		delta, err := MarshalDelta(v.Delta)
		if err != nil {
			return nil, fmt.Errorf("delta: %w", err)
		}
		return json.Marshal(struct {
			Type  string          `json:"type"`
			Index int             `json:"index"`
			Delta json.RawMessage `json:"delta"`
		}{Type: EventTypeContentBlockDelta, Index: v.Index, Delta: delta})
	case ContentBlockStop:
		return json.Marshal(struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
		}{Type: EventTypeContentBlockStop, Index: v.Index})
	case MessageDelta:
		if err := ValidateUsage(v.Usage); err != nil {
			return nil, fmt.Errorf("usage: %w", err)
		}
		if err := ValidateResumption(v.Resumption); err != nil {
			return nil, err
		}
		var resumption *wireResumption
		if v.Resumption != nil {
			resumption = &wireResumption{Type: v.Resumption.Type, Token: v.Resumption.Token}
		}
		return json.Marshal(struct {
			Type         string          `json:"type"`
			StopReason   StopReason      `json:"stop_reason"`
			StopSequence string          `json:"stop_sequence,omitempty"`
			Usage        wireUsage       `json:"usage"`
			Resumption   *wireResumption `json:"resumption,omitempty"`
		}{Type: EventTypeMessageDelta, StopReason: v.StopReason, StopSequence: v.StopSequence,
			Usage: makeWireUsage(v.Usage), Resumption: resumption})
	case MessageDone:
		return json.Marshal(struct {
			Type string `json:"type"`
		}{Type: EventTypeMessageDone})
	default:
		return nil, fmt.Errorf("ir: unknown event type %T", e)
	}
}

// UnmarshalEvent parses one type-discriminated event.
func UnmarshalEvent(data []byte) (Event, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case EventTypeMessageStart:
		var w struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return MessageStart{ID: w.ID, Model: w.Model}, nil
	case EventTypeContentBlockStart:
		var w struct {
			Index int             `json:"index"`
			Block json.RawMessage `json:"block"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		block, err := UnmarshalBlock(w.Block)
		if err != nil {
			return nil, fmt.Errorf("block: %w", err)
		}
		return ContentBlockStart{Index: w.Index, Block: block}, nil
	case EventTypeContentBlockDelta:
		var w struct {
			Index int             `json:"index"`
			Delta json.RawMessage `json:"delta"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		delta, err := UnmarshalDelta(w.Delta)
		if err != nil {
			return nil, fmt.Errorf("delta: %w", err)
		}
		return ContentBlockDelta{Index: w.Index, Delta: delta}, nil
	case EventTypeContentBlockStop:
		var w struct {
			Index int `json:"index"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		return ContentBlockStop{Index: w.Index}, nil
	case EventTypeMessageDelta:
		var w struct {
			StopReason   StopReason      `json:"stop_reason"`
			StopSequence string          `json:"stop_sequence"`
			Usage        wireUsage       `json:"usage"`
			Resumption   *wireResumption `json:"resumption"`
		}
		if err := json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		usage := parseWireUsage(w.Usage)
		if err := ValidateUsage(usage); err != nil {
			return nil, fmt.Errorf("usage: %w", err)
		}
		var resumption *Resumption
		if w.Resumption != nil {
			r := Resumption{Type: w.Resumption.Type, Token: w.Resumption.Token}
			if err := ValidateResumption(&r); err != nil {
				return nil, err
			}
			resumption = &r
		}
		return MessageDelta{
			StopReason:   w.StopReason,
			StopSequence: w.StopSequence,
			Usage:        usage,
			Resumption:   resumption,
		}, nil
	case EventTypeMessageDone:
		return MessageDone{}, nil
	default:
		return nil, fmt.Errorf("ir: unknown event type %q", head.Type)
	}
}

// ---- event stream document ---------------------------------------------------

type wireEventStream struct {
	SpecVersion string            `json:"specVersion"`
	Events      []json.RawMessage `json:"events"`
}

// MarshalEventStream renders an EventStream as a canonical IR document,
// stamping specVersion.
func MarshalEventStream(es *EventStream) ([]byte, error) {
	events := make([]json.RawMessage, 0, len(es.Events))
	for i, e := range es.Events {
		raw, err := MarshalEvent(e)
		if err != nil {
			return nil, fmt.Errorf("events[%d]: %w", i, err)
		}
		events = append(events, raw)
	}
	return json.Marshal(wireEventStream{SpecVersion: SpecVersion, Events: events})
}

// UnmarshalEventStream parses a canonical IR event-stream document,
// const-checking specVersion.
func UnmarshalEventStream(data []byte) (*EventStream, error) {
	if err := RejectDuplicateObjectKeys(data); err != nil {
		return nil, err
	}
	var w wireEventStream
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	if err := checkSpecVersion(w.SpecVersion); err != nil {
		return nil, err
	}
	events := make([]Event, 0, len(w.Events))
	for i, raw := range w.Events {
		e, err := UnmarshalEvent(raw)
		if err != nil {
			return nil, fmt.Errorf("events[%d]: %w", i, err)
		}
		events = append(events, e)
	}
	return &EventStream{Events: events}, nil
}

func checkSpecVersion(v string) error {
	if v != "0.1.0" && v != "0.2.0" && v != "0.3.0" {
		return fmt.Errorf("ir: unsupported specVersion %q (want %q, %q or %q)", v, "0.1.0", "0.2.0", "0.3.0")
	}
	return nil
}

func marshalCompaction(b CompactionBlock, withNative bool) ([]byte, error) {
	m := make(map[string]any)
	if len(b.Extra) > 0 {
		m["extra"] = b.Extra
	}
	m["type"] = BlockTypeCompaction
	if b.Content != nil {
		if *b.Content == "" {
			return nil, fmt.Errorf("ir: compaction content cannot be empty string")
		}
		m["content"] = *b.Content
	} else if b.NullContent {
		m["content"] = nil
	}
	if b.HasEncryptedContent || b.EncryptedContent != "" {
		m["encrypted_content"] = b.EncryptedContent
	}
	if b.HasSignature || b.Signature != "" {
		m["signature"] = b.Signature
	}
	if b.ToolChanges != nil {
		m["tool_changes"] = b.ToolChanges
	}
	if withNative && len(b.Native) > 0 {
		m["native"] = b.Native
	}
	return json.Marshal(m)
}

func unmarshalCompaction(data []byte, withNative bool) (CompactionBlock, error) {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawFields); err != nil {
		return CompactionBlock{}, err
	}
	var b CompactionBlock
	if raw, ok := rawFields["content"]; ok {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "null" {
			b.NullContent = true
		} else {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return CompactionBlock{}, fmt.Errorf("ir: compaction content must be string or null")
			}
			if s == "" {
				return CompactionBlock{}, fmt.Errorf("ir: compaction content cannot be empty string")
			}
			b.Content = &s
		}
	}
	if raw, ok := rawFields["encrypted_content"]; ok {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return CompactionBlock{}, fmt.Errorf("ir: compaction encrypted_content must be string")
		}
		b.EncryptedContent = s
		b.HasEncryptedContent = true
	}
	if raw, ok := rawFields["signature"]; ok {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return CompactionBlock{}, fmt.Errorf("ir: compaction signature must be string")
		}
		b.Signature = s
		b.HasSignature = true
	}
	if raw, ok := rawFields["tool_changes"]; ok {
		var changes []ToolChange
		if err := json.Unmarshal(raw, &changes); err != nil {
			return CompactionBlock{}, fmt.Errorf("ir: compaction tool_changes: %w", err)
		}
		b.ToolChanges = changes
	}
	if withNative {
		if raw, ok := rawFields["native"]; ok {
			var nat []NativeAnnotation
			if err := json.Unmarshal(raw, &nat); err != nil {
				return CompactionBlock{}, fmt.Errorf("ir: compaction native: %w", err)
			}
			b.Native = nat
		}
	}
	if raw, ok := rawFields["extra"]; ok {
		if err := json.Unmarshal(raw, &b.Extra); err != nil {
			return CompactionBlock{}, fmt.Errorf("ir: compaction extra: %w", err)
		}
	}
	return b, nil
}

func validateCompactionAndToolChangeGroups(req *Request) error {
	for i, m := range req.Messages {
		for j, blk := range m.Content {
			if _, ok := blk.(CompactionBlock); ok {
				if i != 0 || j != 0 {
					return fmt.Errorf("ir: compaction block must be the first block of messages[0]")
				}
			}
		}
	}
	for i, g := range req.ToolChangeGroups {
		if g.MessageIndex < 0 || g.MessageIndex > len(req.Messages) {
			return fmt.Errorf("ir: tool_change_groups[%d].message_index out of range", i)
		}
		if g.ContentIndex < -1 {
			return fmt.Errorf("ir: tool_change_groups[%d].content_index out of range", i)
		}
		if g.ContentIndex >= 0 {
			if g.MessageIndex >= len(req.Messages) {
				return fmt.Errorf("ir: tool_change_groups[%d].message_index out of range for content_index >= 0", i)
			}
			if g.ContentIndex > len(req.Messages[g.MessageIndex].Content) {
				return fmt.Errorf("ir: tool_change_groups[%d].content_index out of range", i)
			}
		}
	}
	return nil
}

// ValidateToolChangePositions rejects request-only compaction and group positions
// that cannot refer to a boundary in the request's message sequence.
func ValidateToolChangePositions(req *Request) error {
	if req == nil {
		return fmt.Errorf("ir: nil request")
	}
	return validateCompactionAndToolChangeGroups(req)
}
