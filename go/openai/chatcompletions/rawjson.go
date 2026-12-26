package chatcompletions

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type rawJSONField struct {
	name      string
	keyOffset int
	value     *rawJSONNode
}

type rawJSONNode struct {
	kind   byte
	start  int
	end    int
	text   string
	fields []rawJSONField
	items  []*rawJSONNode
}

type rawJSONSchema struct {
	fields map[string]*rawJSONSchema
	items  *rawJSONSchema
	// standard names the members that are standard for this position but that
	// the IR does not model; they report unmapped-standard-field (spec/02
	// s4.1).
	standard        map[string]bool
	variant         func(*rawJSONNode) *rawJSONSchema
	variants        sync.Map
	variantKey      func(*rawJSONNode) rawJSONVariantKey
	variantConstant bool
	variantCount    int
	variantCache    atomic.Pointer[rawJSONVariantEntry]
}

type rawJSONVariantEntry struct {
	key    rawJSONVariantKey
	schema *rawJSONSchema
}

// markStandardResponseMembers marks names as standard unmapped response
// members on the schema of the position that carries them.
func markStandardResponseMembers(schema *rawJSONSchema, names ...string) *rawJSONSchema {
	if schema.standard == nil {
		schema.standard = make(map[string]bool, len(names))
	}
	for _, name := range names {
		schema.standard[name] = true
	}
	return schema
}

type rawJSONLoss struct {
	loss   ir.Loss
	offset int
}

// rawJSONKey names an object member by its parent path and key, so a literal
// root key containing dots cannot collide with a nested structural path.
type rawJSONKey struct {
	parent, key string
}

type rawJSONLocations struct {
	keys   map[rawJSONKey]int
	values map[rawJSONKey]int
}

var rawMessageType = reflect.TypeOf(json.RawMessage{})

type rawJSONVariantKey struct {
	kind        byte
	typeName    string
	typePresent bool
	extra       uint8
}

func defaultRawJSONVariantKey(node *rawJSONNode) rawJSONVariantKey {
	typeName, present := rawJSONStringField(node, "type")
	return rawJSONVariantKey{kind: node.kind, typeName: typeName, typePresent: present}
}

var (
	rawSchemaCache   sync.Map
	rawSchemaBuildMu sync.Mutex
)

// 各个 variant 闭包共享构造时的 seen 表。固定分支也要在同一把锁内首次构造。
func (s *rawJSONSchema) selectVariant(node *rawJSONNode) *rawJSONSchema {
	if s.variant == nil {
		return s
	}
	var key rawJSONVariantKey
	if node != nil && !s.variantConstant {
		if s.variantKey != nil {
			key = s.variantKey(node)
		} else {
			key = defaultRawJSONVariantKey(node)
		}
	}
	if entry := s.variantCache.Load(); entry != nil && entry.key == key {
		return entry.schema
	}
	if cached, ok := s.variants.Load(key); ok {
		entry := cached.(*rawJSONVariantEntry)
		s.variantCache.Store(entry)
		return entry.schema
	}
	rawSchemaBuildMu.Lock()
	defer rawSchemaBuildMu.Unlock()
	if cached, ok := s.variants.Load(key); ok {
		return cached.(*rawJSONVariantEntry).schema
	}
	resolved := s.variant(node)
	// type 由输入提供：常驻表只收录有限的已知形状，其余仅记忆最近一次结果。
	if s.variantCount < 32 && len(key.typeName) <= 64 && (resolved != nil || key.typeName == "") {
		s.variants.Store(key, &rawJSONVariantEntry{key: key, schema: resolved})
		s.variantCount++
	}
	if len(key.typeName) <= 256 {
		s.variantCache.Store(&rawJSONVariantEntry{key: key, schema: resolved})
	}
	return resolved
}

// decodeSimpleRequestFromRaw decodes the strict {model, messages:[{role,
// content:string}]} request shape directly from the parsed raw tree. Any other
// shape returns ok=false so the general filter+Unmarshal path remains
// authoritative.
func decodeSimpleRequestFromRaw(root *rawJSONNode, raw []byte) (Request, bool) {
	if root == nil || root.kind != '{' {
		return Request{}, false
	}
	var req Request
	hasModel, hasMessages := false, false
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return Request{}, false
		}
		switch field.name {
		case "model":
			if value.kind != '"' {
				return Request{}, false
			}
			req.Model = value.text
			hasModel = true
		case "messages":
			if value.kind != '[' {
				return Request{}, false
			}
			messages := make([]Message, len(value.items))
			for index, item := range value.items {
				if item == nil || item.kind != '{' {
					return Request{}, false
				}
				var role, content string
				hasRole, hasContent := false, false
				for _, messageField := range item.fields {
					messageValue := messageField.value
					if messageValue == nil {
						return Request{}, false
					}
					switch messageField.name {
					case "role":
						if messageValue.kind != '"' {
							return Request{}, false
						}
						role = messageValue.text
						hasRole = true
					case "content":
						if messageValue.kind != '"' {
							return Request{}, false
						}
						content = messageValue.text
						hasContent = true
					default:
						return Request{}, false
					}
				}
				if !hasRole || !hasContent {
					return Request{}, false
				}
				messages[index] = Message{Role: role, Content: content}
			}
			req.Messages = messages
			hasMessages = true
		case "tools":
			tools, ok := decodeSimpleToolsFromRaw(value, raw)
			if !ok {
				return Request{}, false
			}
			req.Tools = tools
		default:
			return Request{}, false
		}
	}
	if !hasModel || !hasMessages {
		return Request{}, false
	}
	return req, true
}

func decodeSimpleToolsFromRaw(node *rawJSONNode, raw []byte) ([]ToolWire, bool) {
	if node == nil || node.kind != '[' {
		return nil, false
	}
	tools := make([]ToolWire, len(node.items))
	for index, item := range node.items {
		if item == nil || item.kind != '{' {
			return nil, false
		}
		var toolType, name, description string
		var parameters json.RawMessage
		var function *rawJSONNode
		for _, field := range item.fields {
			value := field.value
			if value == nil {
				return nil, false
			}
			switch field.name {
			case "type":
				if value.kind != '"' {
					return nil, false
				}
				toolType = value.text
			case "function":
				if value.kind != '{' {
					return nil, false
				}
				function = value
			default:
				return nil, false
			}
		}
		if toolType != ir.ToolTypeFunction || function == nil {
			return nil, false
		}
		hasName, hasDescription, hasParameters := false, false, false
		for _, field := range function.fields {
			value := field.value
			if value == nil {
				return nil, false
			}
			switch field.name {
			case "name":
				if value.kind != '"' {
					return nil, false
				}
				name = value.text
				hasName = true
			case "description":
				if value.kind != '"' {
					return nil, false
				}
				description = value.text
				hasDescription = true
			case "parameters":
				parameters = append(json.RawMessage(nil), raw[value.start:value.end]...)
				hasParameters = true
			default:
				return nil, false
			}
		}
		if !hasName || !hasDescription || !hasParameters {
			return nil, false
		}
		tools[index] = ToolWire{Type: toolType, Function: FunctionWire{Name: name, Description: description, Parameters: parameters}}
	}
	return tools, true
}

