package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeRequest renders an IR request as a Gemini body (spec/18 §4).
func EncodeRequest(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	return encodeRequest(req, newOptions(opts...), nil)
}

// EncodeRequestStrictSchema is EncodeRequest with strict schema handling
// (spec/24 N-SC-2): every schema is carried verbatim, rewritten by a
// documented equivalence, or the request is refused. Each schema selects the
// host the plan chose for it (N-SC-9). A refusal returns no request and only
// its refusal losses; err is reserved for structural errors.
func EncodeRequestStrictSchema(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if req == nil {
		return nil, nil, fmt.Errorf("gemini: nil request")
	}
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetGemini, ir.StrictOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("gemini: %w", err)
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return encodeRequest(plan.Request, newOptions(opts...), &plan)
}

// encodeRequest renders req. plan, when set, is the strict-schema plan whose
// hosts select the schema member of each site.
func encodeRequest(req *ir.Request, o *options, plan *ir.StrictRequestPlan) (*Request, []ir.Loss, error) {
	if ir.HasRunningToolResults(req) {
		return nil, nil, fmt.Errorf("gemini: async tool result %q has no equivalent on the target face (spec/12 N-AN-24)", ir.ToolResultStatusRunning)
	}
	if err := ir.ValidateToolChangeAvailability(req); err != nil {
		return nil, nil, err
	}
	if err := ir.ValidateNativeRequest(req); err != nil {
		return nil, nil, err
	}
	out := &Request{}
	var losses []ir.Loss

	for i := range req.CompactionItems {
		losses = append(losses, loss(fmt.Sprintf("compaction_items[%d]", i), "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail))
	}
	for i, group := range req.ToolChangeGroups {
		if len(group.Parts) == 0 {
			losses = append(losses, loss(fmt.Sprintf("tool_change_groups[%d]", i), "tools", ir.LossUnsupportedSemantic, "empty positional tool group cannot be represented on the target face"))
		}
		for j, part := range group.Parts {
			field, detail := "op", "positional tool availability change cannot be represented on the target face"
			if part.Type == ir.ToolChangePartTypeText {
				field, detail = "type", "positional system text has no equivalent on the target face"
			}
			losses = append(losses, loss(fmt.Sprintf("tool_change_groups[%d].parts[%d]", i, j), field, ir.LossUnsupportedSemantic, detail))
		}
	}

	for i := range req.System {
		block := &req.System[i]
		part := Part{Text: stringPtr(block.Text)}
		out.SystemInstruction = appendContent(out.SystemInstruction, part)
		if block.Role == ir.SystemRoleDeveloper {
			losses = append(losses, loss(fmt.Sprintf("system[%d]", i), "role", ir.LossDegraded,
				"Gemini has no developer system tier"))
		}
		for _, ann := range block.Native {
			if ann.Source != ir.NativeSourceGoogle {
				losses = append(losses, unmappedField(fmt.Sprintf("system[%d].native.%s", i, ann.Kind), ann.Kind))
			}
		}
	}

	gate, err := o.signatures.RequestGate(req, ir.SignatureOriginGenerateContent, "gemini")
	if err != nil {
		return nil, nil, err
	}
	o.signatureGate = gate
	calls, err := indexCalls(o, req.Messages)
	if err != nil {
		return nil, nil, err
	}
	merged := mergeSameRole(req.Messages)
	for i := range merged {
		content, cl, err := encodeMessage(o, &merged[i].message, merged[i].refs, calls)
		if err != nil {
			return nil, nil, err
		}
		out.Contents = append(out.Contents, content)
		losses = append(losses, cl...)
	}

	tools, tl, err := encodeTools(req.Tools, plan)
	if err != nil {
		return nil, nil, err
	}
	out.Tools = tools
	losses = append(losses, tl...)

	if req.ToolChoice != nil {
		cfg, tl, err := encodeToolChoice(req)
		if err != nil {
			return nil, nil, err
		}
		out.ToolConfig = cfg
		losses = append(losses, tl...)
	}

	responseHost := ""
	if plan != nil {
		responseHost = plan.ResponseFormatHost()
	}
	gen, pl, err := encodeParams(req, responseHost)
	if err != nil {
		return nil, nil, err
	}
	if gen != nil {
		out.GenerationConfig = gen
	}
	losses = append(losses, pl...)

	for i := range req.Native {
		ann := &req.Native[i]
		if ann.Source == ir.NativeSourceAnthropic && ann.Kind == ir.NativeKindResumption {
			field, reason, detail := "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail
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
			losses = append(losses, loss(fmt.Sprintf("native[%d]", i), field, reason, detail))
			continue
		}
		if ann.Source != "google" {
			losses = append(losses, loss(fmt.Sprintf("native[%d]", i), "source",
				ir.LossUnsupportedSemantic,
				fmt.Sprintf("unsupported native option source %q", ann.Source)))
			continue
		}
		switch ann.Kind {
		case "safety_settings":
			out.SafetySettings = append(json.RawMessage(nil), bytes.TrimSpace([]byte(ann.Value))...)
		}
	}
	return out, losses, nil
}

// EncodeRequestJSON renders an IR request as JSON bytes.
func EncodeRequestJSON(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	wire, losses, err := EncodeRequest(req, opts...)
	if err != nil {
		return nil, nil, err
	}
	return requestJSON(wire, losses)
}

// EncodeRequestJSONStrictSchema is EncodeRequestJSON with strict schema
// handling (spec/24 N-SC-2). A refusal returns no bytes.
func EncodeRequestJSONStrictSchema(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	wire, losses, err := EncodeRequestStrictSchema(req, opts...)
	if err != nil || wire == nil {
		return nil, losses, err
	}
	return requestJSON(wire, losses)
}

func requestJSON(wire *Request, losses []ir.Loss) ([]byte, []ir.Loss, error) {
	raw, err := json.Marshal(wire)
	if err != nil {
		return nil, nil, err
	}
	raw, err = preserveRawFields(raw, requestRawFields(wire))
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

func stringPtr(s string) *string { return &s }

func appendContent(c *Content, parts ...Part) *Content {
	if c == nil {
		c = &Content{}
	}
	c.Parts = append(c.Parts, parts...)
	return c
}

func foreignNativeLosses(native []ir.NativeAnnotation, path string) []ir.Loss {
	var losses []ir.Loss
	for _, ann := range native {
		if ann.Source != ir.NativeSourceGoogle {
			losses = append(losses, unmappedField(path+".native."+ann.Kind, ann.Kind))
		}
	}
	return losses
}

type encodedCall struct {
	name    string
	native  bool
	message int
}

// indexCalls maps IR tool-use IDs to their names and native-ID status so a
// functionResponse can find its declared name.
func indexCalls(o *options, messages []ir.Message) (map[string]encodedCall, error) {
	out := map[string]encodedCall{}
	for mi := range messages {
		for _, block := range messages[mi].Content {
			call, ok := block.(ir.ToolUseBlock)
			if !ok {
				continue
			}
			if _, dup := out[call.ID]; dup {
				return nil, fmt.Errorf("gemini: duplicate tool-use id %q", call.ID)
			}
			out[call.ID] = encodedCall{name: call.Name, native: !o.isSyntheticID(call.ID), message: mi}
		}
	}
	return out, nil
}

// mergeSameRole merges adjacent same-role messages, except a user message that
// carries a tool result (spec/18 N-GM-20).
type mergedMessage struct {
	message ir.Message
	refs    []ir.SignatureRef
}

func mergeSameRole(messages []ir.Message) []mergedMessage {
	var out []mergedMessage
	for i, msg := range messages {
		refs := make([]ir.SignatureRef, len(msg.Content))
		for j := range msg.Content {
			refs[j] = ir.RequestSignatureRef(i, j)
		}
		if len(out) > 0 {
			last := &out[len(out)-1]
			if msg.Role == last.message.Role && (msg.Role != ir.RoleUser || !hasToolResult(last.message.Content)) {
				last.message.Content = append(last.message.Content, msg.Content...)
				last.refs = append(last.refs, refs...)
				continue
			}
		}
		content := append([]ir.Block(nil), msg.Content...)
		out = append(out, mergedMessage{message: ir.Message{Role: msg.Role, Content: content}, refs: refs})
	}
	return out
}

func hasToolResult(blocks []ir.Block) bool {
	for _, b := range blocks {
		if _, ok := b.(ir.ToolResultBlock); ok {
			return true
		}
	}
	return false
}

func encodeMessage(o *options, msg *ir.Message, refs []ir.SignatureRef, calls map[string]encodedCall) (Content, []ir.Loss, error) {
	role := "user"
	if msg.Role == ir.RoleAssistant {
		role = "model"
	}
	content := Content{Role: role}
	var losses []ir.Loss
	sawCall := false
	for j := range msg.Content {
		block := msg.Content[j]
		parts, bl, err := encodeBlock(o, block, refs[j], calls, &sawCall, msg.Role, len(msg.Content) == 1)
		if err != nil {
			return Content{}, nil, err
		}
		content.Parts = append(content.Parts, parts...)
		losses = append(losses, bl...)
	}
	if content.Parts == nil {
		content.Parts = []Part{}
	}
	return content, losses, nil
}

func encodeBlock(o *options, block ir.Block, ref ir.SignatureRef, calls map[string]encodedCall, sawCall *bool, role ir.Role, keepSoleEmptyText bool) ([]Part, []ir.Loss, error) {
	path := ref.BlockPath()
	if err := ir.ValidateBlockStandardFields(block, path); err != nil {
		return nil, nil, fmt.Errorf("gemini: %w", err)
	}
	var parts []Part
	var losses []ir.Loss
	signature, rejected := o.signatureGate.Resolve(ref, block, path)
	if rejected != nil {
		losses = append(losses, *rejected)
	}
	switch b := block.(type) {
	case ir.TextBlock:
		// Preserve an empty standalone text block; omit placeholders next to other blocks.
		if !keepSoleEmptyText && b.Text == "" && signature == "" && len(b.Citations) == 0 && len(b.Native) == 0 {
			return nil, losses, nil
		}
		if len(b.Citations) > 0 {
			losses = append(losses, loss(path+".citations", "citations",
				ir.LossUnsupportedSemantic, "Gemini has no text citations field"))
		}
		losses = append(losses, ir.PhaseOmissions(path+".phase", b.Phase)...)
		losses = append(losses, foreignNativeLosses(b.Native, path)...)
		parts = append(parts, Part{Text: stringPtr(b.Text), ThoughtSignature: optString(signature)})
	case ir.ThinkingBlock:
		thought := true
		losses = append(losses, foreignNativeLosses(b.Native, path)...)
		losses = append(losses, ir.ThinkingKindOmissions(path+".kind", b.Kind)...)
		parts = append(parts, Part{Text: stringPtr(b.Thinking), Thought: &thought,
			ThoughtSignature: optString(signature)})
	case ir.AudioBlock:
		if err := b.Source.Validate(); err != nil {
			return nil, nil, fmt.Errorf("gemini: %s: %w", path, err)
		}
		part, ok := encodeAudioPart(b.Source)
		if role == ir.RoleUser && ok {
			parts = append(parts, part)
			losses = append(losses, ir.AudioNativeOmissionLosses(b, path, "gemini")...)
		} else {
			losses = append(losses, unsupportedAudioInput(path))
		}
	case ir.ImageBlock:
		switch {
		case b.Data != "":
			parts = append(parts, Part{InlineData: &Blob{MimeType: b.MediaType, Data: b.Data}})
		case b.URL != "" && b.MediaType != "":
			parts = append(parts, Part{FileData: &FileData{MimeType: b.MediaType, FileURI: b.URL}})
		case b.URL != "":
			losses = append(losses, loss(path, "media_type", ir.LossUnsupportedSemantic,
				"Gemini image URLs require a media type"))
		default:
			return nil, nil, fmt.Errorf("gemini: %s image carries neither data nor url", path)
		}
		if len(parts) > 0 {
			losses = append(losses, foreignNativeLosses(b.Native, path)...)
		}
	case ir.DocumentBlock:
		if b.FileID != "" || (b.MediaType != "" && b.MediaType != "application/pdf") {
			return nil, nil, fmt.Errorf("gemini: %s document must be an inline or URL PDF", path)
		}
		if b.Data != "" {
			parts = append(parts, Part{InlineData: &Blob{MimeType: "application/pdf", Data: b.Data}})
		} else if b.URL != "" {
			parts = append(parts, Part{FileData: &FileData{MimeType: "application/pdf", FileURI: b.URL}})
		} else {
			return nil, nil, fmt.Errorf("gemini: %s document carries neither data nor url", path)
		}
		losses = append(losses, foreignNativeLosses(b.Native, path)...)
	case ir.ToolUseBlock:
		if b.ID == "" || b.Name == "" {
			return nil, nil, fmt.Errorf("gemini: %s functionCall requires non-empty id and name", path)
		}
		losses = append(losses, foreignNativeLosses(b.Native, path)...)
		if !*sawCall && b.Signature == "" {
			losses = append(losses, loss(path, "signature", ir.LossDegraded,
				"function call history carries no thought signature"))
		}
		*sawCall = true
		args, err := functionArgsFromIR(b.Input)
		if err != nil {
			return nil, nil, fmt.Errorf("gemini: %s.input: %w", path, err)
		}
		call := &FunctionCall{Name: b.Name, Args: args}
		if !o.isSyntheticID(b.ID) {
			call.ID = b.ID
		}
		parts = append(parts, Part{FunctionCall: call, ThoughtSignature: optString(signature)})
	case ir.ToolResultBlock:
		call, ok := calls[b.ToolUseID]
		if !ok {
			return nil, nil, fmt.Errorf("gemini: %s tool result id %q has no matching call", path, b.ToolUseID)
		}
		response, resultParts, _, resultLosses, err := encodeFunctionResponse(b, call, path)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, foreignNativeLosses(b.Native, path)...)
		losses = append(losses, resultLosses...)
		fr := &FunctionResponse{Name: call.name, Response: response, Parts: resultParts}
		if call.native {
			fr.ID = b.ToolUseID
		}
		parts = append(parts, Part{FunctionResponse: fr})
	case ir.RefusalBlock:
		losses = append(losses, loss(path, "type", ir.LossDegraded,
			"refusal content is rendered as text"))
		losses = append(losses, ir.PhaseOmissions(path+".phase", b.Phase)...)
		parts = append(parts, Part{Text: stringPtr(b.Refusal)})
	case ir.CustomToolUseBlock, ir.CustomToolResultBlock:
		losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic,
			"Gemini has no custom tool representation"))
	case ir.CompactionBlock:
		losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic,
			"Anthropic compaction block cannot be represented on the target face"))
	case ir.CompactionItemBlock:
		losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic, ir.CompactionItemLossDetail))
	case ir.RedactedThinkingBlock, ir.EncryptedContentBlock, ir.WebSearchCallBlock,
		ir.ToolReferenceBlock, ir.ServerToolUseBlock,
		ir.WebSearchToolResultBlock,
		ir.ApplyPatchToolUseBlock, ir.ApplyPatchToolResultBlock:
		losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic,
			"Gemini has no equivalent for this block"))
	default:
		return nil, nil, fmt.Errorf("gemini: unsupported IR block %T", block)
	}
	return parts, losses, nil
}

