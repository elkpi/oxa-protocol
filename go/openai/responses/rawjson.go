package responses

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
	standard map[string]bool
	// isIdentityVariant marks a variant whose nil case sanitizes the node to
	// its exact-name identity members, because the decoder validates a
	// skipped unit's lifecycle identity against them (spec/20 N-S-3).
	isIdentityVariant bool
	variant           func(*rawJSONNode) *rawJSONSchema
	variants          sync.Map
	variantKey        func(*rawJSONNode) rawJSONVariantKey
	variantCount      int
	variantCache      atomic.Pointer[rawJSONVariantEntry]
	opaque            bool
	// retainExtra keeps unknown fields on this object verbatim in the
	// cleaned JSON and loss-free: their values are replayed through an
	// extra sidecar (spec/02 s4) instead of being dropped and lossed.
	retainExtra bool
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

type rawJSONVariantEntry struct {
	key    rawJSONVariantKey
	schema *rawJSONSchema
}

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
	if node != nil {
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

func DecodeRequestJSON(raw []byte, opts ...Option) (*ir.Request, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("responses: request JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Request{}))
	cleanJSON, format := filterKnownJSONForFormat(raw, root, schema, []string{"text", "format"})
	var wire Request
	if err := wire.UnmarshalJSON(cleanJSON); err != nil {
		return nil, nil, fmt.Errorf("responses: request JSON: %w", err)
	}
	if wire.Text != nil && len(format) > 0 && string(format) != "null" {
		wire.Text.Format = format
	}
	req, losses, err := DecodeRequest(&wire, opts...)
	if err != nil {
		return nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", droppedUnits(losses), len(losses) > 0)
	return req, orderRawLosses(losses, audited, locations), nil
}

func DecodeResponseJSON(raw []byte, opts ...Option) (*ir.Response, []ir.Loss, error) {
	resp, _, losses, err := DecodeResponseJSONWithTerminal(raw, opts...)
	return resp, losses, err
}

// DecodeResponseJSONWithTerminal is DecodeResponseJSON with the native terminal
// companion (spec/11 N-R-11 extension).
func DecodeResponseJSONWithTerminal(raw []byte, opts ...Option) (*ir.Response, *ir.Terminal, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("responses: response JSON: %w", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Response{}))
	cleanJSON := filterKnownJSON(raw, root, schema)
	var wire Response
	if err := json.Unmarshal(cleanJSON, &wire); err != nil {
		return nil, nil, nil, fmt.Errorf("responses: response JSON: %w", err)
	}
	resp, terminal, losses, err := DecodeResponseWithTerminal(&wire, opts...)
	if err != nil {
		return nil, nil, nil, err
	}
	audited, locations := inspectRawJSON(root, schema, "", droppedUnits(losses), len(losses) > 0)
	return resp, terminal, orderRawLosses(losses, audited, locations), nil
}

// decodeSimpleStreamEventFromRaw decodes common exact-shape stream events
// directly from the parsed raw tree. Anything outside those shapes returns
// ok=false so the general filter+Unmarshal path remains authoritative.
func decodeSimpleStreamEventFromRaw(root *rawJSONNode, raw []byte) (StreamEvent, bool) {
	if root == nil || root.kind != '{' {
		return StreamEvent{}, false
	}
	kind, ok := rawJSONStringField(root, "type")
	if !ok {
		return StreamEvent{}, false
	}
	switch kind {
	case EventTypeResponseOutputTextDelta:
		return decodeSimpleTextDeltaEvent(root, raw, kind)
	case EventTypeResponseOutputTextDone:
		return decodeSimpleTextDoneEvent(root, raw, kind)
	case EventTypeResponseContentPartDone:
		return decodeSimpleContentPartDoneEvent(root, raw, kind)
	case EventTypeResponseOutputItemDone:
		return decodeSimpleOutputItemDoneEvent(root, raw, kind)
	case EventTypeResponseCompleted:
		return decodeSimpleCompletedEvent(root, raw, kind)
	default:
		return StreamEvent{}, false
	}
}

func decodeSimpleTextDeltaEvent(root *rawJSONNode, raw []byte, kind string) (StreamEvent, bool) {
	event := StreamEvent{Type: kind}
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return StreamEvent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' || value.text != kind {
				return StreamEvent{}, false
			}
		case "item_id":
			if value.kind != '"' {
				return StreamEvent{}, false
			}
			event.ItemID = value.text
		case "output_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.OutputIndex = int(n)
		case "content_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.ContentIndex = int(n)
		case "delta":
			if value.kind != '"' {
				return StreamEvent{}, false
			}
			event.Delta = value.text
		case "sequence_number":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return StreamEvent{}, false
			}
			event.SequenceNumber = n
		default:
			return StreamEvent{}, false
		}
	}
	return event, true
}

