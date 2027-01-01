package messages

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
	fields          map[string]*rawJSONSchema
	items           *rawJSONSchema
	variant         func(*rawJSONNode) *rawJSONSchema
	variants        sync.Map
	variantConstant bool
	variantCount    int
	variantCache    atomic.Pointer[rawJSONVariantEntry]
	opaque          bool
}

type rawJSONVariantEntry struct {
	key    rawJSONVariantKey
	schema *rawJSONSchema
}

type rawJSONVariantKey struct {
	kind     byte
	typeName string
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
		key.kind = node.kind
		key.typeName, _ = rawJSONStringField(node, "type")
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

type rawJSONLoss struct {
	loss   ir.Loss
	offset int
}

type rawJSONLocations struct {
	keys   map[string]int
	values map[string]int
}

var rawMessageType = reflect.TypeOf(json.RawMessage{})

// rawMessageShadow mirrors the wire Request while keeping message and system
// content as raw JSON so tool_use.input source bytes survive (INV-1, N-AN-4).
type rawMessageShadow struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	ClearAt      json.RawMessage `json:"clear_at"`
	OutputConfig json.RawMessage `json:"output_config"`
}

type rawRequestShadow struct {
	Model             string                 `json:"model"`
	System            json.RawMessage        `json:"system"`
	Messages          []rawMessageShadow     `json:"messages"`
	MaxTokens         int64                  `json:"max_tokens"`
	Temperature       *float64               `json:"temperature"`
	TopP              *float64               `json:"top_p"`
	TopK              *int64                 `json:"top_k"`
	StopSequences     []string               `json:"stop_sequences"`
	Metadata          json.RawMessage        `json:"metadata"`
	Tools             []ToolWire             `json:"tools"`
	ToolChoice        *ToolChoiceWire        `json:"tool_choice"`
	Thinking          *ThinkingWire          `json:"thinking"`
	CacheControl      json.RawMessage        `json:"cache_control"`
	OutputConfig      *OutputConfigWire      `json:"output_config"`
	ContextManagement *ContextManagementWire `json:"context_management"`
	Resumption        *ResumptionWire        `json:"resumption"`
}

func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("anthropic: request JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Request{}))
	cleanJSON := filterKnownJSON(raw, root, schema)
	var shadow rawRequestShadow
	if err := json.Unmarshal(cleanJSON, &shadow); err != nil {
		return nil, nil, fmt.Errorf("anthropic: request JSON: %w", err)
	}
	wire := Request{
		Model:             shadow.Model,
		MaxTokens:         shadow.MaxTokens,
		Temperature:       shadow.Temperature,
		TopP:              shadow.TopP,
		TopK:              shadow.TopK,
		StopSequences:     shadow.StopSequences,
		Tools:             shadow.Tools,
		ToolChoice:        shadow.ToolChoice,
		Thinking:          shadow.Thinking,
		CacheControl:      shadow.CacheControl,
		OutputConfig:      shadow.OutputConfig,
		ContextManagement: shadow.ContextManagement,
		Resumption:        shadow.Resumption,
	}
	if len(shadow.Metadata) > 0 && string(shadow.Metadata) != "null" {
		wire.Metadata = shadow.Metadata
	}
	system, err := systemFromRaw(shadow.System)
	if err != nil {
		return nil, nil, fmt.Errorf("anthropic: request JSON: %w", err)
	}
	wire.System = system
	for _, message := range shadow.Messages {
		content, err := contentFromRaw(message.Content)
		if err != nil {
			return nil, nil, fmt.Errorf("anthropic: request JSON: %w", err)
		}
		wire.Messages = append(wire.Messages, Message{Role: message.Role, Content: content, ClearAt: message.ClearAt, OutputConfig: message.OutputConfig})
	}
	req, losses, err := DecodeRequest(&wire, opts...)
	if err != nil {
		return nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", len(losses) > 0)
	return req, orderRawLosses(losses, audited, locations), nil
}

func DecodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("anthropic: response JSON: %w", err)
	}
	var wire Response
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, nil, fmt.Errorf("anthropic: response JSON: %w", err)
	}
	resp, losses, err := DecodeResponse(&wire, opts...)
	if err != nil {
		return nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schemaForRawType(reflect.TypeOf(Response{})), "", len(losses) > 0)
	return resp, orderRawLosses(losses, audited, locations), nil
}