func encodeAudioPart(source ir.AudioSource) (Part, bool) {
	if source.Type == "inline" {
		return Part{InlineData: &Blob{MimeType: source.MediaType, Data: source.Data}}, true
	}
	if source.Type == "reference" && source.Provider == "google" && source.ReferenceType == "file_uri" {
		return Part{FileData: &FileData{MimeType: source.MediaType, FileURI: source.Value}}, true
	}
	return Part{}, false
}

func unsupportedAudioInput(path string) ir.Loss {
	return audioLoss(path)
}

// functionArgsFromIR unwraps the IR JSON string token without reserializing its contents.
func functionArgsFromIR(token json.RawMessage) (json.RawMessage, error) {
	var args string
	if err := json.Unmarshal(token, &args); err != nil {
		return nil, fmt.Errorf("tool input must be a JSON string token: %w", err)
	}
	raw := json.RawMessage(args)
	if !json.Valid(raw) || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
		return nil, fmt.Errorf("functionCall args must be a JSON object")
	}
	return raw, nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// encodeFunctionResponse writes the original response verbatim when the block
// still carries the decoded function_response annotation and the text is only
// the projected payload; otherwise it uses output/error (spec/18 N-GM-9).
func encodeFunctionResponse(b ir.ToolResultBlock, call encodedCall, path string) (json.RawMessage, []Part, string, []ir.Loss, error) {
	var raw string
	for _, ann := range b.Native {
		if ann.Source == "google" && ann.Kind == "function_response" {
			raw = ann.Value
			break
		}
	}
	if raw != "" && len(b.Content) == 1 {
		if text, ok := b.Content[0].(ir.TextBlock); ok && text.Signature == "" {
			if projected, isErr, err := decodeFunctionResponseText([]byte(raw)); err == nil &&
				projected == text.Text && isErr == b.IsError {
				losses := foreignNativeLosses(text.Native, path+".content[0]")
				losses = append(losses, ir.PhaseOmissions(path+".content[0].phase", text.Phase)...)
				return json.RawMessage(raw), nil, projected, losses, nil
			}
		}
	}
	parts := make([]Part, 0, len(b.Content))
	var losses []ir.Loss
	allText := true
	var text bytes.Buffer
	for i, inner := range b.Content {
		innerPath := fmt.Sprintf("%s.content[%d]", path, i)
		switch v := inner.(type) {
		case ir.TextBlock:
			text.WriteString(v.Text)
			parts = append(parts, Part{Text: stringPtr(v.Text)})
			losses = append(losses, foreignNativeLosses(v.Native, innerPath)...)
			losses = append(losses, ir.PhaseOmissions(innerPath+".phase", v.Phase)...)
		case ir.AudioBlock:
			allText = false
			if err := v.Source.Validate(); err != nil {
				return nil, nil, "", nil, fmt.Errorf("gemini: %s: %w", innerPath, err)
			}
			if part, ok := encodeAudioPart(v.Source); ok {
				parts = append(parts, part)
				losses = append(losses, ir.AudioNativeOmissionLosses(v, innerPath, "gemini")...)
			} else {
				losses = append(losses, unsupportedAudioInput(innerPath))
			}
		case ir.ImageBlock:
			allText = false
			switch {
			case v.Data != "":
				parts = append(parts, Part{InlineData: &Blob{MimeType: v.MediaType, Data: v.Data}})
				losses = append(losses, foreignNativeLosses(v.Native, innerPath)...)
			case v.URL != "" && v.MediaType != "":
				parts = append(parts, Part{FileData: &FileData{MimeType: v.MediaType, FileURI: v.URL}})
				losses = append(losses, foreignNativeLosses(v.Native, innerPath)...)
			case v.URL != "":
				losses = append(losses, loss(innerPath, "media_type", ir.LossUnsupportedSemantic,
					"Gemini image URLs require a media type"))
			default:
				return nil, nil, "", nil, fmt.Errorf("gemini: %s image carries neither data nor url", innerPath)
			}
		case ir.DocumentBlock:
			allText = false
			switch {
			case v.FileID != "" || (v.MediaType != "" && v.MediaType != "application/pdf"):
				return nil, nil, "", nil, fmt.Errorf("gemini: %s document must be an inline or URL PDF", innerPath)
			case v.Data != "":
				parts = append(parts, Part{InlineData: &Blob{MimeType: "application/pdf", Data: v.Data}})
			case v.URL != "":
				parts = append(parts, Part{FileData: &FileData{MimeType: "application/pdf", FileURI: v.URL}})
			default:
				return nil, nil, "", nil, fmt.Errorf("gemini: %s document carries neither data nor url", innerPath)
			}
			losses = append(losses, foreignNativeLosses(v.Native, innerPath)...)
		default:
			return nil, nil, "", nil, fmt.Errorf("gemini: %s non-text tool result content is not implemented", innerPath)
		}
	}
	key := "output"
	if b.IsError {
		key = "error"
	}
	if len(parts) <= 1 && allText {
		payload, err := json.Marshal(map[string]string{key: text.String()})
		if err != nil {
			return nil, nil, "", nil, err
		}
		return payload, nil, text.String(), losses, nil
	}
	// Multiple blocks or any non-text block travel in functionResponse.parts[];
	// the required response object carries an empty projection.
	payload, err := json.Marshal(map[string]string{key: ""})
	if err != nil {
		return nil, nil, "", nil, err
	}
	return payload, parts, text.String(), losses, nil
}