func decodeSimpleTextDoneEvent(root *rawJSONNode, raw []byte, kind string) (StreamEvent, bool) {
	event := StreamEvent{Type: kind}
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return StreamEvent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' || value.text != kind {
				return StreamEvent{}, false
			}
		case "item_id":
			if value.kind != '"' {
				return StreamEvent{}, false
			}
			event.ItemID = value.text
		case "output_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.OutputIndex = int(n)
		case "content_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.ContentIndex = int(n)
		case "text":
			if value.kind != '"' {
				return StreamEvent{}, false
			}
			event.Text = value.text
		case "sequence_number":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return StreamEvent{}, false
			}
			event.SequenceNumber = n
		default:
			return StreamEvent{}, false
		}
	}
	return event, true
}

func decodeSimpleOutputContentNode(node *rawJSONNode) (OutputContent, bool) {
	if node == nil || node.kind != '{' {
		return OutputContent{}, false
	}
	var content OutputContent
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return OutputContent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' {
				return OutputContent{}, false
			}
			content.Type = value.text
		case "text":
			if value.kind != '"' {
				return OutputContent{}, false
			}
			content.Text = value.text
		case "annotations":
			if value.kind != '[' || len(value.items) != 0 {
				return OutputContent{}, false
			}
			content.Annotations = []json.RawMessage{}
		default:
			return OutputContent{}, false
		}
	}
	// 只有 output_text 接受这里直解的全部字段。其他类型交给各自的 schema 审计。
	if content.Type != PartTypeOutputText {
		return OutputContent{}, false
	}
	return content, true
}

func decodeSimpleContentPartDoneEvent(root *rawJSONNode, raw []byte, kind string) (StreamEvent, bool) {
	event := StreamEvent{Type: kind}
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return StreamEvent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' || value.text != kind {
				return StreamEvent{}, false
			}
		case "item_id":
			if value.kind != '"' {
				return StreamEvent{}, false
			}
			event.ItemID = value.text
		case "output_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.OutputIndex = int(n)
		case "content_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.ContentIndex = int(n)
		case "part":
			part, ok := decodeSimpleOutputContentNode(value)
			if !ok {
				return StreamEvent{}, false
			}
			event.Part = &part
		case "sequence_number":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return StreamEvent{}, false
			}
			event.SequenceNumber = n
		default:
			return StreamEvent{}, false
		}
	}
	return event, true
}

func decodeSimpleOutputItemNode(node *rawJSONNode) (OutputItem, bool) {
	if node == nil || node.kind != '{' {
		return OutputItem{}, false
	}
	var item OutputItem
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return OutputItem{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' {
				return OutputItem{}, false
			}
			item.Type = value.text
		case "id":
			if value.kind != '"' {
				return OutputItem{}, false
			}
			item.ID = value.text
		case "status":
			if value.kind != '"' {
				return OutputItem{}, false
			}
			item.Status = value.text
		case "role":
			if value.kind != '"' {
				return OutputItem{}, false
			}
			item.Role = value.text
		case "content":
			if value.kind != '[' || len(value.items) != 1 {
				return OutputItem{}, false
			}
			content, ok := decodeSimpleOutputContentNode(value.items[0])
			if !ok {
				return OutputItem{}, false
			}
			item.Content = []OutputContent{content}
		default:
			return OutputItem{}, false
		}
	}
	if item.Type != ItemTypeMessage {
		return OutputItem{}, false
	}
	return item, true
}

func decodeSimpleOutputItemDoneEvent(root *rawJSONNode, raw []byte, kind string) (StreamEvent, bool) {
	event := StreamEvent{Type: kind}
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return StreamEvent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' || value.text != kind {
				return StreamEvent{}, false
			}
		case "output_index":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok || int64(int(n)) != n {
				return StreamEvent{}, false
			}
			event.OutputIndex = int(n)
		case "item":
			item, ok := decodeSimpleOutputItemNode(value)
			if !ok {
				return StreamEvent{}, false
			}
			event.Item = &item
		case "sequence_number":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return StreamEvent{}, false
			}
			event.SequenceNumber = n
		default:
			return StreamEvent{}, false
		}
	}
	return event, true
}