func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: request JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Request{}))
	var wire Request
	if simple, ok := decodeSimpleRequestFromRaw(root, raw); ok {
		wire = simple
	} else {
		cleanJSON, format := filterKnownJSONForFormat(raw, root, schema, []string{"response_format"})
		if err := wire.UnmarshalJSON(cleanJSON); err != nil {
			return nil, nil, fmt.Errorf("chatcompletions: request JSON: %w", err)
		}
		if len(format) > 0 && string(format) != "null" {
			wire.ResponseFormat = format
		}
	}
	req, losses, err := DecodeRequest(&wire, opts...)
	if err != nil {
		return nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", droppedUnits(losses), nil, len(losses) > 0)
	return req, orderRawLosses(losses, audited, locations), nil
}

func DecodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: response JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Response{}))
	cleanJSON := filterKnownJSON(raw, root, schema)
	var wire Response
	if err := json.Unmarshal(cleanJSON, &wire); err != nil {
		return nil, nil, fmt.Errorf("chatcompletions: response JSON: %w", err)
	}
	resp, losses, err := DecodeResponse(&wire, opts...)
	if err != nil {
		return nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", droppedUnits(losses), nil, len(losses) > 0)
	return resp, orderRawLosses(losses, audited, locations), nil
}

// streamToolAudit maps native tool slots to positions in the current chunk.
func (d *StreamDecoder) streamToolAudit(losses []ir.Loss, chunk *Chunk) (map[string]bool, map[string]*rawJSONSchema) {
	dropped := droppedUnits(losses)
	if len(chunk.Choices) == 0 {
		return dropped, nil
	}
	var overrides map[string]*rawJSONSchema
	for position, call := range chunk.Choices[0].Delta.ToolCalls {
		if call.Index < 0 || call.Index >= len(d.toolCalls) {
			continue
		}
		record := d.toolCalls[call.Index]
		if record.skipped {
			if dropped == nil {
				dropped = make(map[string]bool)
			}
			dropped["choices[0].delta.tool_calls"+rawJSONArrayPath("", position)] = true
		} else if record.bound {
			if overrides == nil {
				overrides = make(map[string]*rawJSONSchema)
			}
			overrides["choices[0].delta.tool_calls"+rawJSONArrayPath("", position)] = cachedToolCallDeltaRawSchema(record.isCustom)
		}
	}
	return dropped, overrides
}

// invalidStreamToolType is the marker a non-string streamed tool `type` is
// rewritten to, so the typed decode succeeds and the decoder reports one
// unsupported-semantic unit instead of a structural error (spec/20 N-S-10).
const invalidStreamToolType = "__oxa_invalid_tool_type__"

// scrubStreamTypes selects the payload before typed decoding. A temporary
// copy of each touched slot tracks binding and absorption within the chunk;
// Feed still validates and updates the real slot, including its wire ID.
func (d *StreamDecoder) scrubStreamTypes(root *rawJSONNode, raw []byte) ([]byte, error) {
	choices := rawNodeLastChildren(root, "choices")
	if len(choices) == 0 {
		return raw, nil
	}
	calls := streamToolCalls(choices[0])
	slots := make(map[int]streamToolCall)
	var clean []byte
	last := 0
	for _, call := range calls {
		indexField := rawNodeFieldFold(call, "index")
		if indexField == nil {
			return nil, fmt.Errorf("streamed tool call is missing its native index")
		}
		index, err := strconv.Atoi(string(raw[indexField.start:indexField.end]))
		if err != nil {
			return nil, fmt.Errorf("streamed tool call index must be an integer")
		}
		if index < 0 {
			return nil, fmt.Errorf("streamed tool call index must be non-negative")
		}
		slot, exists := slots[index]
		if !exists {
			if index < len(d.toolCalls) {
				slot = *d.toolCalls[index]
			} else {
				slot.index = index
			}
		}
		// Identity is independent of the payload, including on a dropped slot.
		if id := rawNodeFieldFold(call, "id"); id != nil && id.kind == '"' && id.text != "" {
			if slot.id != "" && slot.id != id.text {
				return nil, fmt.Errorf("tool_calls[%d] has conflicting IDs %q and %q", index, slot.id, id.text)
			}
			slot.id = id.text
		}
		var kind *string
		invalidType := false
		if field := rawNodeFieldFold(call, "type"); field != nil {
			value := field.text
			if field.kind != '"' {
				value = invalidStreamToolType
				invalidType = true
			}
			kind = &value
		}
		custom := rawNodeFieldFold(call, "custom")
		function := rawNodeFieldFold(call, "function")
		_, err = slot.bindVariant(kind, custom != nil && custom.kind == '{', function != nil && function.kind == '{')
		if err != nil {
			return nil, err
		}
		slots[index] = slot
		omittedField := ""
		if slot.bound {
			if slot.isCustom {
				omittedField = "function"
			} else {
				omittedField = "custom"
			}
		}
		if !slot.skipped && (omittedField == "" || rawNodeFieldFold(call, omittedField) == nil) {
			continue
		}
		if clean == nil {
			clean = make([]byte, 0, len(raw))
		}
		clean = append(clean, raw[last:call.start]...)
		clean = append(clean, '{')
		first := true
		for _, field := range call.fields {
			if slot.skipped && !strings.EqualFold(field.name, "id") && !strings.EqualFold(field.name, "index") && !strings.EqualFold(field.name, "type") {
				continue
			}
			if omittedField != "" && strings.EqualFold(field.name, omittedField) {
				continue
			}
			if !first {
				clean = append(clean, ',')
			}
			first = false
			if strings.EqualFold(field.name, "type") && invalidType {
				clean = append(clean, `"type":`...)
				clean = strconv.AppendQuote(clean, invalidStreamToolType)
			} else {
				clean = append(clean, raw[field.keyOffset:field.value.end]...)
			}
		}
		clean = append(clean, '}')
		last = call.end
	}
	if clean == nil {
		return raw, nil
	}
	return append(clean, raw[last:]...), nil
}

// Envelope members are recognized only by their exact lowercase names. A
// case-variant member is unknown: the raw audit reports it and typed decoding
// never sees it, so preprocessing and the typed decode cannot disagree
// (spec/20 N-S-5). Unknown members are dropped from the canonical document;
// the audit still runs against the original.
var (
	topLevelMembers   = map[string]bool{"id": true, "object": true, "created": true, "model": true, "choices": true, "usage": true}
	usageMembers      = map[string]bool{"prompt_tokens": true, "completion_tokens": true, "total_tokens": true, "prompt_tokens_details": true, "completion_tokens_details": true}
	promptDetails     = map[string]bool{"cached_tokens": true, "cache_write_tokens": true}
	completionDetails = map[string]bool{"reasoning_tokens": true}
	choiceMembers     = map[string]bool{"index": true, "delta": true, "finish_reason": true}
	deltaMembers      = map[string]bool{"role": true, "content": true, "reasoning_content": true, "tool_calls": true}
	toolCallMembers   = map[string]bool{"index": true, "id": true, "type": true, "function": true, "custom": true, "extra_content": true}
	functionMembers   = map[string]bool{"name": true, "arguments": true}
	customMembers     = map[string]bool{"name": true, "input": true}
)