func encodeTools(tools []ir.Tool, plan *ir.StrictRequestPlan) ([]Tool, []ir.Loss, error) {
	var out []Tool
	var losses []ir.Loss
	var pendingNative *Tool
	flush := func() {
		if pendingNative != nil {
			out = append(out, *pendingNative)
			pendingNative = nil
		}
	}
	for i := range tools {
		tool := &tools[i]
		path := fmt.Sprintf("tools[%d]", i)
		switch tool.Type {
		case "", ir.ToolTypeFunction:
			flush()
			host := ""
			if plan != nil {
				host = plan.ToolHost(i)
			}
			decl, dl, err := encodeFunctionDeclaration(tool, i, host)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, Tool{FunctionDeclarations: []FunctionDeclaration{decl}})
			losses = append(losses, dl...)
		case ir.ToolTypeNative:
			if tool.Source != "google" {
				flush()
				losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic,
					fmt.Sprintf("native tool %q from %q cannot be represented by the target protocol", tool.Name, tool.Source)))
				continue
			}
			if err := ir.ValidateNativeTool(*tool); err != nil {
				return nil, nil, fmt.Errorf("gemini: %s: %w", path, err)
			}
			definition := json.RawMessage(tool.Definition)
			var members map[string]json.RawMessage
			if err := json.Unmarshal(definition, &members); err != nil || len(members) != 1 {
				return nil, nil, fmt.Errorf("gemini: %s google definition is not a one-member object", path)
			}
			for key, value := range members {
				if pendingNative != nil {
					if _, exists := pendingNative.Extra[key]; exists {
						// A JSON object cannot represent two occurrences without loss.
						flush()
					}
				}
				if pendingNative == nil {
					pendingNative = &Tool{Extra: map[string]json.RawMessage{}}
				}
				pendingNative.Extra[key] = value
				pendingNative.memberOrder = append(pendingNative.memberOrder, key)
			}
		case ir.ToolTypeCustom:
			flush()
			losses = append(losses, loss(path, "type", ir.LossUnsupportedSemantic,
				"Gemini has no custom tool representation"))
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported tool type %q", tool.Type)
		}
	}
	flush()
	return out, losses, nil
}

