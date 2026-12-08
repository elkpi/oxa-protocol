package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// schemaValue is one node of the lossless parse of a schema (spec/23
// N-SC-13): every scalar keeps its token verbatim and every object keeps its
// member order.
type schemaValue interface{ isSchemaValue() }

type schemaObject struct {
	keys   []string          // decoded member names, in source order
	keyRaw []json.RawMessage // member name tokens, verbatim
	values []schemaValue
}

type schemaArray struct{ items []schemaValue }

type schemaScalar struct {
	raw  string // the token, verbatim
	text string // the decoded string when kind is 's'
	kind byte   // 's' string, 'n' number, 't' true, 'f' false, '0' null
}

func (*schemaObject) isSchemaValue() {}
func (*schemaArray) isSchemaValue()  {}
func (*schemaScalar) isSchemaValue() {}

func (o *schemaObject) index(key string) int {
	for i, k := range o.keys {
		if k == key {
			return i
		}
	}
	return -1
}

func (o *schemaObject) remove(i int) {
	o.keys = append(o.keys[:i], o.keys[i+1:]...)
	o.keyRaw = append(o.keyRaw[:i], o.keyRaw[i+1:]...)
	o.values = append(o.values[:i], o.values[i+1:]...)
}

func (s *schemaScalar) isString() bool { return s != nil && s.kind == 's' }

func (s *schemaScalar) is(kind byte) bool { return s != nil && s.kind == kind }

func scalarOf(value schemaValue) *schemaScalar {
	scalar, _ := value.(*schemaScalar)
	return scalar
}

// schemaText builds the JSON string token of an ASCII word.
func schemaText(text string) *schemaScalar {
	return &schemaScalar{raw: `"` + text + `"`, text: text, kind: 's'}
}

// schemaNumberText builds the number token of digits already validated.
func schemaNumberText(text string) *schemaScalar {
	return &schemaScalar{raw: text, kind: 'n'}
}

// parseSchemaRoot parses one schema site. The root MUST be a JSON object.
func parseSchemaRoot(raw []byte) (*schemaObject, []byte, error) {
	src := bytes.TrimSpace(raw)
	if len(src) == 0 || src[0] != '{' {
		return nil, nil, fmt.Errorf("ir: schema must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	value, err := parseSchemaValue(dec, src, 1)
	if err != nil {
		return nil, nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil, fmt.Errorf("ir: invalid schema JSON: trailing data")
	}
	root, ok := value.(*schemaObject)
	if !ok {
		return nil, nil, fmt.Errorf("ir: schema must be a JSON object")
	}
	return root, src, nil
}

// skipSchemaSpace positions a token start: the decoder offset sits after the
// previous token, before any separator or whitespace.
func skipSchemaSpace(src []byte, pos int64) int {
	for int(pos) < len(src) {
		switch src[pos] {
		case ' ', '\t', '\r', '\n', ':', ',':
			pos++
		default:
			return int(pos)
		}
	}
	return int(pos)
}

func parseSchemaValue(dec *json.Decoder, src []byte, depth int) (schemaValue, error) {
	start := skipSchemaSpace(src, dec.InputOffset())
	token, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("ir: invalid schema JSON: %w", err)
	}
	switch token := token.(type) {
	case json.Delim:
		// N-SC-12 counts objects and arrays. A scalar does not add a level.
		if depth > schemaMaxDepth {
			return nil, fmt.Errorf("ir: schema nesting exceeds %d levels", schemaMaxDepth)
		}
		switch token {
		case '{':
			object := &schemaObject{}
			seen := make(map[string]bool)
			for dec.More() {
				keyStart := skipSchemaSpace(src, dec.InputOffset())
				keyToken, err := dec.Token()
				if err != nil {
					return nil, fmt.Errorf("ir: invalid schema JSON: %w", err)
				}
				keyRaw := json.RawMessage(src[keyStart:dec.InputOffset()])
				key, ok := keyToken.(string)
				if !ok {
					return nil, fmt.Errorf("ir: invalid schema JSON: object member name is not a string")
				}
				if seen[key] {
					return nil, fmt.Errorf("ir: schema repeats member name %q", key)
				}
				seen[key] = true
				value, err := parseSchemaValue(dec, src, depth+1)
				if err != nil {
					return nil, err
				}
				object.keys = append(object.keys, key)
				object.keyRaw = append(object.keyRaw, keyRaw)
				object.values = append(object.values, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, fmt.Errorf("ir: invalid schema JSON: %w", err)
			}
			return object, nil
		case '[':
			array := &schemaArray{}
			for dec.More() {
				item, err := parseSchemaValue(dec, src, depth+1)
				if err != nil {
					return nil, err
				}
				array.items = append(array.items, item)
			}
			if _, err := dec.Token(); err != nil {
				return nil, fmt.Errorf("ir: invalid schema JSON: %w", err)
			}
			return array, nil
		}
		return nil, fmt.Errorf("ir: schema must be a JSON object")
	case string:
		return &schemaScalar{raw: string(src[start:dec.InputOffset()]), text: token, kind: 's'}, nil
	case json.Number:
		return &schemaScalar{raw: string(src[start:dec.InputOffset()]), kind: 'n'}, nil
	case bool:
		kind := byte('f')
		if token {
			kind = 't'
		}
		return &schemaScalar{raw: string(src[start:dec.InputOffset()]), kind: kind}, nil
	case nil:
		return &schemaScalar{raw: string(src[start:dec.InputOffset()]), kind: '0'}, nil
	}
	return nil, fmt.Errorf("ir: invalid schema JSON: unexpected token %v", token)
}

// writeSchemaValue serializes a parsed schema compactly: members in source
// order and scalar tokens verbatim (spec/23 N-SC-13).
func writeSchemaValue(out *bytes.Buffer, value schemaValue) {
	switch value := value.(type) {
	case *schemaScalar:
		out.WriteString(value.raw)
	case *schemaArray:
		out.WriteByte('[')
		for i, item := range value.items {
			if i > 0 {
				out.WriteByte(',')
			}
			writeSchemaValue(out, item)
		}
		out.WriteByte(']')
	case *schemaObject:
		out.WriteByte('{')
		for i := range value.keys {
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(value.keyRaw[i])
			out.WriteByte(':')
			writeSchemaValue(out, value.values[i])
		}
		out.WriteByte('}')
	}
}

// renderSchema keeps the original text unless a rule changed the schema.
func renderSchema(root *schemaObject, text []byte, changed bool) json.RawMessage {
	if !changed {
		return json.RawMessage(text)
	}
	var out bytes.Buffer
	writeSchemaValue(&out, root)
	return json.RawMessage(out.Bytes())
}

// escapePointer escapes a property name for an RFC 6901 pointer token.
func escapePointer(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
}