// canonicalizeChoicesRaw keeps only exact-name envelope members and retains the
// first element of the last exact "choices" array, matching what the typed
// decoder would build from those members.
func canonicalizeChoicesRaw(root *rawJSONNode, raw []byte) []byte {
	if root == nil || root.kind != '{' {
		return raw
	}
	last := -1
	for index := range root.fields {
		if root.fields[index].name == "choices" {
			last = index
		}
	}
	changed := false
	for index := range root.fields {
		field := &root.fields[index]
		if strings.EqualFold(field.name, "choices") {
			if field.name != "choices" || index != last {
				changed = true
				continue
			}
			if _, childChanged := canonicalValue("choices", field.value, raw); childChanged {
				changed = true
			}
			continue
		}
		if !topLevelMembers[field.name] {
			for known := range topLevelMembers {
				if strings.EqualFold(field.name, known) {
					changed = true
					break
				}
			}
		}
		if _, childChanged := canonicalValue(field.name, field.value, raw); childChanged {
			changed = true
		}
	}
	if !changed {
		return raw
	}
	out := make([]byte, 0, len(raw))
	out = append(out, '{')
	first := true
	for index := range root.fields {
		field := &root.fields[index]
		if strings.EqualFold(field.name, "choices") {
			if field.name != "choices" || index != last {
				continue
			}
			if !first {
				out = append(out, ',')
			}
			first = false
			out = append(out, `"choices":`...)
			value, _ := canonicalValue("choices", field.value, raw)
			out = append(out, value...)
			continue
		}
		if !topLevelMembers[field.name] {
			skip := false
			for known := range topLevelMembers {
				if strings.EqualFold(field.name, known) {
					// A case-variant chunk member stays unknown (spec/20 N-S-5).
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		if !first {
			out = append(out, ',')
		}
		first = false
		out = append(out, '"')
		out = append(out, field.name...)
		out = append(out, `":`...)
		value, _ := canonicalValue(field.name, field.value, raw)
		out = append(out, value...)
	}
	out = append(out, '}')
	return out
}

func canonicalValue(key string, node *rawJSONNode, raw []byte) ([]byte, bool) {
	if node == nil {
		return []byte("null"), true
	}
	switch key {
	case "choices":
		if node.kind != '[' {
			return raw[node.start:node.end], false
		}
		if len(node.items) == 0 {
			return raw[node.start:node.end], false
		}
		first, changed := canonicalObject(node.items[0], raw, choiceMembers)
		if len(node.items) == 1 && !changed {
			return raw[node.start:node.end], false
		}
		out := append([]byte{'['}, first...)
		return append(out, ']'), true
	case "delta":
		return canonicalObject(node, raw, deltaMembers)
	case "tool_calls":
		if node.kind != '[' {
			return raw[node.start:node.end], false
		}
		changed := false
		for _, item := range node.items {
			if _, itemChanged := canonicalObject(item, raw, toolCallMembers); itemChanged {
				changed = true
				break
			}
		}
		if !changed {
			return raw[node.start:node.end], false
		}
		out := []byte{'['}
		for index, item := range node.items {
			if index > 0 {
				out = append(out, ',')
			}
			value, _ := canonicalObject(item, raw, toolCallMembers)
			out = append(out, value...)
		}
		return append(out, ']'), true
	case "usage":
		return canonicalObject(node, raw, usageMembers)
	case "prompt_tokens_details":
		return canonicalObject(node, raw, promptDetails)
	case "completion_tokens_details":
		return canonicalObject(node, raw, completionDetails)
	case "function":
		return canonicalObject(node, raw, functionMembers)
	case "custom":
		return canonicalObject(node, raw, customMembers)
	default:
		return raw[node.start:node.end], false
	}
}

func canonicalObject(node *rawJSONNode, raw []byte, known map[string]bool) ([]byte, bool) {
	if node == nil || node.kind != '{' {
		if node == nil {
			return []byte("null"), true
		}
		return raw[node.start:node.end], false
	}
	changed := false
	for index := range node.fields {
		field := &node.fields[index]
		if !known[field.name] {
			changed = true
			break
		}
		if _, childChanged := canonicalValue(field.name, field.value, raw); childChanged {
			changed = true
			break
		}
	}
	if !changed {
		return raw[node.start:node.end], false
	}
	out := make([]byte, 0, node.end-node.start+16)
	out = append(out, '{')
	first := true
	for index := range node.fields {
		field := &node.fields[index]
		if !known[field.name] {
			continue
		}
		if !first {
			out = append(out, ',')
		}
		first = false
		out = append(out, '"')
		out = append(out, field.name...)
		out = append(out, `":`...)
		value, _ := canonicalValue(field.name, field.value, raw)
		out = append(out, value...)
	}
	out = append(out, '}')
	return out, true
}

// rawNodeLastChildren returns the items of the last exact array member.
func rawNodeLastChildren(node *rawJSONNode, name string) []*rawJSONNode {
	if node == nil || node.kind != '{' {
		return nil
	}
	var array *rawJSONNode
	for index := range node.fields {
		if node.fields[index].name == name {
			array = node.fields[index].value
		}
	}
	if array == nil || array.kind != '[' {
		return nil
	}
	return array.items
}

// streamToolCalls returns the tool calls the typed decode will observe: the
// last exact "tool_calls" array across the choice's exact "delta" members.
func streamToolCalls(choice *rawJSONNode) []*rawJSONNode {
	if choice == nil || choice.kind != '{' {
		return nil
	}
	var calls []*rawJSONNode
	for index := range choice.fields {
		field := &choice.fields[index]
		if field.name != "delta" || field.value == nil || field.value.kind != '{' {
			continue
		}
		if found := rawNodeLastChildren(field.value, "tool_calls"); found != nil {
			calls = found
		}
	}
	return calls
}

// rawNodeField returns the value of an object member by exact name.
func rawNodeField(node *rawJSONNode, name string) *rawJSONNode {
	if node == nil || node.kind != '{' {
		return nil
	}
	for _, field := range node.fields {
		if field.name == name {
			return field.value
		}
	}
	return nil
}

// rawNodeFieldFold returns an object member by case-insensitive name, matching
// the field binding encoding/json applies (spec/02 §4 presence rule).
func rawNodeFieldFold(node *rawJSONNode, name string) *rawJSONNode {
	if node == nil || node.kind != '{' {
		return nil
	}
	var found *rawJSONNode
	for _, field := range node.fields {
		if strings.EqualFold(field.name, name) {
			found = field.value
		}
	}
	return found
}

// toolCallVariant selects the audit shape: an explicit `type` decides it, and
// only an absent type defers to an object-valued `custom` member
// (spec/20 N-S-10).
func toolCallVariant(node *rawJSONNode) bool {
	if kind, ok := rawJSONStringField(node, "type"); ok && kind == ir.ToolTypeCustom {
		return true
	}
	if _, ok := rawJSONStringField(node, "type"); ok {
		return false
	}
	custom := rawNodeField(node, "custom")
	return custom != nil && custom.kind == '{'
}

func toolCallDeltaRawSchema(custom bool, seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	t := reflect.TypeOf(ToolCallDelta{})
	if custom {
		return rawObjectSchema(t, []string{"index", "id", "type", "custom", "extra_content"}, map[string]*rawJSONSchema{
			"extra_content": nil,
		}, seen)
	}
	return rawObjectSchema(t, []string{"index", "id", "type", "function", "extra_content"}, map[string]*rawJSONSchema{
		"extra_content": extraContentRawSchema(),
	}, seen)
}

var toolCallDeltaSchemaCache struct {
	once   sync.Once
	plain  *rawJSONSchema
	custom *rawJSONSchema
}

func cachedToolCallDeltaRawSchema(custom bool) *rawJSONSchema {
	toolCallDeltaSchemaCache.once.Do(func() {
		seen := make(map[reflect.Type]*rawJSONSchema)
		toolCallDeltaSchemaCache.plain = toolCallDeltaRawSchema(false, seen)
		toolCallDeltaSchemaCache.custom = toolCallDeltaRawSchema(true, seen)
	})
	if custom {
		return toolCallDeltaSchemaCache.custom
	}
	return toolCallDeltaSchemaCache.plain
}

// decodeSimpleChunkFromRaw decodes the common text-only chunk shape directly
// from the parsed raw JSON tree. Anything outside that canonical shape returns
// ok=false so the caller keeps the general canonicalize+Unmarshal path.
func decodeSimpleChunkFromRaw(root *rawJSONNode, raw []byte) (Chunk, bool) {
	return decodeSimpleChunkMode(root, raw, false)
}

func decodeSimpleToolChunkFromRaw(root *rawJSONNode, raw []byte) (Chunk, bool) {
	return decodeSimpleChunkMode(root, raw, true)
}

func decodeSimpleChunkMode(root *rawJSONNode, raw []byte, allowTools bool) (Chunk, bool) {
	if root == nil || root.kind != '{' {
		return Chunk{}, false
	}
	var chunk Chunk
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return Chunk{}, false
		}
		switch field.name {
		case "id":
			if value.kind != '"' {
				return Chunk{}, false
			}
			chunk.ID = value.text
		case "object":
			if value.kind != '"' {
				return Chunk{}, false
			}
			chunk.Object = value.text
		case "created":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return Chunk{}, false
			}
			chunk.Created = n
		case "model":
			if value.kind != '"' {
				return Chunk{}, false
			}
			chunk.Model = value.text
		case "choices":
			choice, ok := decodeSimpleChoiceDelta(value, raw, allowTools)
			if !ok {
				return Chunk{}, false
			}
			chunk.Choices = []ChoiceDelta{choice}
		default:
			return Chunk{}, false
		}
	}
	return chunk, true
}

