package messages

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// EncodeRequestJSON preserves the original bytes of the response format and
// tool-change schemas. A top-level function tool's schema follows
// json.Marshal's default compaction and HTML escaping. Use
// EncodeRequestJSONStrictSchema for spec/24 N-SC-13 fidelity on every schema.
func EncodeRequestJSON(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	wire, losses, err := EncodeRequest(req, opts...)
	if err != nil {
		return nil, nil, err
	}
	raw, err := encodeRequestJSON(wire, req, false)
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

// EncodeRequestStrictSchema is EncodeRequest with strict schema handling
// (spec/24 N-SC-2): every schema is carried verbatim, rewritten by a
// documented equivalence, or the request is refused. A refusal returns no
// request and only its refusal losses; err is reserved for structural errors.
// Anthropic Messages needs no response format name.
func EncodeRequestStrictSchema(req *ir.Request, opts ...Option) (*Request, []ir.Loss, error) {
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := planStrictSchema(req, opts...)
	if err != nil {
		return nil, nil, err
	}
	if plan.Request == nil {
		return nil, plan.Losses, nil
	}
	return EncodeRequest(plan.Request, opts...)
}

// EncodeRequestJSONStrictSchema is EncodeRequestJSON with strict schema
// handling (spec/24 N-SC-2). A refusal returns no bytes.
func EncodeRequestJSONStrictSchema(req *ir.Request, opts ...Option) ([]byte, []ir.Loss, error) {
	if _, _, err := EncodeRequest(req, opts...); err != nil {
		return nil, nil, err
	}
	plan, err := planStrictSchema(req, opts...)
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
	raw, err := encodeRequestJSON(wire, plan.Request, true)
	if err != nil {
		return nil, nil, err
	}
	return raw, losses, nil
}

// planStrictSchema plans the schemas of req for the JSON Schema target. The
// request to encode is plan.Request: it carries the rewritten schemas, and the
// JSON encoder must splice those back in, not the caller's text.
func planStrictSchema(req *ir.Request, opts ...Option) (ir.StrictRequestPlan, error) {
	if req == nil {
		return ir.StrictRequestPlan{}, fmt.Errorf("anthropic: nil request")
	}
	host := ""
	if newOptions(opts...).hostSchemaValidation {
		host = ir.SchemaHostAnthropic
	}
	plan, err := ir.PlanStrictRequest(req, ir.SchemaTargetJSONSchema, ir.StrictOptions{HostSchema: host})
	if err != nil {
		return ir.StrictRequestPlan{}, fmt.Errorf("anthropic: %w", err)
	}
	return plan, nil
}

// encodeRequestJSON marshals wire and splices the opaque schemas of source,
// the IR request wire was encoded from, back in byte for byte. The response
// format keeps its source bytes on both entries (N-SC-13); a function tool's
// schema keeps its source bytes only under the strict entry, where the plan
// may have rewritten it. With tools off, the default entry keeps the bytes
// json.Marshal has always written (spec/24 §13).
func encodeRequestJSON(wire *Request, source *ir.Request, strictTools bool) ([]byte, error) {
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
	// A function tool's InputSchema is the schema text to write (N-SC-13).
	// Native tools carry their whole declaration and have no schema of their own.
	if strictTools {
		if tools := rawField(root, "tools"); tools != nil {
			for i, tool := range wire.Tools {
				if len(tool.InputSchema) == 0 {
					continue
				}
				if i >= len(tools.items) {
					return nil, fmt.Errorf("anthropic: encoded tool schema not found")
				}
				node := rawField(tools.items[i], "input_schema")
				if node == nil {
					return nil, fmt.Errorf("anthropic: encoded tool schema not found")
				}
				replacements = append(replacements, replacement{node, tool.InputSchema})
			}
		}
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
	if len(replacements) == 0 {
		return data, nil
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].node.start < replacements[j].node.start })
	out := make([]byte, 0, len(data))
	pos := 0
	for _, r := range replacements {
		if r.node.start < pos || r.node.end > len(data) {
			return nil, fmt.Errorf("anthropic: overlapping schema splice")
		}
		out = append(out, data[pos:r.node.start]...)
		out = append(out, r.raw...)
		pos = r.node.end
	}
	return append(out, data[pos:]...), nil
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