func decodeSimpleUsageNode(node *rawJSONNode, raw []byte) (UsageWire, bool) {
	if node == nil || node.kind != '{' {
		return UsageWire{}, false
	}
	var usage UsageWire
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return UsageWire{}, false
		}
		switch field.name {
		case "input_tokens":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return UsageWire{}, false
			}
			usage.InputTokens = n
		case "output_tokens":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return UsageWire{}, false
			}
			usage.OutputTokens = n
		case "total_tokens":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return UsageWire{}, false
			}
			usage.TotalTokens = n
		default:
			return UsageWire{}, false
		}
	}
	return usage, true
}

func decodeSimpleResponseNode(node *rawJSONNode, raw []byte) (Response, bool) {
	if node == nil || node.kind != '{' {
		return Response{}, false
	}
	var response Response
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return Response{}, false
		}
		switch field.name {
		case "id":
			if value.kind != '"' {
				return Response{}, false
			}
			response.ID = value.text
		case "object":
			if value.kind != '"' {
				return Response{}, false
			}
			response.Object = value.text
		case "status":
			if value.kind != '"' {
				return Response{}, false
			}
			response.Status = value.text
		case "model":
			if value.kind != '"' {
				return Response{}, false
			}
			response.Model = value.text
		case "output":
			if value.kind != '[' || len(value.items) != 1 {
				return Response{}, false
			}
			item, ok := decodeSimpleOutputItemNode(value.items[0])
			if !ok {
				return Response{}, false
			}
			response.Output = []OutputItem{item}
		case "usage":
			usage, ok := decodeSimpleUsageNode(value, raw)
			if !ok {
				return Response{}, false
			}
			response.Usage = &usage
		default:
			return Response{}, false
		}
	}
	return response, true
}