func decodeSimpleChoiceDelta(node *rawJSONNode, raw []byte, allowTools bool) (ChoiceDelta, bool) {
	if node == nil || node.kind != '[' || len(node.items) != 1 {
		return ChoiceDelta{}, false
	}
	item := node.items[0]
	if item == nil || item.kind != '{' {
		return ChoiceDelta{}, false
	}
	var choice ChoiceDelta
	for _, field := range item.fields {
		value := field.value
		if value == nil {
			return ChoiceDelta{}, false
		}
		switch field.name {
		case "index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return ChoiceDelta{}, false
			}
			choice.Index = int(n)
		case "delta":
			delta, ok := decodeSimpleDeltaPayload(value, raw, allowTools)
			if !ok {
				return ChoiceDelta{}, false
			}
			choice.Delta = delta
		case "finish_reason":
			switch value.kind {
			case 'n':
				choice.FinishReason = nil
			case '"':
				choice.FinishReason = &value.text
			default:
				return ChoiceDelta{}, false
			}
		default:
			return ChoiceDelta{}, false
		}
	}
	return choice, true
}

func decodeSimpleDeltaPayload(node *rawJSONNode, raw []byte, allowTools bool) (DeltaPayload, bool) {
	if node == nil || node.kind != '{' {
		return DeltaPayload{}, false
	}
	var delta DeltaPayload
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return DeltaPayload{}, false
		}
		switch field.name {
		case "role":
			if value.kind != '"' {
				return DeltaPayload{}, false
			}
			delta.Role = value.text
		case "content":
			switch value.kind {
			case 'n':
				delta.Content = nil
			case '"':
				delta.Content = &value.text
			default:
				return DeltaPayload{}, false
			}
		case "reasoning_content":
			switch value.kind {
			case 'n':
				delta.ReasoningContent = nil
			case '"':
				delta.ReasoningContent = &value.text
			default:
				return DeltaPayload{}, false
			}
		case "tool_calls":
			if !allowTools {
				return DeltaPayload{}, false
			}
			calls, ok := decodeSimpleToolCalls(value, raw)
			if !ok {
				return DeltaPayload{}, false
			}
			delta.ToolCalls = calls
		default:
			return DeltaPayload{}, false
		}
	}
	return delta, true
}

func rawJSONNullableStringPointer(node *rawJSONNode) (*string, bool) {
	if node == nil {
		return nil, false
	}
	switch node.kind {
	case 'n':
		return nil, true
	case '"':
		return &node.text, true
	default:
		return nil, false
	}
}

func decodeSimpleToolCalls(node *rawJSONNode, raw []byte) ([]ToolCallDelta, bool) {
	if node == nil || node.kind != '[' {
		return nil, false
	}
	calls := make([]ToolCallDelta, len(node.items))
	for index, item := range node.items {
		call, ok := decodeSimpleToolCallDeltaNode(item, raw)
		if !ok {
			return nil, false
		}
		calls[index] = call
	}
	return calls, true
}

func decodeSimpleToolCallDeltaNode(node *rawJSONNode, raw []byte) (ToolCallDelta, bool) {
	if node == nil || node.kind != '{' {
		return ToolCallDelta{}, false
	}
	var call ToolCallDelta
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return ToolCallDelta{}, false
		}
		switch field.name {
		case "index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return ToolCallDelta{}, false
			}
			call.Index = int(n)
		case "id":
			pointer, ok := rawJSONNullableStringPointer(value)
			if !ok {
				return ToolCallDelta{}, false
			}
			call.ID = pointer
		case "type":
			pointer, ok := rawJSONNullableStringPointer(value)
			if !ok {
				return ToolCallDelta{}, false
			}
			call.Type = pointer
		case "function":
			if value.kind == 'n' {
				call.Function = nil
				continue
			}
			if value.kind != '{' {
				return ToolCallDelta{}, false
			}
			function := FunctionDelta{}
			for _, functionField := range value.fields {
				functionValue := functionField.value
				switch functionField.name {
				case "name":
					pointer, ok := rawJSONNullableStringPointer(functionValue)
					if !ok {
						return ToolCallDelta{}, false
					}
					function.Name = pointer
				case "arguments":
					pointer, ok := rawJSONNullableStringPointer(functionValue)
					if !ok {
						return ToolCallDelta{}, false
					}
					function.Arguments = pointer
				default:
					return ToolCallDelta{}, false
				}
			}
			call.Function = &function
		default:
			return ToolCallDelta{}, false
		}
	}
	return call, true
}

