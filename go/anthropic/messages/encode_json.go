package messages

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeRequestJSON preserves the original bytes of opaque schemas.
func EncodeRequestJSON(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	wire, losses, err := EncodeRequest(req, opts...)
	if err != nil {
		return nil, nil, err
	}
	raw, err := encodeRequestJSON(wire, req)
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

// EncodeRequestStrictSchema is EncodeRequest with strict schema handling
// (spec/23 N-SC-2): every schema is carried verbatim, rewritten by a
// documented equivalence, or the request is refused. A refusal returns no
// request and only its refusal losses; err is reserved for structural errors.
// Anthropic Messages needs no response format name.
func EncodeRequestStrictSchema(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := planStrictSchema(req)
	if err != nil {
		return nil, nil, err
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return EncodeRequest(plan.Request, opts...)
}

// EncodeRequestJSONStrictSchema is EncodeRequestJSON with strict schema
// handling (spec/23 N-SC-2). A refusal returns no bytes.
func EncodeRequestJSONStrictSchema(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := planStrictSchema(req)
	if err != nil {
		return nil, nil, err
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	wire, losses, err := EncodeRequest(plan.Request, opts...)
	if err != nil {
		return nil, nil, err
	}
	raw, err := encodeRequestJSON(wire, plan.Request)
	if err != nil {
		return nil, nil, err
	}
	raw, err = spliceToolSchemas(raw, wire)
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

// spliceToolSchemas writes each function tool's schema source into the encoded
// tools array. json.Marshal compacts a json.RawMessage field, so a schema no
// rule changed would otherwise lose the bytes it arrived with (N-SC-13).
func spliceToolSchemas(data []byte, wire *Request) ([]byte, error) {
	if len(wire.toolSchemaSources) == 0 {
		return data, nil
	}
	root, err := parseRawJSON(data)
	if err != nil {
		return nil, err
	}
	tools := rawField(root, "tools")
	type replacement struct {
		node *rawJSONNode
		raw  []byte
	}
	replacements := make([]replacement, 0, len(wire.toolSchemaSources))
	for index, schema := range wire.toolSchemaSources {
		var node *rawJSONNode
		if tools != nil && index < len(tools.items) {
			node = rawField(tools.items[index], "input_schema")
		}
		if node == nil {
			return nil, fmt.Errorf("anthropic: encoded tool schema not found")
		}
		replacements = append(replacements, replacement{node, schema})
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].node.start > replacements[j].node.start })
	for _, r := range replacements {
		result := append([]byte(nil), data[:r.node.start]...)
		result = append(result, r.raw...)
		data = append(result, data[r.node.end:]...)
	}
	return data, nil
}

// planStrictSchema plans the schemas of req for the JSON Schema target. The
// request to encode is plan.Request: it carries the rewritten schemas, and the
// JSON encoder must splice those back in, not the caller's text.
func planStrictSchema(req *ir.Request) (ir.StrictRequestPlan, error) {
	if req == nil {
		return ir.StrictRequestPlan{}, fmt.Errorf("anthropic: nil request")
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetJSONSchema, ir.StrictOptions{})
	if err != nil {
		return ir.StrictRequestPlan{}, fmt.Errorf("anthropic: %w", err)
	}
	return plan, nil
}

// encodeRequestJSON marshals wire and splices the opaque schemas of source,
// the IR request wire was encoded from, back in byte for byte.
func encodeRequestJSON(wire *Request, source *ir.Request) ([]byte, error) {
	data, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}
	root, err := parseRawJSON(data)
	if err != nil {
		return nil, err
	}
	type replacement struct {
		node *rawJSONNode
		raw  []byte
	}
	var replacements []replacement
	if format := source.Params.ResponseFormat; format != nil && format.Type == ir.ResponseFormatJSONSchema {
		node := rawField(rawField(rawField(root, "output_config"), "format"), "schema")
		if node == nil {
			return nil, fmt.Errorf("anthropic: encoded schema not found")
		}
		replacements = append(replacements, replacement{node, format.Schema})
	}
	messages := rawField(root, "messages")
	for i, message := range wire.Messages {
		blocks, ok := message.Content.([]BlockWire)
		if !ok || messages == nil || i >= len(messages.items) {
			continue
		}
		content := rawField(messages.items[i], "content")
		for j, block := range blocks {
			if content == nil || j >= len(content.items) {
				continue
			}
			for index, schema := range block.rawSchemas {
				node := content.items[j]
				if index >= 0 {
					changes := rawField(node, "tool_changes")
					if changes == nil || index >= len(changes.items) {
						return nil, fmt.Errorf("anthropic: encoded tool change not found")
					}
					node = changes.items[index]
				}
				node = rawField(rawField(rawField(node, "tool"), "definition"), "input_schema")
				if node == nil {
					return nil, fmt.Errorf("anthropic: encoded tool schema not found")
				}
				replacements = append(replacements, replacement{node, schema})
			}
		}
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].node.start > replacements[j].node.start })
	for _, r := range replacements {
		result := append([]byte(nil), data[:r.node.start]...)
		result = append(result, r.raw...)
		data = append(result, data[r.node.end:]...)
	}
	return data, nil
}

func rawField(node *rawJSONNode, name string) *rawJSONNode {
	if node != nil {
		for _, field := range node.fields {
			if field.name == name {
				return field.value
			}
		}
	}
	return nil
}