func decodeSimpleCompletedEvent(root *rawJSONNode, raw []byte, kind string) (StreamEvent, bool) {
	event := StreamEvent{Type: kind}
	for _, field := range root.fields {
		value := field.value
		if value == nil {
			return StreamEvent{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' || value.text != kind {
				return StreamEvent{}, false
			}
		case "response":
			response, ok := decodeSimpleResponseNode(value, raw)
			if !ok {
				return StreamEvent{}, false
			}
			event.Response = &response
		case "sequence_number":
			n, ok := rawJSONInt64Value(raw, value)
			if !ok {
				return StreamEvent{}, false
			}
			event.SequenceNumber = n
		default:
			return StreamEvent{}, false
		}
	}
	if event.Response == nil {
		return StreamEvent{}, false
	}
	return event, true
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
	event, simpleEvent, fastErr := decodeSimpleTextStreamEventRaw(raw)
	if fastErr != nil {
		return nil, fmt.Errorf("responses: stream event JSON: %w", fastErr)
	}
	var root *rawJSONNode
	if !simpleEvent {
		var err error
		root, err = parseRawJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("responses: stream event JSON: %w", err)
		}
		if simple, ok := decodeSimpleStreamEventFromRaw(root, raw); ok {
			event = simple
			simpleEvent = true
		} else {
			kind, _ := rawJSONStringField(root, "type")
			// Go's decoder matches member names case-insensitively, so a case-variant
			// key could override an exact member or fail typed decoding. Filter every
			// event — known shapes to their declared members, unknown events to their
			// exact-spelling lifecycle members — and let the original document drive
			// auditing (spec/02 §4).
			streamSchema := schemaForRawType(reflect.TypeOf(StreamEvent{}))
			var cleanJSON []byte
			if streamSchema.variant != nil && streamSchema.selectVariant(root) != nil {
				cleanJSON = filterKnownJSON(raw, root, streamSchema)
			} else {
				cleanJSON = exactEventEnvelope(raw, root)
			}
			if kind == EventTypeResponseCustomToolInputDelta || kind == EventTypeResponseCustomToolInputDone {
				var required struct {
					Delta       *string `json:"delta"`
					Input       *string `json:"input"`
					OutputIndex *int    `json:"output_index"`
					ItemID      *string `json:"item_id"`
				}
				if err := json.Unmarshal(cleanJSON, &required); err != nil {
					return nil, err
				}
				if required.OutputIndex == nil || required.ItemID == nil || (kind == EventTypeResponseCustomToolInputDelta && required.Delta == nil) || (kind == EventTypeResponseCustomToolInputDone && required.Input == nil) {
					return nil, fmt.Errorf("responses: custom input event requires typed identity and input/delta fields")
				}
			}
			if err := json.Unmarshal(cleanJSON, &event); err != nil {
				return nil, fmt.Errorf("responses: stream event JSON: %w", err)
			}
		}
	}
	before := len(d.losses)
	events, err := d.Feed(&event)
	if err != nil {
		return nil, err
	}
	if simpleEvent && len(d.losses) == before {
		return events, nil
	}
	if root == nil {
		root, err = parseRawJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("responses: stream event JSON: %w", err)
		}
	}
	streamSchema := schemaForRawType(reflect.TypeOf(StreamEvent{}))
	dropped := droppedUnits(d.losses[before:])
	// A skipped unit stays open across its done and snapshot events; absorb
	// its source members wherever this event carries them, without absorbing
	// a later supported part (spec/20 N-S-3).
	for _, path := range d.absorbedEventPaths(&event) {
		if dropped == nil {
			dropped = make(map[string]bool)
		}
		dropped[path] = true
	}
	audited, locations := inspectRawJSON(root, streamSchema, "", dropped, len(d.losses[before:]) > 0)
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
	case reflect.TypeOf(InputTokenDetailsWire{}):
		schema := rawObjectSchema(t, []string{"cached_tokens", "cache_write_tokens", "cache_write_tokens_details"}, map[string]*rawJSONSchema{
			"cache_write_tokens_details": schemaForRawTypeSeen(reflect.TypeOf(CacheWriteTokensDetailsWire{}), seen),
		}, seen)
		seen[t] = schema
		return schema
	case reflect.TypeOf(UsageWire{}):
		// The usage detail members are audited under the protocol's spelling
		// and under the earlier spelling spec/11 once used, which both decode
		// (spec/11 s4).
		schema := rawObjectSchema(t, []string{"input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details"}, nil, seen)
		seen[t] = schema
		schema.fields["input_token_details"] = schema.fields["input_tokens_details"]
		schema.fields["output_token_details"] = schema.fields["output_tokens_details"]
		return schema
	case reflect.TypeOf(Input{}):
		schema := &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(InputItem{}), seen)}
		seen[t] = schema
		return schema
	case reflect.TypeOf(InputItem{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, present := rawJSONStringField(node, "type")
			if !present || kind == "" || kind == ItemTypeMessage {
				return rawObjectSchema(t, []string{"type", "id", "status", "role", "content", "phase"}, map[string]*rawJSONSchema{
					"content": {items: schemaForRawTypeSeen(reflect.TypeOf(ContentPart{}), seen)},
				}, seen)
			}
			switch kind {
			case ItemTypeCustomToolCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "name", "namespace", "input"}, nil, seen)
			case ItemTypeCustomToolCallOutput:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "output"}, map[string]*rawJSONSchema{"output": rawCustomOutputSchema(seen)}, seen)
			case ItemTypeApplyPatchCall:
				return rawObjectSchema(t, []string{"type", "id", "call_id", "status", "operation"}, map[string]*rawJSONSchema{
					"operation": rawApplyPatchOperationSchema(seen),
				}, seen)
			case ItemTypeApplyPatchCallOutput:
				return rawObjectSchema(t, []string{"type", "id", "call_id", "status", "output"}, nil, seen)
			case ItemTypeFunctionCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "name", "namespace", "arguments"}, nil, seen)
			case ItemTypeFunctionCallOutput:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "output"}, map[string]*rawJSONSchema{
					"output": rawFunctionOutputSchema(seen),
				}, seen)
			case ItemTypeReasoning:
				return rawObjectSchema(t, []string{"type", "id", "status", "summary", "content", "encrypted_content"}, map[string]*rawJSONSchema{
					"content": {items: schemaForRawTypeSeen(reflect.TypeOf(OutputContent{}), seen)},
				}, seen)
			case ItemTypeWebSearchCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "action"}, nil, seen)
			case ItemTypeCompaction:
				return rawObjectSchema(t, []string{"type", "id", "encrypted_content", "created_by"}, nil, seen)
			case ItemTypeAdditionalTools:
				// The item-level unknown fields are retained in Extra for
				// same-face replay (spec/11 N-R-15); declarations inside
				// tools[] are audited like top-level tools (spec/02 s4).
				item := rawObjectSchema(t, []string{"type", "role", "id", "status", "tools"}, map[string]*rawJSONSchema{
					"tools": {items: schemaForRawTypeSeen(reflect.TypeOf(ToolDef{}), seen)},
				}, seen)
				item.retainExtra = true
				return item
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(ContentPart{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case PartTypeInputText, PartTypeOutputText, PartTypeInputImage:
				return rawObjectSchema(t, []string{"type", "text", "image_url", "prompt_cache_breakpoint"}, map[string]*rawJSONSchema{
					"prompt_cache_breakpoint": {fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}},
				}, seen)
			case "input_audio":
				return rawObjectSchema(t, []string{"type", "audio_url", "file_id", "input_audio"}, map[string]*rawJSONSchema{
					"input_audio": {fields: map[string]*rawJSONSchema{"data": nil, "format": nil}},
				}, seen)
			case PartTypeInputFile:
				return rawObjectSchema(t, []string{"type", "file_id", "file_url", "file_data", "filename", "detail", "prompt_cache_breakpoint"}, map[string]*rawJSONSchema{
					"prompt_cache_breakpoint": {fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}},
				}, seen)
			case "refusal":
				return rawObjectSchema(t, []string{"type", "refusal"}, nil, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(ToolDef{}):
		schema := &rawJSONSchema{variantKey: func(node *rawJSONNode) rawJSONVariantKey {
			key := defaultRawJSONVariantKey(node)
			if isResponsesNativeTool(key.typeName, node) {
				key.typeName = "" // 原生工具共用同一个不透明分支。
				key.extra = 1
			}
			return key
		}}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			if kind == ToolTypeApplyPatch {
				return rawObjectSchema(t, []string{"type"}, nil, seen)
			}
			if kind == ToolTypeCustom {
				return rawObjectSchema(t, []string{"type", "name", "description", "format", "defer_loading"}, nil, seen)
			}
			if kind == ToolTypeNamespace || kind == ToolTypeToolbox {
				return rawObjectSchema(t, []string{"type", "name", "description", "tools"}, map[string]*rawJSONSchema{
					"tools": {items: schemaForRawTypeSeen(t, seen)},
				}, seen)
			}
			if kind == ToolTypeFunction {
				return rawObjectSchema(t, []string{"type", "name", "description", "parameters", "strict", "defer_loading"}, nil, seen)
			}
			if isResponsesNativeTool(kind, node) {
				return &rawJSONSchema{opaque: true}
			}
			return nil
		}
		return schema
	case reflect.TypeOf(CustomToolFormatWire{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			if kind == "text" {
				return rawObjectSchema(t, []string{"type"}, nil, seen)
			}
			if kind == "grammar" {
				return rawObjectSchema(t, []string{"type", "syntax", "definition"}, nil, seen)
			}
			return nil
		}
		return schema
	case reflect.TypeOf(OutputItem{}):
		schema := &rawJSONSchema{isIdentityVariant: true}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case ItemTypeApplyPatchCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "operation"}, map[string]*rawJSONSchema{
					"operation": rawApplyPatchOperationSchema(seen),
				}, seen)
			case ItemTypeApplyPatchCallOutput:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "output"}, nil, seen)
			case ItemTypeMessage:
				return rawObjectSchema(t, []string{"type", "id", "status", "role", "content", "phase"}, nil, seen)
			case ItemTypeCustomToolCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "name", "namespace", "input"}, nil, seen)
			case ItemTypeCustomToolCallOutput:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "output"}, map[string]*rawJSONSchema{
					"output": rawCustomOutputSchema(seen),
				}, seen)
			case ItemTypeFunctionCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "call_id", "name", "namespace", "arguments"}, nil, seen)
			case ItemTypeReasoning:
				return rawObjectSchema(t, []string{"type", "id", "status", "summary", "content", "encrypted_content"}, map[string]*rawJSONSchema{
					"content": {items: schemaForRawTypeSeen(reflect.TypeOf(OutputContent{}), seen)},
				}, seen)
			case ItemTypeWebSearchCall:
				return rawObjectSchema(t, []string{"type", "id", "status", "action"}, nil, seen)
			case ItemTypeCompaction:
				return rawObjectSchema(t, []string{"type", "id", "encrypted_content", "created_by"}, nil, seen)
			default:
				// An unknown item falls to the decoder's skipped-unit path.
				// Filtering to declared members would erase the lifecycle
				// identity its done event and descendants validate against,
				// so this variant is not filtered at all (spec/20 N-S-3).
				return nil
			}
		}
		return schema
	case reflect.TypeOf(OutputContent{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case PartTypeOutputText, PartTypeSummaryText:
				return rawObjectSchema(t, []string{"type", "text", "annotations", "logprobs"}, nil, seen)
			case PartTypeReasoningText:
				return rawObjectSchema(t, []string{"type", "text"}, nil, seen)
			case "refusal":
				return rawObjectSchema(t, []string{"type", "refusal"}, nil, seen)
			default:
				return nil
			}
		}
		return schema
	case reflect.TypeOf(StreamEvent{}):
		schema := &rawJSONSchema{}
		seen[t] = schema
		schema.variant = func(node *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(node, "type")
			switch kind {
			case EventTypeResponseCreated, EventTypeResponseCompleted, EventTypeResponseIncomplete, EventTypeResponseFailed:
				return rawObjectSchema(t, []string{"type", "response", "sequence_number"}, nil, seen)
			case EventTypeResponseOutputItemAdded, EventTypeResponseOutputItemDone:
				return rawObjectSchema(t, []string{"type", "output_index", "item", "sequence_number"}, nil, seen)
			case EventTypeResponseContentPartAdded, EventTypeResponseContentPartDone,
				EventTypeResponseReasoningSummaryPartAdded, EventTypeResponseReasoningSummaryPartDone:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "content_index", "part", "sequence_number"}, nil, seen)
			case EventTypeResponseOutputTextDelta, EventTypeResponseReasoningSummaryTextDelta, EventTypeResponseReasoningTextDelta:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "content_index", "delta", "sequence_number"}, nil, seen)
			case EventTypeResponseOutputTextDone, EventTypeResponseReasoningSummaryTextDone, EventTypeResponseReasoningTextDone:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "content_index", "text", "sequence_number"}, nil, seen)
			case EventTypeResponseCustomToolInputDone:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "input", "sequence_number"}, nil, seen)
			case EventTypeResponseFunctionCallArgsDelta, EventTypeResponseCustomToolInputDelta:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "delta", "sequence_number"}, nil, seen)
			case EventTypeResponseFunctionCallArgsDone:
				return rawObjectSchema(t, []string{"type", "item_id", "output_index", "call_id", "name", "arguments", "sequence_number"}, nil, seen)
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
		case reflect.TypeOf(Response{}):
			markStandardResponseMembers(schema, "service_tier")
		case reflect.TypeOf(Request{}):
			schema.fields["input"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(InputItem{}), seen)}
			schema.fields["tool_choice"] = &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
				if node == nil || node.kind != '{' {
					return nil
				}
				kind, _ := rawJSONStringField(node, "type")
				if kind == ToolTypeApplyPatch {
					return rawObjectSchema(reflect.TypeOf(ToolChoiceWire{}), []string{"type"}, nil, seen)
				}
				return rawObjectSchema(reflect.TypeOf(ToolChoiceWire{}), []string{"type", "name", "namespace"}, nil, seen)
			}}
			schema.fields["reasoning"] = &rawJSONSchema{fields: map[string]*rawJSONSchema{"effort": nil, "summary": nil}}
			schema.fields["prompt_cache_options"] = &rawJSONSchema{fields: map[string]*rawJSONSchema{"mode": nil, "ttl": nil}}
			delete(schema.fields, "store")
		case reflect.TypeOf(TextParams{}):
			schema.fields["format"] = schemaForRawTypeSeen(reflect.TypeOf(TextFormatWire{}), seen)
		case reflect.TypeOf(InputItem{}):
			schema.fields["content"] = &rawJSONSchema{items: schemaForRawTypeSeen(reflect.TypeOf(ContentPart{}), seen)}
		}
		return schema
	default:
		return nil
	}
}