func (d *StreamDecoder) FeedJSON(raw []byte) ([]ir.Event, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("anthropic: stream event JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(StreamEvent{}))
	cleanJSON := filterKnownJSON(raw, root, schema)
	var event StreamEvent
	if err := json.Unmarshal(cleanJSON, &event); err != nil {
		return nil, fmt.Errorf("anthropic: stream event JSON: %w", err)
	}
	isSkipped := false
	switch event.Type {
	case EventTypeContentBlockStart:
		if event.ContentBlock != nil && event.ContentBlock.Type != BlockTypeText && event.ContentBlock.Type != BlockTypeThinking && event.ContentBlock.Type != BlockTypeToolUse {
			isSkipped = true
		}
	case EventTypeContentBlockDelta, EventTypeContentBlockStop:
		if d.skipped[event.Index] {
			isSkipped = true
		}
	}
	before := len(d.losses)
	events, err := d.Feed(&event)
	if err != nil {
		return nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", len(d.losses[before:]) > 0)
	if isSkipped {
		var filtered []rawJSONLoss
		for _, l := range audited {
			if l.loss.Path == "type" || l.loss.Path == "index" {
				filtered = append(filtered, l)
			}
		}
		audited = filtered
	}
	ordered := orderRawLosses(d.losses[before:], audited, locations)
	d.losses = append(d.losses[:before], ordered...)
	return events, nil
}

// systemFromRaw converts raw system JSON into the typed shapes decodeSystem
// consumes without a generic round-trip: a string stays a string, and block
// arrays become []SystemBlockWire with cache_control source bytes intact.
func systemFromRaw(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		return text, nil
	}
	var blocks []SystemBlockWire
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

// contentFromRaw converts raw message content into the shapes decodeBlocks
// consumes: a string stays a string, and block arrays become []BlockWire whose
// tool_use.input keeps the exact source bytes of the input node.
func contentFromRaw(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		return text, nil
	}
	node, err := parseRawJSON(raw)
	if err != nil {
		// Keep the legacy error path for malformed content payloads.
		var nodes []json.RawMessage
		if err := json.Unmarshal(raw, &nodes); err != nil {
			return nil, err
		}
		return []BlockWire{}, nil
	}
	if node.kind != '[' {
		var nodes []json.RawMessage
		if err := json.Unmarshal(raw, &nodes); err != nil {
			return nil, err
		}
		return []BlockWire{}, nil
	}
	blocks := make([]BlockWire, 0, len(node.items))
	for _, item := range node.items {
		block, err := blockFromRaw(raw, item)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}

// blockFromRaw decodes one block from the already filtered request content
// tree. raw is the content-array source that node's offsets refer to.
func blockFromRaw(raw []byte, node *rawJSONNode) (BlockWire, error) {
	if node == nil {
		return BlockWire{}, fmt.Errorf("anthropic: malformed content block")
	}
	if node.kind != '{' {
		return blockFromRawLegacy(raw, node)
	}
	for _, field := range node.fields {
		if rawJSONBlockFieldCaseVariant(field.name) {
			return blockFromRawLegacy(raw, node)
		}
	}
	var block BlockWire
	var inputNode, contentNode, dataNode, titleNode, contextNode *rawJSONNode
	for _, field := range node.fields {
		value := field.value
		switch field.name {
		case "type":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Type = text
		case "text":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Text = text
		case "cache_control":
			block.CacheControl = rawJSONCopyMessage(raw, value)
		case "tool":
			block.Tool = rawJSONCopyMessage(raw, value)
		case "thinking":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Thinking = text
		case "signature":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Signature = text
		case "data":
			block.hasData = true
			dataNode = value
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Data = text
		case "id":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.ID = text
		case "name":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Name = text
		case "input":
			inputNode = value
		case "tool_use_id":
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.ToolUseID = text
		case "content":
			contentNode = value
		case "is_error":
			value, err := rawJSONBoolNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.IsError = value
			block.IsErrorSet = true
		case "status":
			if value.kind == 'n' {
				continue
			}
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Status = text
		case "tool_name":
			block.hasToolName = true
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.ToolName = text
		case "caller":
			block.Caller = rawJSONCopyMessage(raw, value)
		case "source":
			if value.kind == 'n' {
				block.Source = nil
				continue
			}
			var source SourceWire
			if err := json.Unmarshal(raw[value.start:value.end], &source); err != nil {
				return BlockWire{}, err
			}
			block.Source = &source
		case "title":
			block.hasTitle = true
			titleNode = value
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Title = text
		case "context":
			block.hasContext = true
			contextNode = value
			text, err := rawJSONStringNode(raw, value)
			if err != nil {
				return BlockWire{}, err
			}
			block.Context = text
		case "citations":
			block.hasCitations = true
			block.Citations = rawJSONCopyMessage(raw, value)
		}
	}
	if inputNode != nil {
		if block.Type == BlockTypeToolUse {
			block.Input = raw[inputNode.start:inputNode.end]
		} else {
			block.Input = rawJSONCopyMessage(raw, inputNode)
		}
	}
	if contentNode != nil {
		switch {
		case block.Type == BlockTypeToolResult && contentNode.kind == '[':
			nested := make([]BlockWire, 0, len(contentNode.items))
			for _, childNode := range contentNode.items {
				child, err := blockFromRaw(raw, childNode)
				if err != nil {
					return BlockWire{}, err
				}
				nested = append(nested, child)
			}
			block.Content = nested
		case block.Type == BlockTypeWebSearchToolResult:
			value, err := decodeCanonicalJSON(raw[contentNode.start:contentNode.end])
			if err != nil {
				return BlockWire{}, fmt.Errorf("anthropic: web_search_tool_result content must be valid JSON")
			}
			block.Content = value
		case contentNode.kind == '"':
			block.Content = contentNode.text
		case contentNode.kind == 'n':
			block.Content = nil
		default:
			var value any
			if err := json.Unmarshal(raw[contentNode.start:contentNode.end], &value); err != nil {
				return BlockWire{}, err
			}
			block.Content = value
		}
	}
	if block.Type == BlockTypeDocument {
		for _, key := range []string{"title", "context"} {
			node := titleNode
			if key == "context" {
				node = contextNode
			}
			if node != nil && node.kind == 'n' {
				return BlockWire{}, fmt.Errorf("anthropic: document %s must be a string", key)
			}
		}
	}
	if block.Type == BlockTypeRedactedThinking && dataNode != nil && dataNode.kind == 'n' {
		return BlockWire{}, fmt.Errorf("anthropic: redacted_thinking data must be a string")
	}
	if block.Type == "tool_addition" || block.Type == "tool_removal" || block.Type == "compaction" {
		block.rawChange = append(json.RawMessage(nil), raw[node.start:node.end]...)
	}
	return block, nil
}

func blockFromRawLegacy(raw []byte, node *rawJSONNode) (BlockWire, error) {
	blockRaw := raw[node.start:node.end]
	var block BlockWire
	if err := json.Unmarshal(blockRaw, &block); err != nil {
		return BlockWire{}, err
	}
	switch block.Type {
	case BlockTypeToolUse:
		if input := rawJSONFieldValue(node, "input"); input != nil {
			block.Input = raw[input.start:input.end]
		}
	case BlockTypeToolResult:
		if rawJSONFieldValue(node, "is_error") != nil {
			block.IsErrorSet = true
		}
		if content := rawJSONFieldValue(node, "content"); content != nil && content.kind == '[' {
			nested := make([]BlockWire, 0, len(content.items))
			for _, childNode := range content.items {
				child, err := blockFromRaw(raw, childNode)
				if err != nil {
					return BlockWire{}, err
				}
				nested = append(nested, child)
			}
			block.Content = nested
		}
	}
	return block, nil
}

func rawJSONBlockFieldCaseVariant(name string) bool {
	switch name {
	case "type", "text", "cache_control", "tool", "thinking", "signature",
		"data", "id", "name", "input", "tool_use_id", "content", "is_error",
		"status",
		"tool_name", "caller", "source", "title", "context", "citations":
		return false
	}
	switch strings.ToLower(name) {
	case "type", "text", "cache_control", "tool", "thinking", "signature",
		"data", "id", "name", "input", "tool_use_id", "content", "is_error",
		"status",
		"tool_name", "caller", "source", "title", "context", "citations":
		return true
	}
	return false
}

func rawJSONStringNode(raw []byte, node *rawJSONNode) (string, error) {
	if node == nil {
		return "", nil
	}
	switch node.kind {
	case '"':
		return node.text, nil
	case 'n':
		return "", nil
	}
	var value string
	err := json.Unmarshal(raw[node.start:node.end], &value)
	return value, err
}

func rawJSONBoolNode(raw []byte, node *rawJSONNode) (bool, error) {
	if node == nil {
		return false, nil
	}
	switch node.kind {
	case 't':
		return true, nil
	case 'f', 'n':
		return false, nil
	}
	var value bool
	err := json.Unmarshal(raw[node.start:node.end], &value)
	return value, err
}

func rawJSONCopyMessage(raw []byte, node *rawJSONNode) json.RawMessage {
	if node == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw[node.start:node.end]...)
}

func rawJSONFieldValue(node *rawJSONNode, name string) *rawJSONNode {
	for index := len(node.fields) - 1; index >= 0; index-- {
		if node.fields[index].name == name {
			return node.fields[index].value
		}
	}
	return nil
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

func documentSourceSchema(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	t := reflect.TypeOf(SourceWire{})
	schema := &rawJSONSchema{}
	schema.variant = func(node *rawJSONNode) *rawJSONSchema {
		kind, _ := rawJSONStringField(node, "type")
		switch kind {
		case SourceTypeBase64, SourceTypeURL, SourceTypeFile, SourceTypeText, SourceTypeContent:
			return rawObjectSchema(t, []string{"type", "media_type", "data", "url", "file_id", "content"}, map[string]*rawJSONSchema{
				"content": {variant: func(content *rawJSONNode) *rawJSONSchema {
					if content != nil && content.kind == '[' {
						return &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(BlockWire{}), seen)}
					}
					return nil
				}},
			}, seen)
		default:
			return nil
		}
	}
	return schema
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
	case reflect.TypeOf(SystemBlockWire{}):
		return rawObjectSchema(t, []string{"type", "text", "cache_control"}, nil, seen)
	case reflect.TypeOf(BlockWire{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case "tool_addition", "tool_removal", "compaction":
				// The signed replay unit and extension fields must survive intact.
				return &rawJSONSchema{opaque: true}
			case BlockTypeText:
				return rawObjectSchema(t, []string{"type", "text", "citations", "cache_control"},
					map[string]*rawJSONSchema{
						"citations": {
							items: citationSchema(seen),
						},
					},
					seen)
			case BlockTypeThinking:
				return rawObjectSchema(t, []string{"type", "thinking", "signature", "cache_control"}, nil, seen)
			case BlockTypeRedactedThinking:
				return rawObjectSchema(t, []string{"type", "data", "cache_control"}, nil, seen)
			case BlockTypeToolUse:
				return rawObjectSchema(t, []string{"type", "id", "name", "input", "cache_control"}, nil, seen)
			case BlockTypeToolResult:
				return rawObjectSchema(t, []string{"type", "tool_use_id", "content", "is_error", "status", "cache_control"},
					map[string]*rawJSONSchema{
						"content": {variant: func(content *rawJSONNode) *rawJSONSchema {
							if content != nil && content.kind == '[' {
								return &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(BlockWire{}), seen)}
							}
							return nil
						}},
					},
					seen)
			case BlockTypeImage:
				return rawObjectSchema(t, []string{"type", "source", "cache_control"},
					map[string]*rawJSONSchema{
						"source": schemaForRawTypeSeen(reflect.TypeOf(SourceWire{}), seen),
					},
					seen)
			case BlockTypeDocument:
				return rawObjectSchema(t, []string{"type", "source", "title", "context", "citations", "cache_control"},
					map[string]*rawJSONSchema{
						"source": documentSourceSchema(seen),
					},
					seen)
			case BlockTypeToolReference:
				return rawObjectSchema(t, []string{"type", "tool_name", "name", "cache_control"}, nil, seen)
			case BlockTypeServerToolUse:
				return rawObjectSchema(t, []string{"type", "id", "name", "input", "caller", "cache_control"}, nil, seen)
			case BlockTypeWebSearchToolResult:
				return rawObjectSchema(t, []string{"type", "tool_use_id", "content", "caller", "cache_control"}, nil, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(SourceWire{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case SourceTypeBase64:
				return rawObjectSchema(t, []string{"type", "media_type", "data"}, nil, seen)
			case SourceTypeURL:
				return rawObjectSchema(t, []string{"type", "url"}, nil, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(ToolWire{}):
		return rawObjectSchema(t, []string{"type", "name", "description", "input_schema", "strict", "cache_control", "defer_loading", "eager_input_streaming"}, nil, seen)
	case reflect.TypeOf(ToolChoiceWire{}):
		return rawObjectSchema(t, []string{"type", "name", "disable_parallel_tool_use"}, nil, seen)
	case reflect.TypeOf(ThinkingWire{}):
		return rawObjectSchema(t, []string{"type", "budget_tokens", "display"}, nil, seen)
	case reflect.TypeOf(OutputConfigWire{}):
		formatSchema := &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			if kind != "json_schema" {
				return nil
			}
			return rawObjectSchema(reflect.TypeOf(jsonOutputFormatWire{}), []string{"type", "schema"}, nil, seen)
		}}
		return rawObjectSchema(t, []string{"effort", "format"}, map[string]*rawJSONSchema{"format": formatSchema}, seen)
	case reflect.TypeOf(ContextManagementWire{}):
		return rawObjectSchema(t, []string{"edits"}, nil, seen)
	case reflect.TypeOf(Message{}):
		schema := &rawJSONSchema{variantConstant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return rawObjectSchema(t, []string{"role", "content", "clear_at", "output_config"},
				map[string]*rawJSONSchema{
					"content": {variant: func(content *rawJSONNode) *rawJSONSchema {
						if content != nil && content.kind == '[' {
							return &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(BlockWire{}), seen)}
						}
						return nil
					}},
				},
				seen)
		}
		return schema
	case reflect.TypeOf(UsageWire{}):
		return rawObjectSchema(t, []string{"input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens"}, nil, seen)
	case reflect.TypeOf(Response{}):
		schema := &rawJSONSchema{variantConstant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			return rawObjectSchema(t, []string{"id", "type", "role", "model", "content", "stop_reason", "stop_sequence", "stop_details", "incomplete_content", "usage"},
				map[string]*rawJSONSchema{
					"content":      {items: schemaForResponseBlock(seen)},
					"stop_details": rawObjectSchema(reflect.TypeOf(StopDetailsWire{}), []string{"type", "category", "explanation", "resumption"}, nil, seen),
				},
				seen)
		}
		return schema
	case reflect.TypeOf(StreamDelta{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case DeltaTypeTextDelta:
				return rawObjectSchema(t, []string{"type", "text"}, nil, seen)
			case DeltaTypeInputJSONDelta:
				return rawObjectSchema(t, []string{"type", "partial_json"}, nil, seen)
			case DeltaTypeThinking:
				return rawObjectSchema(t, []string{"type", "thinking"}, nil, seen)
			case DeltaTypeSignature:
				return rawObjectSchema(t, []string{"type", "signature"}, nil, seen)
			case DeltaTypeCitations:
				return rawObjectSchema(t, []string{"type", "citation"},
					map[string]*rawJSONSchema{
						"citation": citationSchema(seen),
					}, seen)
			default:
				return rawObjectSchema(t, []string{"stop_reason", "stop_sequence", "stop_details"},
					map[string]*rawJSONSchema{
						"stop_details": rawObjectSchema(reflect.TypeOf(StopDetailsWire{}), []string{"type", "category", "explanation", "resumption"}, nil, seen),
					}, seen)
			}
		}
		return schema
	case reflect.TypeOf(StreamEvent{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case EventTypeMessageStart:
				return rawObjectSchema(t, []string{"type", "message"},
					map[string]*rawJSONSchema{"message": schemaForRawTypeSeen(reflect.TypeOf(Response{}), seen)}, seen)
			case EventTypeContentBlockStart:
				return rawObjectSchema(t, []string{"type", "index", "content_block"},
					map[string]*rawJSONSchema{"content_block": schemaForRawTypeSeen(reflect.TypeOf(BlockWire{}), seen)}, seen)
			case EventTypeContentBlockDelta:
				return rawObjectSchema(t, []string{"type", "index", "delta"},
					map[string]*rawJSONSchema{"delta": schemaForRawTypeSeen(reflect.TypeOf(StreamDelta{}), seen)}, seen)
			case EventTypeContentBlockStop:
				return rawObjectSchema(t, []string{"type", "index"}, nil, seen)
			case EventTypeMessageDelta:
				return rawObjectSchema(t, []string{"type", "delta", "usage"},
					map[string]*rawJSONSchema{"delta": schemaForRawTypeSeen(reflect.TypeOf(StreamDelta{}), seen)}, seen)
			case EventTypeMessageStop:
				return rawObjectSchema(t, []string{"type"}, nil, seen)
			default:
				return nil
			}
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
			schema.fields["system"] = &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
				if node != nil && node.kind == '[' {
					return &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(SystemBlockWire{}), seen)}
				}
				return nil
			}}
			schema.fields["messages"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(Message{}), seen)}
			schema.fields["tools"] = &rawJSONSchema{
				items: &rawJSONSchema{
					variant: func(node *rawJSONNode) *rawJSONSchema {
						if node == nil || node.kind != '{' {
							return nil
						}
						typeField, hasType := rawJSONStringField(node, "type")
						if hasType && typeField != "" && typeField != ir.ToolTypeFunction && typeField != ir.ToolTypeCustom {
							return &rawJSONSchema{}
						}
						return rawObjectSchema(reflect.TypeOf(ToolWire{}), []string{"type", "name", "description", "input_schema", "strict", "cache_control", "defer_loading", "eager_input_streaming"}, nil, seen)
					},
				},
			}
			schema.fields["metadata"] = &rawJSONSchema{
				opaque: true,
				fields: map[string]*rawJSONSchema{
					"user_id": nil,
				},
			}
		case reflect.TypeOf(Response{}):
			schema.fields["content"] = &rawJSONSchema{items: schemaForResponseBlock(seen)}
			schema.fields["stop_details"] = rawObjectSchema(reflect.TypeOf(StopDetailsWire{}), []string{"type", "category", "explanation", "resumption"}, nil, seen)
		}
		return schema
	default:
		return nil
	}
}

