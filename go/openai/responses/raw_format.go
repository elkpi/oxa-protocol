package responses

import (
	"encoding/json"
	"slices"
)

func filterKnownJSON(raw []byte, node *rawJSONNode, schema *rawJSONSchema) []byte {
	out := make([]byte, 0, len(raw))
	return appendFilteredJSON(out, raw, node, schema, nil, -1, nil)
}

func filterKnownJSONForFormat(raw []byte, node *rawJSONNode, schema *rawJSONSchema, path []string) ([]byte, json.RawMessage) {
	out := make([]byte, 0, len(raw))
	var format []byte
	out = appendFilteredJSON(out, raw, node, schema, path, 0, &format)
	return out, format
}

func appendFilteredJSON(out, raw []byte, node *rawJSONNode, schema *rawJSONSchema, path []string, depth int, format *[]byte) []byte {
	if node == nil {
		return append(out, raw...)
	}
	if depth >= 0 && depth == len(path) && format != nil {
		start := len(out)
		out = appendFilteredJSON(out, raw, node, schema, nil, -1, nil)
		*format = append((*format)[:0], out[start:]...)
		return append(out[:start], "null"...)
	}
	if schema == nil || schema.opaque {
		return append(out, raw[node.start:node.end]...)
	}
	if schema.variant != nil {
		if kind, ok := rawJSONStringField(node, "type"); ok && kind == ItemTypeWebSearchCall {
			return append(out, raw[node.start:node.end]...)
		}
		v := schema.selectVariant(node)
		if v == nil {
			if node.kind != '{' {
				return append(out, raw[node.start:node.end]...)
			}
			allowed := []string{"type"}
			if schema.isIdentityVariant {
				allowed = []string{"type", "id", "call_id"}
			}
			out = append(out, '{')
			first := true
			for _, f := range node.fields {
				if !slices.Contains(allowed, f.name) {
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
		if v.opaque {
			return append(out, raw[node.start:node.end]...)
		}
		schema = v
	}
	if node.kind == '{' && schema.fields != nil {
		out = append(out, '{')
		first := true
		for _, f := range node.fields {
			nextDepth := -1
			if depth >= 0 && depth < len(path) && f.name == path[depth] {
				nextDepth = depth + 1
			}
			childSchema, isKnown := schema.fields[f.name]
			if !isKnown {
				if !schema.retainExtra {
					continue
				}
				if !first {
					out = append(out, ',')
				}
				first = false
				out = append(out, raw[f.keyOffset:scanRawJSONString(raw, f.keyOffset)]...)
				out = append(out, ':')
				if nextDepth >= 0 && nextDepth == len(path) && format != nil {
					*format = append((*format)[:0], raw[f.value.start:f.value.end]...)
					out = append(out, "null"...)
				} else {
					out = append(out, raw[f.value.start:f.value.end]...)
				}
				continue
			}
			if !first {
				out = append(out, ',')
			}
			first = false
			out = append(out, raw[f.keyOffset:scanRawJSONString(raw, f.keyOffset)]...)
			out = append(out, ':')
			if childSchema != nil && (f.value.kind == '{' || f.value.kind == '[') {
				out = appendFilteredJSON(out, raw, f.value, childSchema, path, nextDepth, format)
			} else if nextDepth >= 0 && nextDepth == len(path) && format != nil {
				*format = append((*format)[:0], raw[f.value.start:f.value.end]...)
				out = append(out, "null"...)
			} else {
				out = append(out, raw[f.value.start:f.value.end]...)
			}
		}
		return append(out, '}')
	}
	if node.kind == '[' && schema.items != nil {
		out = append(out, '[')
		for i, item := range node.items {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendFilteredJSON(out, raw, item, schema.items, path, -1, format)
		}
		return append(out, ']')
	}
	return append(out, raw[node.start:node.end]...)
}