// MarshalJSON writes functionDeclarations first, then native members in the
// captured source order; keys of caller-built maps have deterministic order.
func (t Tool) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	writeMember := func(key string, value json.RawMessage) error {
		name, err := json.Marshal(key)
		if err != nil {
			return err
		}
		if !json.Valid(value) {
			return fmt.Errorf("gemini: tool member %q is not valid JSON", key)
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
		return nil
	}
	if len(t.FunctionDeclarations) > 0 {
		raw, err := json.Marshal(t.FunctionDeclarations)
		if err != nil {
			return nil, err
		}
		if err := writeMember("functionDeclarations", raw); err != nil {
			return nil, err
		}
	}
	seen := make(map[string]bool, len(t.memberOrder))
	for _, key := range t.memberOrder {
		if value, ok := t.Extra[key]; ok && !seen[key] {
			if err := writeMember(key, value); err != nil {
				return nil, err
			}
			seen[key] = true
		}
	}
	var remaining []string
	for key := range t.Extra {
		if !seen[key] {
			remaining = append(remaining, key)
		}
	}
	sort.Strings(remaining)
	for _, key := range remaining {
		if err := writeMember(key, t.Extra[key]); err != nil {
			return nil, err
		}
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// encodeFunctionDeclaration renders one function tool. host, when set, is the
// dialect a strict-schema plan chose for the tool's schema; it decides
// whether the schema goes to parameters or parametersJsonSchema (spec/24
// N-SC-9). Empty keeps the default member rule of spec/18 N-GM-22.
func encodeFunctionDeclaration(tool *ir.Tool, index int, host string) (FunctionDeclaration, []ir.Loss, error) {
	path := fmt.Sprintf("tools[%d]", index)
	decl := FunctionDeclaration{Name: tool.Name}
	if tool.Description != "" {
		desc := tool.Description
		decl.Description = &desc
	}
	if len(tool.InputSchema) > 0 {
		schema := append(json.RawMessage(nil), bytes.TrimSpace(tool.InputSchema)...)
		sourceField := "parameters"
		for _, ann := range tool.Native {
			if ann.Source == "google" && ann.Kind == "function_parameters" {
				var field string
				if err := json.Unmarshal([]byte(ann.Value), &field); err == nil && field != "" {
					sourceField = field
				}
			}
		}
		if sourceField == "parametersJsonSchema" {
			decl.ParametersJSONSchema = schema
		} else {
			decl.Parameters = schema
		}
		if host != "" {
			decl.Parameters, decl.ParametersJSONSchema = nil, nil
			if host == ir.SchemaDialectGeminiSchema {
				decl.Parameters = schema
			} else {
				decl.ParametersJSONSchema = schema
			}
		}
	}
	var losses []ir.Loss
	if tool.Strict != nil {
		losses = append(losses, loss(path+".strict", "strict", ir.LossUnmappedField,
			"Gemini has no strict field"))
	}
	var hasResponseSchema, hasResponseJSONSchema bool
	for _, ann := range tool.Native {
		if ann.Source != "google" {
			losses = append(losses, unmappedField(path+".native."+ann.Kind, ann.Kind))
			continue
		}
		switch ann.Kind {
		case "function_parameters":
		case "response_schema":
			hasResponseSchema = true
			decl.Response = append(json.RawMessage(nil), bytes.TrimSpace([]byte(ann.Value))...)
		case "response_json_schema":
			hasResponseJSONSchema = true
			decl.ResponseJSONSchema = append(json.RawMessage(nil), bytes.TrimSpace([]byte(ann.Value))...)
		default:
			losses = append(losses, unmappedField(path+".native."+ann.Kind, ann.Kind))
		}
	}
	if hasResponseSchema && hasResponseJSONSchema {
		return decl, losses, fmt.Errorf("gemini: %s has both response_schema and response_json_schema annotations", path)
	}
	return decl, losses, nil
}

func encodeToolChoice(req *ir.Request) (*ToolConfig, []ir.Loss, error) {
	choice := req.ToolChoice
	var losses []ir.Loss
	if choice.DisableParallel != nil {
		losses = append(losses, loss("tool_choice.disable_parallel", "disable_parallel",
			ir.LossUnmappedField, "Gemini has no parallel tool switch"))
	}
	if choice.Mode == ir.ToolChoiceTool && toolChoiceDropped(req) {
		losses = append(losses, loss("tool_choice", "tool_choice",
			ir.LossUnsupportedSemantic, "Gemini tool choice names a dropped tool"))
		return nil, losses, nil
	}
	mode := ""
	switch choice.Mode {
	case ir.ToolChoiceAuto:
		mode = "AUTO"
	case ir.ToolChoiceNone:
		mode = "NONE"
	case ir.ToolChoiceAny:
		mode = "ANY"
	case ir.ToolChoiceTool:
		mode = "ANY"
	default:
		return nil, nil, fmt.Errorf("gemini: unsupported tool choice mode %q", choice.Mode)
	}
	fc := &FunctionCallingConfig{Mode: mode}
	if choice.Mode == ir.ToolChoiceTool {
		fc.AllowedFunctionNames = []string{choice.Name}
	}
	return &ToolConfig{FunctionCallingConfig: fc}, losses, nil
}

// toolChoiceDropped reports whether a named tool choice references a tool the
// Gemini face does not emit (N-GM-24): a custom tool, a native tool from
// another source, or a name absent from the request.
func toolChoiceDropped(req *ir.Request) bool {
	choice := req.ToolChoice
	kind := choice.ToolType
	if kind == "" {
		kind = ir.ToolTypeFunction
	}
	switch kind {
	case ir.ToolTypeFunction:
		for i := range req.Tools {
			tool := &req.Tools[i]
			if tool.Name == choice.Name && (tool.Type == "" || tool.Type == ir.ToolTypeFunction) {
				return false
			}
		}
	case ir.ToolTypeNative:
		for i := range req.Tools {
			tool := &req.Tools[i]
			if tool.Name == choice.Name && tool.Type == ir.ToolTypeNative && tool.Source == "google" {
				return false
			}
		}
	}
	return true
}

// responseSchemaDialect returns the request-level response schema dialect
// annotation ("response_schema" or "response_json_schema"), or "" when absent.
// Both annotations together are a structural error (N-GM-29).
func responseSchemaDialect(req *ir.Request) (string, error) {
	var dialect string
	for i := range req.Native {
		ann := &req.Native[i]
		if ann.Source != "google" || (ann.Kind != "response_schema" && ann.Kind != "response_json_schema") {
			continue
		}
		if dialect != "" {
			return "", fmt.Errorf("gemini: responseSchema and responseJsonSchema are mutually exclusive")
		}
		dialect = ann.Kind
	}
	return dialect, nil
}

// encodeParams renders the sampling parameters. responseHost, when set, is
// the dialect a strict-schema plan chose for the response format schema
// (spec/24 N-SC-9); empty keeps the member rule of spec/18 N-GM-29.
func encodeParams(req *ir.Request, responseHost string) (*GenerationConfig, []ir.Loss, error) {
	p := &req.Params
	var losses []ir.Loss
	if len(p.StopSequences) > 5 {
		return nil, nil, fmt.Errorf("gemini: at most five stop sequences are supported")
	}
	dialect, err := responseSchemaDialect(req)
	if err != nil {
		return nil, nil, err
	}
	gen := &GenerationConfig{
		Temperature:      p.Temperature,
		TopP:             p.TopP,
		MaxOutputTokens:  p.MaxTokens,
		StopSequences:    append([]string(nil), p.StopSequences...),
		ResponseLogprobs: p.Logprobs,
	}
	if p.TopLogprobs != nil {
		value := int64(*p.TopLogprobs)
		gen.Logprobs = &value
	}
	if p.Verbosity != "" {
		losses = append(losses, loss("params.verbosity", "verbosity", ir.LossUnmappedField,
			"Gemini has no verbosity field"))
	}
	if len(req.Metadata) > 0 {
		losses = append(losses, loss("metadata", "metadata", ir.LossUnmappedField,
			"Gemini has no metadata field"))
	}
	// A reasoning effort that a thinking budget projected is restored as that
	// budget below, not as a thinkingLevel (N-NAT-3 §3.1).
	effortFromBudget := false
	for i := range req.Native {
		ann := &req.Native[i]
		if ann.Source == "google" && ann.Kind == "thinking_budget" &&
			ann.Projection != nil && ann.Projection.Origin == "budget" &&
			ann.Projection.Effort == p.ReasoningEffort {
			effortFromBudget = true
			break
		}
	}
	if !effortFromBudget {
		switch p.ReasoningEffort {
		case "":
		case "minimal":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "MINIMAL"}
		case "low":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "LOW"}
		case "medium":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "MEDIUM"}
		case "high":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "HIGH"}
		case "xhigh":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "XHIGH"}
		case "max":
			gen.ThinkingConfig = &ThinkingConfig{ThinkingLevel: "XHIGH"}
			losses = append(losses, loss("params.reasoning_effort", "reasoning_effort",
				ir.LossDegraded, "IR max reasoning effort degrades to XHIGH"))
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported reasoning effort %q", p.ReasoningEffort)
		}
	}
	if p.ResponseFormat != nil {
		switch p.ResponseFormat.Type {
		case "text":
			gen.ResponseMimeType = "text/plain"
		case "json_object":
			gen.ResponseMimeType = "application/json"
		case "json_schema":
			gen.ResponseMimeType = "application/json"
			if len(p.ResponseFormat.Schema) == 0 {
				return nil, nil, fmt.Errorf("gemini: json_schema requires a schema")
			}
			schema := append(json.RawMessage(nil), bytes.TrimSpace(p.ResponseFormat.Schema)...)
			switch {
			case responseHost == ir.SchemaDialectGeminiSchema:
				gen.ResponseSchema = schema
			case responseHost != "":
				gen.ResponseJSONSchema = schema
			case dialect == "response_schema":
				gen.ResponseSchema = schema
			default:
				gen.ResponseJSONSchema = schema
			}
			if p.ResponseFormat.Name != "" {
				losses = append(losses, loss("params.response_format.name", "name",
					ir.LossUnmappedField, "Gemini has no response format name field"))
			}
			if p.ResponseFormat.Description != "" {
				losses = append(losses, loss("params.response_format.description", "description",
					ir.LossUnmappedField, "Gemini has no response format description field"))
			}
			if p.ResponseFormat.Strict != nil {
				losses = append(losses, loss("params.response_format.strict", "strict",
					ir.LossUnmappedField, "Gemini has no strict field"))
			}
		default:
			return nil, nil, fmt.Errorf("gemini: unsupported response format %q", p.ResponseFormat.Type)
		}
	}
	for i := range req.Native {
		ann := &req.Native[i]
		if ann.Source != "google" {
			continue
		}
		switch ann.Kind {
		case "top_k":
			value, err := strconv.ParseInt(ann.Value, 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("gemini: invalid top_k %q", ann.Value)
			}
			gen.TopK = &value
		case "thinking_include_thoughts":
			value, err := strconv.ParseBool(ann.Value)
			if err != nil {
				return nil, nil, fmt.Errorf("gemini: invalid thinking_include_thoughts %q", ann.Value)
			}
			if gen.ThinkingConfig == nil {
				gen.ThinkingConfig = &ThinkingConfig{}
			}
			gen.ThinkingConfig.IncludeThoughts = &value
		case "thinking_budget":
			value, err := strconv.ParseInt(ann.Value, 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("gemini: invalid thinking_budget %q", ann.Value)
			}
			if gen.ThinkingConfig != nil && gen.ThinkingConfig.ThinkingLevel != "" {
				losses = append(losses, loss("params.reasoning_effort", "thinking_budget",
					ir.LossUnmappedField, "thinking budget has no field when a thinking level is set"))
				continue
			}
			if gen.ThinkingConfig == nil {
				gen.ThinkingConfig = &ThinkingConfig{}
			}
			gen.ThinkingConfig.ThinkingBudget = &value
		case "response_schema", "response_json_schema":
			// The dialect selected the member when the schema was written above.
		case "text_enum_mime":
			// The MIME only restores a json_schema projection; without it the
			// annotation is an orphan and must not synthesize a MIME.
			if p.ResponseFormat == nil || p.ResponseFormat.Type != "json_schema" {
				continue
			}
			var mime string
			if err := json.Unmarshal([]byte(ann.Value), &mime); err != nil {
				return nil, nil, fmt.Errorf("gemini: invalid text_enum_mime %q", ann.Value)
			}
			gen.ResponseMimeType = mime
		case "safety_settings", "thinking_level", "response_mime_type":
			// projected elsewhere
		default:
			losses = append(losses, unmappedField("native."+ann.Kind, ann.Kind))
		}
	}
	// An all-empty generationConfig is omitted from the wire entirely.
	if generationConfigEmpty(gen) {
		return nil, losses, nil
	}
	return gen, losses, nil
}