func schemaForResponseBlock(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	t := reflect.TypeOf(BlockWire{})
	schema := &rawJSONSchema{}
	schema.variant = func(node *rawJSONNode) *rawJSONSchema {
		kind, _ := rawJSONStringField(node, "type")
		switch kind {
		case BlockTypeText:
			return rawObjectSchema(t, []string{"type", "text", "citations"},
				map[string]*rawJSONSchema{
					"citations": {
						items: citationSchema(seen),
					},
				},
				seen)
		case BlockTypeThinking:
			return rawObjectSchema(t, []string{"type", "thinking", "signature"}, nil, seen)
		case BlockTypeRedactedThinking:
			return rawObjectSchema(t, []string{"type", "data"}, nil, seen)
		case BlockTypeToolUse:
			return rawObjectSchema(t, []string{"type", "id", "name", "input"}, nil, seen)
		case BlockTypeToolResult:
			return rawObjectSchema(t, []string{"type", "tool_use_id", "content", "is_error", "status"},
				map[string]*rawJSONSchema{
					"content": {variant: func(content *rawJSONNode) *rawJSONSchema {
						if content != nil && content.kind == '[' {
							return &rawJSONSchema{items: schema}
						}
						return nil
					}},
				},
				seen)
		case BlockTypeImage:
			return rawObjectSchema(t, []string{"type", "source"},
				map[string]*rawJSONSchema{
					"source": schemaForRawTypeSeen(reflect.TypeOf(SourceWire{}), seen),
				},
				seen)
		case BlockTypeToolReference:
			return rawObjectSchema(t, []string{"type", "tool_name", "name"}, nil, seen)
		case BlockTypeServerToolUse:
			return rawObjectSchema(t, []string{"type", "id", "name", "input", "caller"}, nil, seen)
		case BlockTypeWebSearchToolResult:
			return rawObjectSchema(t, []string{"type", "tool_use_id", "content", "caller"}, nil, seen)
		default:
			return nil
		}
	}
	return schema
}