func rawJSONInt64Value(raw []byte, node *rawJSONNode) (int64, bool) {
	if node == nil || node.start >= node.end || node.end > len(raw) {
		return 0, false
	}
	token := raw[node.start:node.end]
	neg := false
	index := 0
	if token[0] == '-' {
		neg = true
		index++
	}
	if index == len(token) {
		return 0, false
	}
	var magnitude uint64
	for ; index < len(token); index++ {
		b := token[index]
		if b < '0' || b > '9' {
			return 0, false
		}
		digit := uint64(b - '0')
		if magnitude > (^uint64(0)-digit)/10 {
			return 0, false
		}
		magnitude = magnitude*10 + digit
	}
	if neg {
		if magnitude > uint64(1)<<63 {
			return 0, false
		}
		if magnitude == uint64(1)<<63 {
			return -1 << 63, true
		}
		return -int64(magnitude), true
	}
	if magnitude > (uint64(1)<<63)-1 {
		return 0, false
	}
	return int64(magnitude), true
}

func (d *StreamDecoder) FeedJSON(raw []byte) ([]ir.Event, error) {
	chunk, simpleChunk, fastErr := decodeSimpleTextChunkRaw(raw)
	if fastErr != nil {
		return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", fastErr)
	}
	var root *rawJSONNode
	if !simpleChunk {
		var err error
		root, err = parseRawJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
		}
		choices := rawNodeLastChildren(root, "choices")
		hasToolCalls := len(choices) > 0 && len(streamToolCalls(choices[0])) > 0
		if !hasToolCalls {
			chunk, simpleChunk = decodeSimpleChunkFromRaw(root, raw)
		} else if reduced := canonicalizeChoicesRaw(root, raw); len(reduced) == len(raw) && len(raw) > 0 && &reduced[0] == &raw[0] {
			// A delta carrying tool_calls can never match the text-only shape
			// (decodeSimpleChunkFromRaw rejects it), so try the tool shape first.
			cleaned, scrubErr := d.scrubStreamTypes(root, raw)
			if scrubErr != nil {
				return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", scrubErr)
			}
			if len(cleaned) == len(raw) && &cleaned[0] == &raw[0] {
				if toolChunk, ok := decodeSimpleToolChunkFromRaw(root, raw); ok {
					chunk = toolChunk
					simpleChunk = true
				}
			}
		}
		if !simpleChunk {
			// Typed decoding sees only exact-name envelope members of choices[0]; a
			// case-variant member stays unknown and is reported by the raw audit
			// against the original document (spec/20 N-S-5).
			reduced := canonicalizeChoicesRaw(root, raw)
			cleaned := reduced
			if hasToolCalls {
				reducedRoot := root
				if len(reduced) != len(raw) || len(raw) == 0 || &reduced[0] != &raw[0] {
					reducedRoot, err = parseRawJSON(reduced)
					if err != nil {
						return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
					}
				}
				cleaned, err = d.scrubStreamTypes(reducedRoot, reduced)
				if err != nil {
					return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
				}
			}
			if err := json.Unmarshal(cleaned, &chunk); err != nil {
				return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
			}
		}
	}
	before := len(d.losses)
	s := d.snapshot(&chunk)
	events, err := d.feed(&chunk)
	if err != nil {
		d.restore(s)
		return nil, err
	}
	defer d.finishToolExtensions(before)
	if simpleChunk && len(d.losses) == before {
		return events, nil
	}
	if root == nil {
		root, err = parseRawJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
		}
	}
	dropped, overrides := d.streamToolAudit(d.losses[before:], &chunk)
	audited, locations := inspectRawJSON(root, schemaForRawType(reflect.TypeOf(Chunk{})), "", dropped, overrides, len(d.losses[before:]) > 0)
	ordered := orderRawLosses(d.losses[before:], audited, locations)
	d.losses = append(d.losses[:before], ordered...)
	return events, nil
}

type rawJSONDuplicate struct {
	found bool
	key   string
}

const rawJSONArenaBlock = 16

type rawJSONArena struct {
	block *[rawJSONArenaBlock]rawJSONNode
	used  int
}

func (a *rawJSONArena) newNode(kind byte, start int) *rawJSONNode {
	if a.block == nil || a.used == rawJSONArenaBlock {
		a.block = new([rawJSONArenaBlock]rawJSONNode)
		a.used = 0
	}
	node := &a.block[a.used]
	a.used++
	node.kind = kind
	node.start = start
	return node
}

func parseRawJSON(raw []byte) (*rawJSONNode, error) {
	position := 0
	var duplicate rawJSONDuplicate
	var arena rawJSONArena
	node, err := parseRawJSONNode(raw, &position, &duplicate, &arena, 0)
	if err != nil {
		return nil, fmt.Errorf("malformed JSON")
	}
	skipRawJSONSpace(raw, &position)
	if position != len(raw) {
		return nil, fmt.Errorf("malformed JSON")
	}
	if duplicate.found {
		return nil, fmt.Errorf("duplicate object key %q", duplicate.key)
	}
	return node, nil
}