// generationConfigEmpty reports whether gen carries no member at all.
func generationConfigEmpty(gen *GenerationConfig) bool {
	if gen == nil {
		return true
	}
	return gen.Temperature == nil && gen.TopP == nil && gen.TopK == nil &&
		gen.MaxOutputTokens == nil && len(gen.StopSequences) == 0 &&
		gen.CandidateCount == nil && gen.Seed == nil &&
		gen.PresencePenalty == nil && gen.FrequencyPenalty == nil &&
		gen.ResponseMimeType == "" && len(gen.ResponseSchema) == 0 &&
		len(gen.ResponseJSONSchema) == 0 && gen.ResponseLogprobs == nil &&
		gen.Logprobs == nil && gen.ThinkingConfig == nil
}

// EncodeResponse renders an IR response as one Gemini candidate (spec/18 §6).
func EncodeResponse(resp *ir.Response, opts ...Option) (*Response, []ir.Loss, error) {
	o := newOptions(opts...)
	out := &Response{ResponseID: resp.ID, ModelVersion: o.models.Map(resp.Model)}
	candidate := Candidate{Index: 0, Content: &Content{Role: "model"}}
	var losses []ir.Loss
	sawCall := false
	for i := range resp.Content {
		block := resp.Content[i]
		parts, bl, err := encodeBlock(o, block, ir.ResponseSignatureRef(i), nil, &sawCall, ir.RoleAssistant, len(resp.Content) == 1)
		if err != nil {
			return nil, nil, err
		}
		candidate.Content.Parts = append(candidate.Content.Parts, parts...)
		losses = append(losses, bl...)
	}
	if candidate.Content.Parts == nil {
		candidate.Content.Parts = []Part{}
	}
	reason, rl, err := encodeFinishReason(resp.StopReason, resp.StopSequence)
	if err != nil {
		return nil, nil, err
	}
	candidate.FinishReason = reason
	losses = append(losses, rl...)
	usage, ul, err := encodeUsage(resp.Usage)
	if err != nil {
		return nil, nil, err
	}
	out.UsageMetadata = usage
	out.Candidates = []Candidate{candidate}
	losses = append(losses, ul...)
	if resp.Resumption != nil {
		losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
	}
	return out, losses, nil
}