func rawApplyPatchOperationSchema(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	t := reflect.TypeOf(ApplyPatchOperationWire{})
	return &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
		kind, _ := rawJSONStringField(node, "type")
		switch kind {
		case ir.ApplyPatchOperationCreateFile, ir.ApplyPatchOperationUpdateFile:
			return rawObjectSchema(t, []string{"type", "path", "diff"}, nil, seen)
		case ir.ApplyPatchOperationDeleteFile:
			return rawObjectSchema(t, []string{"type", "path"}, nil, seen)
		default:
			return nil
		}
	}}
}

func rawFunctionOutputSchema(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	return &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
		if node.kind != '[' {
			return nil
		}
		return &rawJSONSchema{items: &rawJSONSchema{variant: func(item *rawJSONNode) *rawJSONSchema {
			kind, _ := rawJSONStringField(item, "type")
			switch kind {
			case PartTypeInputText:
				return rawObjectSchema(reflect.TypeOf(ContentPart{}), []string{"type", "text"}, nil, seen)
			case "input_audio":
				return rawObjectSchema(reflect.TypeOf(ContentPart{}), []string{"type", "audio_url", "file_id", "input_audio"}, map[string]*rawJSONSchema{
					"input_audio": {fields: map[string]*rawJSONSchema{"data": nil, "format": nil}},
				}, seen)
			default:
				return nil
			}
		}}}
	}}
}