func parseRawJSONNode(raw []byte, position *int, duplicate *rawJSONDuplicate, arena *rawJSONArena, depth int) (*rawJSONNode, error) {
	skipRawJSONSpace(raw, position)
	if *position >= len(raw) {
		return nil, fmt.Errorf("unexpected end of JSON")
	}
	// 与原 json.Valid 一致，只计入尚未闭合的对象和数组，叶子标量不增加深度。
	if depth >= 10000 && (raw[*position] == '{' || raw[*position] == '[') {
		return nil, fmt.Errorf("exceeded max JSON depth")
	}
	node := arena.newNode(raw[*position], *position)
	switch node.kind {
	case '{':
		(*position)++
		skipRawJSONSpace(raw, position)
		if *position < len(raw) && raw[*position] == '}' {
			(*position)++
			node.end = *position
			return node, nil
		}
		var seen map[string]struct{}
		var fieldBuf [8]rawJSONField
		fields := fieldBuf[:0]
		for {
			skipRawJSONSpace(raw, position)
			keyStart := *position
			keyEnd := scanRawJSONString(raw, keyStart)
			if keyEnd < 0 {
				return nil, fmt.Errorf("invalid object key")
			}
			key, ok := simpleRawJSONKey(raw[keyStart:keyEnd])
			if !ok {
				if key, ok = ir.JSONStringValue(raw[keyStart:keyEnd]); !ok {
					return nil, fmt.Errorf("invalid object key")
				}
			}
			*position = keyEnd
			skipRawJSONSpace(raw, position)
			if *position >= len(raw) || raw[*position] != ':' {
				return nil, fmt.Errorf("missing object colon")
			}
			(*position)++
			duplicateSeen := false
			if seen != nil {
				if _, exists := seen[key]; exists {
					duplicateSeen = true
				} else {
					seen[key] = struct{}{}
				}
			} else {
				for _, previous := range fields {
					if previous.name == key {
						duplicateSeen = true
						break
					}
				}
				if len(fields) >= 8 {
					seen = make(map[string]struct{}, len(fields)+2)
					for _, previous := range fields {
						seen[previous.name] = struct{}{}
					}
					if !duplicateSeen {
						seen[key] = struct{}{}
					}
				}
			}
			if duplicateSeen && !duplicate.found {
				duplicate.found = true
				duplicate.key = key
			}
			value, err := parseRawJSONNode(raw, position, duplicate, arena, depth+1)
			if err != nil {
				return nil, err
			}
			fields = append(fields, rawJSONField{name: key, keyOffset: keyStart, value: value})
			skipRawJSONSpace(raw, position)
			if *position < len(raw) && raw[*position] == ',' {
				(*position)++
				continue
			}
			if *position < len(raw) && raw[*position] == '}' {
				(*position)++
				node.end = *position
				node.fields = append([]rawJSONField(nil), fields...)
				return node, nil
			}
			return nil, fmt.Errorf("unterminated object")
		}
	case '[':
		(*position)++
		skipRawJSONSpace(raw, position)
		if *position < len(raw) && raw[*position] == ']' {
			(*position)++
			node.end = *position
			return node, nil
		}
		var itemBuf [8]*rawJSONNode
		items := itemBuf[:0]
		for {
			item, err := parseRawJSONNode(raw, position, duplicate, arena, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			skipRawJSONSpace(raw, position)
			if *position < len(raw) && raw[*position] == ',' {
				(*position)++
				continue
			}
			if *position < len(raw) && raw[*position] == ']' {
				(*position)++
				node.end = *position
				node.items = append([]*rawJSONNode(nil), items...)
				return node, nil
			}
			return nil, fmt.Errorf("unterminated array")
		}
	case '"':
		end, plain, ok := ir.JSONStringToken(raw, *position)
		if !ok {
			return nil, fmt.Errorf("unterminated string")
		}
		var text string
		if plain {
			text = string(raw[*position+1 : end-1])
		} else if text, ok = ir.JSONStringValue(raw[*position:end]); !ok {
			return nil, fmt.Errorf("invalid string")
		}
		node.text = text
		*position = end
		node.end = end
		return node, nil
	default:
		for *position < len(raw) {
			b := raw[*position]
			if b == ',' || b == ']' || b == '}' || b == ' ' || b == '\t' || b == '\n' || b == '\r' {
				break
			}
			(*position)++
		}
		if *position == node.start || !validRawJSONToken(raw[node.start:*position]) {
			return nil, fmt.Errorf("invalid JSON value")
		}
		node.end = *position
		return node, nil
	}
}

// scanRawJSONStringPrefix is how far past the opening quote the inline byte
// scan looks before the word-at-a-time scanner takes over. Member names and
// short values finish inside the prefix; long text values switch scanners.
const scanRawJSONStringPrefix = 24

func scanRawJSONString(raw []byte, start int) int {
	if start >= len(raw) || raw[start] != '"' {
		return -1
	}
	index := start + 1
	limit := index + scanRawJSONStringPrefix
	if limit > len(raw) {
		limit = len(raw)
	}
	for index < limit {
		switch raw[index] {
		case '"':
			return index + 1
		case '\\':
			// The next byte is skipped whatever it is, including a quote.
			index += 2
		default:
			index++
		}
	}
	if index >= len(raw) {
		return -1
	}
	if end, ok := ir.JSONStringEndFrom(raw, index); ok {
		return end
	}
	return -1
}

func validRawJSONToken(token []byte) bool {
	switch string(token) {
	case "true", "false", "null":
		return true
	}
	return validRawJSONNumber(token)
}

func validRawJSONNumber(token []byte) bool {
	i := 0
	if i < len(token) && token[i] == '-' {
		i++
	}
	if i >= len(token) {
		return false
	}
	if token[i] == '0' {
		i++
	} else if token[i] >= '1' && token[i] <= '9' {
		i++
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < len(token) && token[i] == '.' {
		i++
		if i >= len(token) || token[i] < '0' || token[i] > '9' {
			return false
		}
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
	}
	if i < len(token) && (token[i] == 'e' || token[i] == 'E') {
		i++
		if i < len(token) && (token[i] == '+' || token[i] == '-') {
			i++
		}
		if i >= len(token) || token[i] < '0' || token[i] > '9' {
			return false
		}
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
	}
	return i == len(token)
}

func skipRawJSONSpace(raw []byte, position *int) {
	for *position < len(raw) {
		switch raw[*position] {
		case ' ', '\t', '\n', '\r':
			(*position)++
		default:
			return
		}
	}
}

// extraContentRawSchema is the audit schema for the only recognized
// extra_content shape. The wire field itself is opaque (json.RawMessage), so
// this override keeps nested auditing (unknown sibling keys still report a
// loss) while the decoder classifies the value (spec/10 N-CC-18).
func extraContentRawSchema() *rawJSONSchema {
	return &rawJSONSchema{fields: map[string]*rawJSONSchema{
		"google": {fields: map[string]*rawJSONSchema{"thought_signature": nil}},
	}}
}

func schemaForRawType(t reflect.Type) *rawJSONSchema {
	if cached, ok := rawSchemaCache.Load(t); ok {
		return cached.(*rawJSONSchema)
	}
	schema := schemaForRawTypeSeen(t, make(map[reflect.Type]*rawJSONSchema))
	actual, _ := rawSchemaCache.LoadOrStore(t, schema)
	return actual.(*rawJSONSchema)
}

func schemaForRawTypeSeen(t reflect.Type, seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == rawMessageType || t.Kind() == reflect.Interface || t.Kind() == reflect.Map {
		return nil
	}
	if schema, ok := seen[t]; ok {
		return schema
	}
	switch t {
	case reflect.TypeOf(ContentPart{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case ContentPartTypeText, ContentPartTypeImageURL:
				return rawObjectSchema(t, []string{"type", "text", "image_url", "prompt_cache_breakpoint"}, map[string]*rawJSONSchema{
					"prompt_cache_breakpoint": {fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}},
				}, seen)
			case "input_audio":
				return rawObjectSchema(t, []string{"type", "input_audio"}, map[string]*rawJSONSchema{
					"input_audio": rawObjectSchema(reflect.TypeOf(AudioInputWire{}), []string{"data", "format"}, nil, seen),
				}, seen)
			case ContentPartTypeFile:
				return rawObjectSchema(t, []string{"type", "file", "prompt_cache_breakpoint"}, map[string]*rawJSONSchema{
					"file":                    rawObjectSchema(reflect.TypeOf(FileWire{}), []string{"file_id", "file_data", "filename"}, nil, seen),
					"prompt_cache_breakpoint": {fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}},
				}, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(Message{}):
		schema := &rawJSONSchema{variantConstant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return rawObjectSchema(t,
				[]string{"role", "content", "refusal", "reasoning_content", "tool_calls", "tool_call_id", "function_call"},
				map[string]*rawJSONSchema{
					"content": {variant: func(content *rawJSONNode) *rawJSONSchema {
						if content != nil && content.kind == '[' {
							return &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(ContentPart{}), seen)}
						}
						return nil
					}},
					"tool_calls": {items: schemaForRawTypeSeen(reflect.TypeOf(ToolCall{}), seen)},
				},
				seen)
		}
		return schema
	case reflect.TypeOf(ToolWire{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case ToolTypeFunction:
				return rawObjectSchema(t, []string{"type", "function"}, nil, seen)
			case ir.ToolTypeCustom:
				return rawObjectSchema(t, []string{"type", "custom"}, nil, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(ToolCall{}):
		schema := &rawJSONSchema{variantKey: func(node *rawJSONNode) rawJSONVariantKey {
			key := defaultRawJSONVariantKey(node)
			if toolCallVariant(node) {
				key.extra = 1
			}
			return key
		}}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			if toolCallVariant(node) {
				// N-CC-18: extra_content on a custom tool call reports one
				// parent-level loss; its children are not audited separately.
				return rawObjectSchema(t, []string{"id", "type", "custom", "extra_content"}, map[string]*rawJSONSchema{
					"extra_content": nil,
				}, seen)
			}
			return rawObjectSchema(t, []string{"id", "type", "function", "extra_content"}, map[string]*rawJSONSchema{
				"function":      rawObjectSchema(reflect.TypeOf(FunctionWire{}), []string{"name", "description", "parameters", "arguments"}, nil, seen),
				"extra_content": extraContentRawSchema(),
			}, seen)
		}
		return schema
	case reflect.TypeOf(ToolCallDelta{}):
		schema := &rawJSONSchema{variantKey: func(node *rawJSONNode) rawJSONVariantKey {
			key := defaultRawJSONVariantKey(node)
			if toolCallVariant(node) {
				key.extra = 1
			}
			return key
		}}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return toolCallDeltaRawSchema(toolCallVariant(node), seen)
		}
		return schema
	case reflect.TypeOf(Choice{}):
		schema := &rawJSONSchema{variantConstant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return markStandardResponseMembers(
				rawObjectSchema(t, []string{"index", "message", "finish_reason"}, nil, seen),
				"logprobs",
			)
		}
		return schema
	case reflect.TypeOf(ChoiceDelta{}):
		schema := &rawJSONSchema{variantConstant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return markStandardResponseMembers(
				rawObjectSchema(t, []string{"index", "delta", "finish_reason"}, nil, seen),
				"logprobs",
			)
		}
		return schema
	}

	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.items = schemaForRawTypeSeen(t.Elem(), seen)
		return schema
	case reflect.Struct:
		schema := &rawJSONSchema{fields: make(map[string]*rawJSONSchema)}
		seen[t] = schema
		for index := 0; index < t.NumField(); index++ {
			field := t.Field(index)
			if field.PkgPath != "" {
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			schema.fields[name] = schemaForRawTypeSeen(field.Type, seen)
		}
		switch t {
		case reflect.TypeOf(Request{}):
			schema.fields["tools"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(ToolWire{}), seen)}
			schema.fields["prompt_cache_options"] = &rawJSONSchema{fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}}
			schema.fields["messages"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(Message{}), seen)}
			schema.fields["tool_choice"] = &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
				if node == nil || node.kind != '{' {
					return nil
				}
				kind, _ := rawJSONStringField(node, "type")
				switch kind {
				case ir.ToolTypeCustom:
					return rawObjectSchema(reflect.TypeOf(ToolChoiceWire{}),
						[]string{"type", "custom"},
						map[string]*rawJSONSchema{
							"custom": {fields: map[string]*rawJSONSchema{"name": nil}},
						},
						seen)
				default:
					return rawObjectSchema(reflect.TypeOf(ToolChoiceWire{}),
						[]string{"type", "function"},
						map[string]*rawJSONSchema{
							"function": {fields: map[string]*rawJSONSchema{"name": nil}},
						},
						seen)
				}
			}}
			schema.fields["response_format"] = &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
				if node == nil || node.kind != '{' {
					return nil
				}
				return rawObjectSchema(reflect.TypeOf(ResponseFormatWire{}),
					[]string{"type", "json_schema"},
					map[string]*rawJSONSchema{
						"json_schema": rawObjectSchema(reflect.TypeOf(JSONSchemaWire{}), []string{"name", "description", "schema", "strict"}, nil, seen),
					},
					seen)
			}}
			schema.fields["stream_options"] = &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
				if node == nil || node.kind != '{' {
					return nil
				}
				return rawObjectSchema(reflect.TypeOf(StreamOptionsWire{}),
					[]string{"include_usage", "include_obfuscation"},
					nil,
					seen)
			}}
			delete(schema.fields, "functions")
			delete(schema.fields, "function_call")
		case reflect.TypeOf(Response{}):
			schema.fields["choices"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(Choice{}), seen)}
			markStandardResponseMembers(schema, "service_tier", "system_fingerprint")
		case reflect.TypeOf(Chunk{}):
			schema.fields["choices"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(ChoiceDelta{}), seen)}
			markStandardResponseMembers(schema, "service_tier", "system_fingerprint")
		case reflect.TypeOf(PromptTokensDetailsWire{}):
			markStandardResponseMembers(schema, "audio_tokens", "image_tokens", "text_tokens")
		case reflect.TypeOf(CompletionTokensDetailsWire{}):
			markStandardResponseMembers(schema, "accepted_prediction_tokens", "audio_tokens", "rejected_prediction_tokens", "text_tokens")
		}
		return schema
	default:
		return nil
	}
}