type wireCitationLocation struct {
	Type              string  `json:"type"`
	CitedText         string  `json:"cited_text"`
	DocumentIndex     int     `json:"document_index"`
	DocumentTitle     *string `json:"document_title"`
	StartCharIndex    int     `json:"start_char_index"`
	EndCharIndex      int     `json:"end_char_index"`
	StartPageNumber   int     `json:"start_page_number"`
	EndPageNumber     int     `json:"end_page_number"`
	StartBlockIndex   int     `json:"start_block_index"`
	EndBlockIndex     int     `json:"end_block_index"`
	FileID            *string `json:"file_id"`
	EncryptedIndex    string  `json:"encrypted_index"`
	Title             *string `json:"title"`
	URL               string  `json:"url"`
	SearchResultIndex int     `json:"search_result_index"`
	Source            string  `json:"source"`
}

func citationSchema(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	t := reflect.TypeOf(wireCitationLocation{})
	schema := &rawJSONSchema{}
	schema.variant = func(node *rawJSONNode) *rawJSONSchema {
		kind, _ := rawJSONStringField(node, "type")
		switch kind {
		case "char_location":
			return rawObjectSchema(t, []string{"type", "cited_text", "document_index", "document_title", "start_char_index", "end_char_index", "file_id"}, nil, seen)
		case "page_location":
			return rawObjectSchema(t, []string{"type", "cited_text", "document_index", "document_title", "start_page_number", "end_page_number", "file_id"}, nil, seen)
		case "content_block_location":
			return rawObjectSchema(t, []string{"type", "cited_text", "document_index", "document_title", "start_block_index", "end_block_index", "file_id"}, nil, seen)
		case "web_search_result_location":
			return rawObjectSchema(t, []string{"type", "cited_text", "encrypted_index", "title", "url"}, nil, seen)
		case "search_result_location":
			return rawObjectSchema(t, []string{"type", "cited_text", "search_result_index", "source", "title", "start_block_index", "end_block_index"}, nil, seen)
		default:
			return nil
		}
	}
	return schema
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
				losses = append(losses, rawJSONLoss{
					loss:   ir.Loss{Path: string(pathBuf), Field: field.name, Reason: ir.LossUnmappedField},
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

func inspectRawJSON(node *rawJSONNode, schema *rawJSONSchema, path string, recordLocations bool) ([]rawJSONLoss, rawJSONLocations) {
	if !recordLocations {
		return inspectRawJSONFast(node, schema, path), rawJSONLocations{}
	}
	var locations rawJSONLocations
	if recordLocations {
		locations = rawJSONLocations{keys: make(map[string]int), values: make(map[string]int)}
	}
	var losses []rawJSONLoss
	var visit func(*rawJSONNode, *rawJSONSchema, string)
	visit = func(current *rawJSONNode, shape *rawJSONSchema, currentPath string) {
		if current == nil {
			return
		}
		if recordLocations {
			locations.values[currentPath] = current.start
		}
		if shape == nil {
			return
		}
		if shape.variant != nil {
			if recordLocations {
				for _, field := range current.fields {
					fieldPath := joinRawJSONPath(currentPath, field.name)
					locations.keys[fieldPath] = field.keyOffset
					locations.values[fieldPath] = field.value.start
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
				locations.keys[fieldPath] = field.keyOffset
				locations.values[fieldPath] = field.value.start
			}
			child, known := shape.fields[field.name]
			if !known {
				losses = append(losses, rawJSONLoss{
					loss:   ir.Loss{Path: fieldPath, Field: field.name, Reason: ir.LossUnmappedField},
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
			if offset, ok := locations.keys[joinRawJSONPath(loss.Path, loss.Field)]; ok {
				return offset
			}
		}
		if offset, ok := locations.keys[loss.Path]; ok {
			return offset
		}
		if offset, ok := locations.values[loss.Path]; ok {
			return offset
		}
		if loss.Path == "stop_reason" {
			if offset, ok := locations.keys["delta.stop_reason"]; ok {
				return offset
			}
			if offset, ok := locations.values["delta.stop_reason"]; ok {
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

func filterKnownJSON(raw []byte, node *rawJSONNode, schema *rawJSONSchema) []byte {
	if node == nil || schema == nil {
		return raw
	}
	out := make([]byte, 0, len(raw))
	return appendFilteredJSON(out, raw, node, schema)
}

func appendFilteredJSON(out, raw []byte, node *rawJSONNode, schema *rawJSONSchema) []byte {
	if schema == nil || schema.opaque {
		return append(out, raw[node.start:node.end]...)
	}
	if schema.variant != nil {
		v := schema.selectVariant(node)
		if v == nil {
			out = append(out, '{')
			first := true
			for _, f := range node.fields {
				if f.name != "type" {
					continue
				}
				if !first {
					out = append(out, ',')
				}
				first = false
				out = append(out, raw[f.keyOffset:f.value.end]...)
			}
			return append(out, '}')
		}
		schema = v
	}
	if node.kind == '{' && schema.fields != nil {
		out = append(out, '{')
		first := true
		for _, f := range node.fields {
			childSchema, isKnown := schema.fields[f.name]
			if !isKnown {
				continue
			}
			if !first {
				out = append(out, ',')
			}
			first = false
			out = append(out, raw[f.keyOffset:scanRawJSONString(raw, f.keyOffset)]...)
			out = append(out, ':')
			if childSchema != nil && (f.value.kind == '{' || f.value.kind == '[') {
				out = appendFilteredJSON(out, raw, f.value, childSchema)
			} else {
				out = append(out, raw[f.value.start:f.value.end]...)
			}
		}
		return append(out, '}')
	}
	if node.kind == '[' && schema.items != nil {
		out = append(out, '[')
		for index, item := range node.items {
			if index > 0 {
				out = append(out, ',')
			}
			out = appendFilteredJSON(out, raw, item, schema.items)
		}
		return append(out, ']')
	}
	return append(out, raw[node.start:node.end]...)
}