// EncodeResponseJSON renders an IR response as JSON bytes.
func EncodeResponseJSON(resp *ir.Response, opts ...Option) ([]byte, []ir.Loss, error) {
	wire, losses, err := EncodeResponse(resp, opts...)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return nil, nil, err
	}
	raw, err = preserveRawFields(raw, responseRawFields(wire))
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

// EncodeStreamChunkJSON marshals one streaming chunk and restores opaque
// function-call argument tokens that encoding/json would compact (INV-1).
// encoding/json compacts the output of a Marshaler, so the preservation has
// to be applied after marshaling; callers must use this helper instead of
// json.Marshal for chunks that carry function calls.
func EncodeStreamChunkJSON(chunk *Response) ([]byte, error) {
	raw, err := json.Marshal(chunk)
	if err != nil {
		return nil, err
	}
	return preserveRawFields(raw, responseRawFields(chunk))
}

func encodeFinishReason(stop ir.StopReason, sequence string) (string, []ir.Loss, error) {
	switch stop {
	case ir.StopEndTurn, ir.StopToolUse:
		return "STOP", nil, nil
	case ir.StopMaxTokens:
		return "MAX_TOKENS", nil, nil
	case ir.StopRefusal:
		return "SAFETY", nil, nil
	case ir.StopSequence:
		return "STOP", []ir.Loss{loss("stop_reason", "stop_reason", ir.LossUnmappedValue,
			"Gemini has no stop sequence name")}, nil
	}
	return "", nil, fmt.Errorf("gemini: IR stop reason %q has no Gemini equivalent", stop)
}