func rawCustomOutputSchema(seen map[reflect.Type]*rawJSONSchema) *rawJSONSchema {
	return &rawJSONSchema{items: &rawJSONSchema{variant: func(node *rawJSONNode) *rawJSONSchema {
		kind, _ := rawJSONStringField(node, "type")
		switch kind {
		case PartTypeInputText:
			return rawObjectSchema(reflect.TypeOf(ContentPart{}), []string{"type", "text"}, nil, seen)
		case PartTypeInputImage:
			return rawObjectSchema(reflect.TypeOf(ContentPart{}), []string{"type", "image_url"}, nil, seen)
		case "input_audio":
			return rawObjectSchema(reflect.TypeOf(ContentPart{}), []string{"type", "audio_url", "file_id", "input_audio"}, map[string]*rawJSONSchema{
				"input_audio": {fields: map[string]*rawJSONSchema{"data": nil, "format": nil}},
			}, seen)
		default:
			return nil
		}
	}}}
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
// unsupported, plus their nested members so a whole-block loss absorbs the
// children the face mapping does not model (spec/02 §4).
func droppedUnits(losses []ir.Loss) map[string]bool {
	var dropped map[string]bool
	for _, loss := range losses {
		if loss.Reason != ir.LossUnsupportedSemantic {
			continue
		}
		if dropped == nil {
			dropped = make(map[string]bool)
		}
		dropped[loss.Path] = true
		// A skipped part is carried as the event's `part` member; absorb its
		// children so an unmodeled field inside the dropped unit does not
		// produce a second loss. Mapped aliases are included so later
		// part.done and output_item.done events are absorbed too
		// (spec/02 §4, spec/20 N-S-3).
		if path, ok := partSourcePath(loss.Path); ok {
			dropped[path] = true
			dropped["response."+loss.Path] = true
			dropped["response."+path] = true
		}
	}
	return dropped
}

// partSourcePath maps a logical `output[i].content[j]` or
// `output[i].summary[j]` path to the `part` member that carries that part on a
// streaming event.
func partSourcePath(path string) (string, bool) {
	if !strings.HasPrefix(path, "output[") {
		return "", false
	}
	close := strings.IndexByte(path, ']')
	if close < 0 {
		return "", false
	}
	tail := path[close+1:]
	if !strings.HasPrefix(tail, ".content[") && !strings.HasPrefix(tail, ".summary[") {
		return "", false
	}
	partClose := strings.IndexByte(tail, ']')
	if partClose < 0 {
		return "", false
	}
	return "part" + tail[partClose+1:], true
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
			if shape == nil || shape.opaque {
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
				if !shape.retainExtra {
					reason := ir.LossUnmappedField
					if shape.standard[field.name] {
						reason = ir.LossUnmappedStandardField
					}
					losses = append(losses, rawJSONLoss{
						loss:   ir.Loss{Path: string(pathBuf), Field: field.name, Reason: reason},
						offset: field.keyOffset,
					})
				}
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

func inspectRawJSON(node *rawJSONNode, schema *rawJSONSchema, path string, dropped map[string]bool, recordLocations bool) ([]rawJSONLoss, rawJSONLocations) {
	if !recordLocations && len(dropped) == 0 {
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
		if shape.variant != nil {
			if recordLocations {
				for _, field := range current.fields {
					locations.keys[rawJSONKey{currentPath, field.name}] = field.keyOffset
					locations.values[rawJSONKey{currentPath, field.name}] = field.value.start
				}
			}
			shape = shape.selectVariant(current)
			if shape == nil || shape.opaque {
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
				if !shape.retainExtra {
					reason := ir.LossUnmappedField
					if shape.standard[field.name] {
						reason = ir.LossUnmappedStandardField
					}
					losses = append(losses, rawJSONLoss{
						loss:   ir.Loss{Path: fieldPath, Field: field.name, Reason: reason},
						offset: field.keyOffset,
					})
				}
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

// rawLossSourcePaths lists the source-document paths a logical loss path may
// anchor at: the path itself, its nested response/delta spellings, and the
// item/part remappings streaming events use (spec/02 §7).
func rawLossSourcePaths(path string) []string {
	paths := []string{path, "response." + path, "delta." + path}
	if strings.HasPrefix(path, "output[") {
		if close := strings.IndexByte(path, ']'); close >= 0 {
			tail := path[close+1:]
			paths = append(paths, "item"+tail)
			for _, member := range []string{".content[", ".summary["} {
				if rest, ok := strings.CutPrefix(tail, member); ok {
					if partClose := strings.IndexByte(rest, ']'); partClose >= 0 {
						paths = append(paths, "part"+rest[partClose+1:])
					}
				}
			}
		}
	}
	if idx := strings.Index(path, ".content_block"); idx >= 0 {
		paths = append(paths, path[idx+1:])
	}
	return paths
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
	lookupOffset := func(path, field string) (int, bool) {
		if field != "" {
			if path == field {
				if offset, ok := locations.keys[rawJSONKey{"", field}]; ok {
					return offset, true
				}
			} else if suffix := "." + field; strings.HasSuffix(path, suffix) {
				parent := path[:len(path)-len(suffix)]
				if offset, ok := locations.keys[rawJSONKey{parent, field}]; ok {
					return offset, true
				}
			}
		}
		if parent, key, ok := splitRawJSONPath(path); ok {
			if offset, ok := locations.keys[rawJSONKey{parent, key}]; ok {
				return offset, true
			}
		}
		if parent, last, ok := splitRawJSONValuePath(path); ok {
			if offset, ok := locations.values[rawJSONKey{parent, last}]; ok {
				return offset, true
			}
		}
		return 0, false
	}
	findOffset := func(loss ir.Loss) int {
		for _, path := range rawLossSourcePaths(loss.Path) {
			if offset, ok := lookupOffset(path, loss.Field); ok {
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

func isResponsesNativeTool(kind string, node *rawJSONNode) bool {
	if kind == "" || kind == ToolTypeFunction || kind == ToolTypeCustom || kind == ToolTypeApplyPatch || kind == ToolTypeNamespace || kind == ToolTypeToolbox {
		return false
	}
	if node != nil {
		for _, f := range node.fields {
			if f.name == "name" && f.value != nil && f.value.kind == '"' && len(f.value.text) > 0 {
				return true
			}
			if f.name == "server_label" && f.value != nil && f.value.kind == '"' && len(f.value.text) > 0 {
				return true
			}
		}
	}
	return isKnownOpenAINativeType(kind)
}

func isKnownOpenAINativeType(kind string) bool {
	switch kind {
	case "web_search", "file_search", "code_interpreter", "computer", "computer_use_preview", "mcp", "tool_search", "image_generation", "local_shell", "shell", "programmatic_tool_calling":
		return true
	}
	if strings.HasPrefix(kind, "web_search_") || strings.HasPrefix(kind, "file_search_") || strings.HasPrefix(kind, "computer_") {
		return true
	}
	return false
}

// exactEventEnvelope keeps only an unknown event's exact-spelling lifecycle
// members. Go's decoder matches member names case-insensitively, so without
// this a `"Type"` key could override the exact `"type"` and redirect the event
// to a different lifecycle (spec/20 N-S-3).
func exactEventEnvelope(raw []byte, node *rawJSONNode) []byte {
	if node == nil || node.kind != '{' {
		return raw
	}
	// The unknown-event branch uses only Type and identity. SequenceNumber is
	// an optional envelope field with no IR meaning, and a wrong-typed value
	// must not fail the conversion (spec/20 N-S-3).
	allowed := map[string]bool{
		"type":          true,
		"output_index":  true,
		"item_id":       true,
		"content_index": true,
	}
	var buf []byte
	buf = append(buf, '{')
	first := true
	for _, f := range node.fields {
		if !allowed[f.name] {
			continue
		}
		if !first {
			buf = append(buf, ',')
		}
		first = false
		buf = append(buf, raw[f.keyOffset:f.value.end]...)
	}
	buf = append(buf, '}')
	return buf
}