func rawObjectSchema(t reflect.Type, allowed []string, overrides map[string]*rawJSONSchema, seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	allow := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		allow[name] = true
	}
	schema := &rawJSONSchema{fields: make(map[string]*rawJSONSchema, len(allowed))}
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		if !allow[name] {
			continue
		}
		child := schemaForRawTypeSeen(field.Type, seen)
		if override, ok := overrides[name]; ok {
			child = override
		}
		schema.fields[name] = child
	}
	return schema
}

// droppedUnits lists whole units the converter already reported as
// unsupported; the audit walk does not descend into them (spec/02 §4).
func droppedUnits(losses []ir.Loss) map[string]bool {
	var dropped map[string]bool
	for _, loss := range losses {
		if loss.Reason == ir.LossUnsupportedSemantic {
			if dropped == nil {
				dropped = make(map[string]bool)
			}
			dropped[loss.Path] = true
		}
		// A parent-level extra_content loss (malformed shape or a custom call
		// carrying the extension) already covers the whole extension unit; the
		// audit must not additionally report its child keys (spec/10 N-CC-18).
		if loss.Field == "extra_content" {
			if dropped == nil {
				dropped = make(map[string]bool)
			}
			dropped[loss.Path+".extra_content"] = true
		}
	}
	return dropped
}

func inspectRawJSONFast(node *rawJSONNode, schema *rawJSONSchema, path string) []rawJSONLoss {
	var losses []rawJSONLoss
	var stack [128]byte
	pathBuf := append(stack[:0], path...)
	var visit func(*rawJSONNode, *rawJSONSchema)
	visit = func(current *rawJSONNode, shape *rawJSONSchema) {
		if current == nil || shape == nil {
			return
		}
		if shape.variant != nil {
			shape = shape.selectVariant(current)
			if shape == nil {
				return
			}
		}
		if current.kind == '[' {
			if shape.items == nil {
				return
			}
			for index, item := range current.items {
				mark := len(pathBuf)
				pathBuf = append(pathBuf, '[')
				pathBuf = strconv.AppendInt(pathBuf, int64(index), 10)
				pathBuf = append(pathBuf, ']')
				visit(item, shape.items)
				pathBuf = pathBuf[:mark]
			}
			return
		}
		if current.kind != '{' || shape.fields == nil {
			return
		}
		for _, field := range current.fields {
			mark := len(pathBuf)
			if mark > 0 {
				pathBuf = append(pathBuf, '.')
			}
			pathBuf = append(pathBuf, field.name...)
			child, known := shape.fields[field.name]
			if !known {
				reason := ir.LossUnmappedField
				if shape.standard[field.name] {
					reason = ir.LossUnmappedStandardField
				}
				losses = append(losses, rawJSONLoss{
					loss:   ir.Loss{Path: string(pathBuf), Field: field.name, Reason: reason},
					offset: field.keyOffset,
				})
				pathBuf = pathBuf[:mark]
				continue
			}
			if child != nil {
				visit(field.value, child)
			}
			pathBuf = pathBuf[:mark]
		}
	}
	visit(node, schema)
	return losses
}