func encodeUsage(u ir.Usage) (*UsageMetadata, []ir.Loss, error) {
	if err := ir.ValidateUsage(u); err != nil {
		return nil, nil, fmt.Errorf("gemini: %w", err)
	}
	var reasoning int64
	if u.OutputTokensDetails != nil && u.OutputTokensDetails.ReasoningTokens != nil {
		reasoning = *u.OutputTokensDetails.ReasoningTokens
	}
	candidates := u.OutputTokens - reasoning
	if candidates < 0 {
		return nil, nil, fmt.Errorf("gemini: reasoning tokens exceed output tokens")
	}
	prompt := u.InputTokens
	candidatesPtr := candidates
	thoughts := reasoning
	usage := &UsageMetadata{PromptTokenCount: &prompt, CandidatesTokenCount: &candidatesPtr}
	if reasoning != 0 {
		usage.ThoughtsTokenCount = &thoughts
	}
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens != nil {
		cached := *u.InputTokensDetails.CachedTokens
		usage.CachedContentTokenCount = &cached
	}
	if u.InputTokens > math.MaxInt64-u.OutputTokens {
		return nil, nil, fmt.Errorf("gemini: usage total exceeds int64")
	}
	total := u.InputTokens + u.OutputTokens
	usage.TotalTokenCount = &total
	return usage, ir.CacheWriteUsageOmissions(u), nil
}