func inspectRawJSON(node *rawJSONNode, schema *rawJSONSchema, path string, dropped map[string]bool, overrides map[string]*rawJSONSchema, recordLocations bool) ([]rawJSONLoss, rawJSONLocations) {
	if !recordLocations && len(dropped) == 0 && len(overrides) == 0 {
		return inspectRawJSONFast(node, schema, path), rawJSONLocations{}
	}
	var locations rawJSONLocations
	if recordLocations {
		locations = rawJSONLocations{keys: make(map[rawJSONKey]int), values: make(map[rawJSONKey]int)}
	}
	var losses []rawJSONLoss
	var visit func(*rawJSONNode, *rawJSONSchema, string)
	visit = func(current *rawJSONNode, shape *rawJSONSchema, currentPath string) {
		if current == nil {
			return
		}
		if dropped[currentPath] {
			return
		}
		if shape == nil {
			return
		}
		if selected := overrides[currentPath]; selected != nil {
			shape = selected
		}
		if shape.variant != nil {
			if recordLocations {
				for _, field := range current.fields {
					locations.keys[rawJSONKey{currentPath, field.name}] = field.keyOffset
					locations.values[rawJSONKey{currentPath, field.name}] = field.value.start
				}
			}
			shape = shape.selectVariant(current)
			if shape == nil {
				return
			}
		}
		if current.kind == '[' {
			if shape.items == nil {
				return
			}
			for index, item := range current.items {
				if recordLocations {
					suffix := rawJSONArrayPath("", index)
					locations.values[rawJSONKey{currentPath, suffix}] = item.start
					visit(item, shape.items, currentPath+suffix)
					continue
				}
				visit(item, shape.items, rawJSONArrayPath(currentPath, index))
			}
			return
		}
		if current.kind != '{' || shape.fields == nil {
			return
		}
		for _, field := range current.fields {
			fieldPath := joinRawJSONPath(currentPath, field.name)
			if recordLocations {
				locations.keys[rawJSONKey{currentPath, field.name}] = field.keyOffset
				locations.values[rawJSONKey{currentPath, field.name}] = field.value.start
			}
			child, known := shape.fields[field.name]
			if !known {
				reason := ir.LossUnmappedField
				if shape.standard[field.name] {
					reason = ir.LossUnmappedStandardField
				}
				losses = append(losses, rawJSONLoss{
					loss:   ir.Loss{Path: fieldPath, Field: field.name, Reason: reason},
					offset: field.keyOffset,
				})
				continue
			}
			if child != nil {
				visit(field.value, child, fieldPath)
			}
		}
	}
	visit(node, schema, path)
	return losses, locations
}

func orderRawLosses(existing []ir.Loss, audited []rawJSONLoss, locations rawJSONLocations) []ir.Loss {
	type keyedLoss struct {
		loss   ir.Loss
		offset int
		index  int
	}
	type lossKey struct {
		path, field string
		reason      ir.LossReason
	}
	seen := make(map[lossKey]bool, len(existing)+len(audited))
	ordered := make([]keyedLoss, 0, len(existing)+len(audited))
	maxInt := int(^uint(0) >> 1)
	findOffset := func(loss ir.Loss) int {
		if loss.Field != "" {
			if loss.Path == loss.Field {
				if offset, ok := locations.keys[rawJSONKey{"", loss.Field}]; ok {
					return offset
				}
			} else if offset, ok := locations.keys[rawJSONKey{loss.Path, loss.Field}]; ok {
				// A loss rooted at its parent object (e.g. a malformed
				// extra_content at the tool-call path, field extra_content)
				// orders by that member's key, not by the parent object's.
				return offset
			} else if suffix := "." + loss.Field; strings.HasSuffix(loss.Path, suffix) {
				parent := loss.Path[:len(loss.Path)-len(suffix)]
				if offset, ok := locations.keys[rawJSONKey{parent, loss.Field}]; ok {
					return offset
				}
			}
		}
		if parent, key, ok := splitRawJSONPath(loss.Path); ok {
			if offset, ok := locations.keys[rawJSONKey{parent, key}]; ok {
				return offset
			}
		}
		if parent, last, ok := splitRawJSONValuePath(loss.Path); ok {
			if offset, ok := locations.values[rawJSONKey{parent, last}]; ok {
				return offset
			}
		}
		return maxInt
	}
	appendLoss := func(loss ir.Loss, offset int) {
		ordered = append(ordered, keyedLoss{loss: loss, offset: offset, index: len(ordered)})
	}
	for _, loss := range existing {
		seen[lossKey{loss.Path, loss.Field, loss.Reason}] = true
		appendLoss(loss, findOffset(loss))
	}
	for _, loss := range audited {
		key := lossKey{loss.loss.Path, loss.loss.Field, loss.loss.Reason}
		if seen[key] {
			continue
		}
		seen[key] = true
		appendLoss(loss.loss, loss.offset)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].offset == ordered[j].offset {
			return ordered[i].index < ordered[j].index
		}
		return ordered[i].offset < ordered[j].offset
	})
	result := make([]ir.Loss, len(ordered))
	for index, item := range ordered {
		result[index] = item.loss
	}
	return result
}

// splitRawJSONPath separates the last object-member key of a structural path.
// Array element paths (ending in "[i]") have no key.
func splitRawJSONPath(path string) (parent, key string, ok bool) {
	i := strings.LastIndexAny(path, ".[")
	if i < 0 {
		return "", path, path != ""
	}
	if path[i] == '[' {
		return "", "", false
	}
	return path[:i], path[i+1:], path[i+1:] != ""
}

// splitRawJSONValuePath separates the final member or array index of a path.
func splitRawJSONValuePath(path string) (parent, last string, ok bool) {
	if path == "" {
		return "", "", false
	}
	if path[len(path)-1] == ']' {
		if open := strings.LastIndexByte(path, '['); open > 0 {
			return path[:open], path[open:], true
		}
		return "", "", false
	}
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[:i], path[i+1:], true
	}
	return "", path, true
}

func rawJSONArrayPath(base string, index int) string {
	size := len(base) + 22
	var stack [64]byte
	var b []byte
	if size <= len(stack) {
		b = stack[:0]
	} else {
		b = make([]byte, 0, size)
	}
	b = append(b, base...)
	b = append(b, '[')
	b = strconv.AppendInt(b, int64(index), 10)
	b = append(b, ']')
	return string(b)
}

func joinRawJSONPath(base, key string) string {
	if base == "" {
		return key
	}
	return base + "." + key
}

func rawJSONStringField(node *rawJSONNode, name string) (string, bool) {
	if node == nil || node.kind != '{' {
		return "", false
	}
	for index := len(node.fields) - 1; index >= 0; index-- {
		field := node.fields[index]
		if field.name == name && field.value.kind == '"' {
			return field.value.text, true
		}
	}
	return "", false
}
