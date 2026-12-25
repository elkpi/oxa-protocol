package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type ContainerEntry struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type containerAnnotationPayload struct {
	Path []ContainerEntry `json:"path"`
}

// decodeToolItem recursively flattens a tool declaration or container.
type toolItemChild struct {
	raw  json.RawMessage
	node *rawJSONNode
}

type toolItemProbe struct {
	Type         string
	Name         string
	ServerLabel  string
	Description  string
	Parameters   json.RawMessage
	Strict       *bool
	Format       *CustomToolFormatWire
	DeferLoading *bool
	children     []toolItemChild
}

func rawJSONOptionalBoolNode(node *rawJSONNode) (*bool, bool) {
	if node == nil {
		return nil, false
	}
	switch node.kind {
	case 'n':
		return nil, true
	case 't':
		value := true
		return &value, true
	case 'f':
		value := false
		return &value, true
	}
	return nil, false
}

func toolItemFieldCaseVariant(name string) bool {
	switch name {
	case "type", "name", "server_label", "description", "parameters", "strict", "format", "defer_loading", "tools":
		return false
	}
	switch strings.ToLower(name) {
	case "type", "name", "server_label", "description", "parameters", "strict", "format", "defer_loading", "tools":
		return true
	}
	return false
}

func probeToolItemNode(raw []byte, node *rawJSONNode) (toolItemProbe, bool) {
	if node == nil || node.kind != '{' {
		return toolItemProbe{}, false
	}
	var probe toolItemProbe
	for _, field := range node.fields {
		value := field.value
		if value == nil {
			return toolItemProbe{}, false
		}
		switch field.name {
		case "type":
			if value.kind != '"' {
				return toolItemProbe{}, false
			}
			probe.Type = value.text
		case "name":
			if value.kind != '"' {
				return toolItemProbe{}, false
			}
			probe.Name = value.text
		case "server_label":
			if value.kind != '"' {
				return toolItemProbe{}, false
			}
			probe.ServerLabel = value.text
		case "description":
			if value.kind != '"' {
				return toolItemProbe{}, false
			}
			probe.Description = value.text
		case "parameters":
			probe.Parameters = append(json.RawMessage(nil), raw[value.start:value.end]...)
		case "strict":
			strict, ok := rawJSONOptionalBoolNode(value)
			if !ok {
				return toolItemProbe{}, false
			}
			probe.Strict = strict
		case "format":
			if value.kind == 'n' {
				continue
			}
			if value.kind != '{' {
				return toolItemProbe{}, false
			}
			var format CustomToolFormatWire
			if err := json.Unmarshal(raw[value.start:value.end], &format); err != nil {
				return toolItemProbe{}, false
			}
			probe.Format = &format
		case "defer_loading":
			deferLoading, ok := rawJSONOptionalBoolNode(value)
			if !ok {
				return toolItemProbe{}, false
			}
			probe.DeferLoading = deferLoading
		case "tools":
			if value.kind == 'n' {
				continue
			}
			if value.kind != '[' {
				return toolItemProbe{}, false
			}
			children := make([]toolItemChild, len(value.items))
			for index, child := range value.items {
				if child == nil {
					return toolItemProbe{}, false
				}
				children[index] = toolItemChild{raw: raw[child.start:child.end], node: child}
			}
			probe.children = children
		default:
			if toolItemFieldCaseVariant(field.name) {
				return toolItemProbe{}, false
			}
		}
	}
	return probe, true
}

func decodeToolItem(raw json.RawMessage, pathStack []ContainerEntry, prefix, path string, seenNames map[string]bool) ([]ir.Tool, []ir.Loss, error) {
	root, err := parseRawJSON(raw)
	if err != nil || root == nil || root.kind != '{' {
		return decodeToolItemLegacy(raw, pathStack, prefix, path, seenNames)
	}
	return decodeToolItemNode(raw, raw, root, pathStack, prefix, path, seenNames)
}

func decodeToolItemNode(rootRaw []byte, raw json.RawMessage, node *rawJSONNode, pathStack []ContainerEntry, prefix, path string, seenNames map[string]bool) ([]ir.Tool, []ir.Loss, error) {
	probe, ok := probeToolItemNode(rootRaw, node)
	if !ok {
		return decodeToolItemLegacy(raw, pathStack, prefix, path, seenNames)
	}
	if probe.Type == ToolTypeNamespace || probe.Type == ToolTypeToolbox {
		if probe.Name == "" || strings.HasPrefix(probe.Name, ".") || strings.HasSuffix(probe.Name, ".") || strings.Contains(probe.Name, "..") {
			return nil, nil, fmt.Errorf("responses: %s: invalid %s name %q", path, probe.Type, probe.Name)
		}
		if len(probe.children) == 0 {
			return nil, nil, fmt.Errorf("responses: %s: %s requires non-empty tools array", path, probe.Type)
		}
		entry := ContainerEntry{Type: probe.Type, Name: probe.Name, Description: probe.Description}
		childPrefix := entry.Name
		if prefix != "" {
			childPrefix = prefix + "." + entry.Name
		}
		stack := append(pathStack, entry)
		var tools []ir.Tool
		var losses []ir.Loss
		for idx, child := range probe.children {
			childPath := fmt.Sprintf("%s.tools[%d]", path, idx)
			childTools, childLosses, err := decodeToolItemNode(rootRaw, child.raw, child.node, stack, childPrefix, childPath, seenNames)
			if err != nil {
				return nil, nil, err
			}
			tools = append(tools, childTools...)
			losses = append(losses, childLosses...)
		}
		return tools, losses, nil
	}

	hasDeferLoading := probe.DeferLoading != nil && *probe.DeferLoading
	var child ir.Tool
	var losses []ir.Loss
	switch probe.Type {
	case ToolTypeApplyPatch:
		child = ir.Tool{Type: ir.ToolTypeApplyPatch}
	case ToolTypeCustom:
		if probe.Name == "" {
			return nil, nil, fmt.Errorf("responses: %s: custom tool name is required", path)
		}
		finalName := probe.Name
		if prefix != "" && !strings.HasPrefix(finalName, prefix+".") {
			finalName = prefix + "." + finalName
		}
		if seenNames[finalName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", finalName)
		}
		seenNames[finalName] = true
		format, formatLosses, err := decodeCustomFormat(probe.Format, path+".format")
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, formatLosses...)
		if len(formatLosses) > 0 {
			return nil, losses, nil
		}
		child = ir.Tool{
			Type:        ir.ToolTypeCustom,
			Name:        finalName,
			Description: probe.Description,
			Format:      format,
		}
	case ToolTypeFunction, "":
		if probe.Name == "" {
			return nil, nil, fmt.Errorf("responses: %s: function tool name is required", path)
		}
		finalName := probe.Name
		if prefix != "" && !strings.HasPrefix(finalName, prefix+".") {
			finalName = prefix + "." + finalName
		}
		if seenNames[finalName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", finalName)
		}
		seenNames[finalName] = true
		child = ir.Tool{
			Type:        ir.ToolTypeFunction,
			Name:        finalName,
			Description: probe.Description,
			InputSchema: probe.Parameters,
			Strict:      probe.Strict,
		}
	default:
		isNative := probe.Name != "" || probe.ServerLabel != "" || isKnownOpenAINativeType(probe.Type)
		if !isNative {
			losses = append(losses, loss(
				path, "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses tool type %q has no IR equivalent", probe.Type),
			))
			return nil, losses, nil
		}
		toolName := probe.Name
		if toolName == "" {
			toolName = probe.ServerLabel
		}
		if toolName == "" {
			toolName = probe.Type
		}
		if seenNames[toolName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", toolName)
		}
		seenNames[toolName] = true
		defStr := string(raw)
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, raw); err == nil {
			defStr = compacted.String()
		}
		child = ir.Tool{
			Type:       ir.ToolTypeNative,
			Name:       toolName,
			Source:     ir.NativeSourceOpenAI,
			Definition: defStr,
		}
	}
	if child.Type != ir.ToolTypeNative && child.Type != ir.ToolTypeApplyPatch {
		if len(pathStack) > 0 {
			valObj := containerAnnotationPayload{Path: pathStack}
			valBytes, _ := json.Marshal(valObj)
			child.Native = append(child.Native, ir.NativeAnnotation{
				Source: ir.NativeSourceOpenAI,
				Kind:   ir.NativeKindContainer,
				Value:  string(valBytes),
				Omission: &ir.NativeOmission{
					Field:  "type",
					Reason: ir.LossDegraded,
					Detail: "tool container grouping was flattened into dotted tool names",
				},
			})
		}
		if hasDeferLoading {
			child.Native = append(child.Native, ir.NativeAnnotation{
				Source: ir.NativeSourceOpenAI,
				Kind:   ir.NativeKindDeferLoading,
				Value:  "true",
				Omission: &ir.NativeOmission{
					Field:  "defer_loading",
					Reason: ir.LossDegraded,
					Detail: ir.DeferLoadingLossDetail,
				},
			})
		}
	}
	return []ir.Tool{child}, losses, nil
}

func decodeToolItemLegacy(raw json.RawMessage, pathStack []ContainerEntry, prefix, path string, seenNames map[string]bool) ([]ir.Tool, []ir.Loss, error) {
	var probe struct {
		Type         string                `json:"type"`
		Name         string                `json:"name"`
		ServerLabel  string                `json:"server_label"`
		Description  string                `json:"description"`
		Parameters   json.RawMessage       `json:"parameters"`
		Strict       *bool                 `json:"strict"`
		Format       *CustomToolFormatWire `json:"format"`
		DeferLoading *bool                 `json:"defer_loading"`
		Tools        []json.RawMessage     `json:"tools"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, nil, fmt.Errorf("responses: %s: invalid JSON object: %w", path, err)
	}

	if probe.Type == ToolTypeNamespace || probe.Type == ToolTypeToolbox {
		if probe.Name == "" || strings.HasPrefix(probe.Name, ".") || strings.HasSuffix(probe.Name, ".") || strings.Contains(probe.Name, "..") {
			return nil, nil, fmt.Errorf("responses: %s: invalid %s name %q", path, probe.Type, probe.Name)
		}
		if len(probe.Tools) == 0 {
			return nil, nil, fmt.Errorf("responses: %s: %s requires non-empty tools array", path, probe.Type)
		}
		entry := ContainerEntry{Type: probe.Type, Name: probe.Name, Description: probe.Description}
		childPrefix := entry.Name
		if prefix != "" {
			childPrefix = prefix + "." + entry.Name
		}
		stack := append(pathStack, entry)

		var tools []ir.Tool
		var losses []ir.Loss
		for idx, childRaw := range probe.Tools {
			childPath := fmt.Sprintf("%s.tools[%d]", path, idx)
			childTools, childLosses, err := decodeToolItemLegacy(childRaw, stack, childPrefix, childPath, seenNames)
			if err != nil {
				return nil, nil, err
			}
			tools = append(tools, childTools...)
			losses = append(losses, childLosses...)
		}
		return tools, losses, nil
	}

	// probe already validates defer_loading's JSON type while decoding.
	hasDeferLoading := probe.DeferLoading != nil && *probe.DeferLoading

	var child ir.Tool
	var losses []ir.Loss

	switch probe.Type {
	case ToolTypeApplyPatch:
		child = ir.Tool{Type: ir.ToolTypeApplyPatch}
	case ToolTypeCustom:
		if probe.Name == "" {
			return nil, nil, fmt.Errorf("responses: %s: custom tool name is required", path)
		}
		finalName := probe.Name
		if prefix != "" && !strings.HasPrefix(finalName, prefix+".") {
			finalName = prefix + "." + finalName
		}
		if seenNames[finalName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", finalName)
		}
		seenNames[finalName] = true

		format, formatLosses, err := decodeCustomFormat(probe.Format, path+".format")
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, formatLosses...)
		if len(formatLosses) > 0 {
			return nil, losses, nil
		}
		child = ir.Tool{
			Type:        ir.ToolTypeCustom,
			Name:        finalName,
			Description: probe.Description,
			Format:      format,
		}
	case ToolTypeFunction, "":
		if probe.Name == "" {
			return nil, nil, fmt.Errorf("responses: %s: function tool name is required", path)
		}
		finalName := probe.Name
		if prefix != "" && !strings.HasPrefix(finalName, prefix+".") {
			finalName = prefix + "." + finalName
		}
		if seenNames[finalName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", finalName)
		}
		seenNames[finalName] = true

		child = ir.Tool{
			Type:        ir.ToolTypeFunction,
			Name:        finalName,
			Description: probe.Description,
			InputSchema: probe.Parameters,
			Strict:      probe.Strict,
		}
	default:
		// Check whether this is a native tool or an unsupported tool
		isNative := probe.Name != "" || probe.ServerLabel != "" || isKnownOpenAINativeType(probe.Type)
		if !isNative {
			losses = append(losses, loss(
				path, "type", ir.LossUnsupportedSemantic,
				fmt.Sprintf("Responses tool type %q has no IR equivalent", probe.Type),
			))
			return nil, losses, nil
		}

		toolName := probe.Name
		if toolName == "" {
			toolName = probe.ServerLabel
		}
		if toolName == "" {
			toolName = probe.Type
		}
		if seenNames[toolName] {
			return nil, nil, fmt.Errorf("responses: duplicate tool name %q", toolName)
		}
		seenNames[toolName] = true

		defStr := string(raw)
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, raw); err == nil {
			defStr = compacted.String()
		}

		child = ir.Tool{
			Type:       ir.ToolTypeNative,
			Name:       toolName,
			Source:     ir.NativeSourceOpenAI,
			Definition: defStr,
		}
	}

	if child.Type != ir.ToolTypeNative && child.Type != ir.ToolTypeApplyPatch {
		if len(pathStack) > 0 {
			valObj := containerAnnotationPayload{Path: pathStack}
			valBytes, _ := json.Marshal(valObj)
			child.Native = append(child.Native, ir.NativeAnnotation{
				Source: ir.NativeSourceOpenAI,
				Kind:   ir.NativeKindContainer,
				Value:  string(valBytes),
				Omission: &ir.NativeOmission{
					Field:  "type",
					Reason: ir.LossDegraded,
					Detail: "tool container grouping was flattened into dotted tool names",
				},
			})
		}
		if hasDeferLoading {
			child.Native = append(child.Native, ir.NativeAnnotation{
				Source: ir.NativeSourceOpenAI,
				Kind:   ir.NativeKindDeferLoading,
				Value:  "true",
				Omission: &ir.NativeOmission{
					Field:  "defer_loading",
					Reason: ir.LossDegraded,
					Detail: ir.DeferLoadingLossDetail,
				},
			})
		}
	}

	return []ir.Tool{child}, losses, nil
}

func parseContainerPath(tool ir.Tool) []ContainerEntry {
	for _, ann := range tool.Native {
		if ann.Source == ir.NativeSourceOpenAI && ann.Kind == ir.NativeKindContainer {
			var payload containerAnnotationPayload
			if err := json.Unmarshal([]byte(ann.Value), &payload); err == nil && len(payload.Path) > 0 {
				return payload.Path
			}
			// Legacy string value
			var single string
			if err := json.Unmarshal([]byte(ann.Value), &single); err == nil && single != "" {
				dotIdx := strings.Index(tool.Name, ".")
				name := tool.Name
				if dotIdx > 0 {
					name = tool.Name[:dotIdx]
				}
				return []ContainerEntry{{Type: single, Name: name}}
			}
		}
	}
	return nil
}

type toolContainerMeta struct {
	path []ContainerEntry
}

// prepareToolContainerMeta parses each tool's container path once for the
// encode pass so recursive grouping never re-decodes the same annotation.
func prepareToolContainerMeta(tools []ir.Tool) []toolContainerMeta {
	metas := make([]toolContainerMeta, len(tools))
	var cache map[string][]ContainerEntry
	for i := range tools {
		for _, ann := range tools[i].Native {
			if ann.Source != ir.NativeSourceOpenAI || ann.Kind != ir.NativeKindContainer {
				continue
			}
			trimmed := strings.TrimSpace(ann.Value)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				if cache == nil {
					cache = make(map[string][]ContainerEntry)
				}
				if cached, ok := cache[ann.Value]; ok {
					metas[i].path = cached
				} else {
					metas[i].path = parseContainerPath(tools[i])
					cache[ann.Value] = metas[i].path
				}
			} else {
				metas[i].path = parseContainerPath(tools[i])
			}
			break
		}
	}
	return metas
}

// containerChild renders one tool as a flat child declaration inside a
// container; the wire name keeps the segment the container chain removes,
// falling back to the last dotted segment (N-R-15).
func containerChild(subTool ir.Tool, prefix string) (json.RawMessage, error) {
	strippedName := subTool.Name
	if rest, ok := strings.CutPrefix(strippedName, prefix); ok {
		strippedName = rest
	} else if dotIdx := strings.LastIndex(strippedName, "."); dotIdx >= 0 {
		strippedName = strippedName[dotIdx+1:]
	}
	subDef := ToolDef{
		Type:        ToolTypeFunction,
		Name:        strippedName,
		Description: subTool.Description,
		Parameters:  subTool.InputSchema,
		Strict:      subTool.Strict,
	}
	if subTool.Type == ir.ToolTypeCustom {
		subDef.Type = ToolTypeCustom
		subDef.Parameters = nil
		subDef.Format = encodeCustomFormat(subTool.Format)
	}
	for _, ann := range subTool.Native {
		if ann.Kind == ir.NativeKindDeferLoading && ann.Value == "true" {
			t := true
			subDef.DeferLoading = &t
		}
	}
	return json.Marshal(subDef)
}

// buildNestedContainer builds the container ToolDef for the tools that share
// pathStack[depth]. Grouping compares whole path entries, never the name
// alone: a tool whose path ends at this level renders as a direct child of
// it, and tools sharing the next entry recurse into a nested container built
// from their full path. Every tool renders exactly once, in encounter order
// (N-R-15).
func appendJSONSafeString(dst []byte, value string) []byte {
	safe := true
	for index := 0; index < len(value); index++ {
		b := value[index]
		if b < 0x20 || b >= 0x80 || b == '"' || b == '\\' || b == '<' || b == '>' || b == '&' {
			safe = false
			break
		}
	}
	if safe {
		dst = append(dst, '"')
		dst = append(dst, value...)
		return append(dst, '"')
	}
	encoded, _ := json.Marshal(value)
	return append(dst, encoded...)
}

func appendContainerJSON(def ToolDef) []byte {
	buf := make([]byte, 0, len(def.Type)+len(def.Name)+len(def.Description)+32)
	buf = append(buf, `{"type":`...)
	buf = appendJSONSafeString(buf, def.Type)
	if def.Name != "" {
		buf = append(buf, `,"name":`...)
		buf = appendJSONSafeString(buf, def.Name)
	}
	if def.Description != "" {
		buf = append(buf, `,"description":`...)
		buf = appendJSONSafeString(buf, def.Description)
	}
	if len(def.Tools) > 0 {
		buf = append(buf, `,"tools":[`...)
		for index, raw := range def.Tools {
			if index > 0 {
				buf = append(buf, ',')
			}
			buf = append(buf, raw...)
		}
		buf = append(buf, ']')
	}
	return append(buf, '}')
}

func buildNestedContainer(pathStack []ContainerEntry, prefix string, tools []ir.Tool, metas []toolContainerMeta, depth int) (ToolDef, []byte, error) {
	if depth >= len(pathStack) {
		return ToolDef{}, nil, fmt.Errorf("empty pathStack")
	}
	curr := pathStack[depth]
	var childRaw []json.RawMessage
	k := 0
	for k < len(tools) {
		subPath := metas[k].path
		if len(subPath) <= depth+1 {
			b, err := containerChild(tools[k], prefix)
			if err != nil {
				return ToolDef{}, nil, err
			}
			childRaw = append(childRaw, b)
			k++
			continue
		}
		nextEntry := subPath[depth+1]
		m := k
		for m < len(tools) {
			p := metas[m].path
			if len(p) <= depth+1 || p[depth+1] != nextEntry {
				break
			}
			m++
		}
		nextPrefix := prefix + nextEntry.Name + "."
		_, nestedJSON, err := buildNestedContainer(subPath, nextPrefix, tools[k:m], metas[k:m], depth+1)
		if err != nil {
			return ToolDef{}, nil, err
		}
		childRaw = append(childRaw, json.RawMessage(nestedJSON))
		k = m
	}

	def := ToolDef{
		Type:        curr.Type,
		Name:        curr.Name,
		Description: curr.Description,
		Tools:       childRaw,
	}
	return def, appendContainerJSON(def), nil
}

// encodeGroupedTools groups flat IR tools back into wire ToolDef structures.
func encodeGroupedTools(tools []ir.Tool) ([]ToolDef, []ir.Loss, error) {
	if len(tools) == 0 {
		return nil, nil, nil
	}

	var out []ToolDef
	var losses []ir.Loss
	metas := prepareToolContainerMeta(tools)

	i := 0
	for i < len(tools) {
		tool := tools[i]
		if tool.Type == ir.ToolTypeNative {
			if tool.Source == ir.NativeSourceOpenAI {
				out = append(out, ToolDef{
					Type:          tool.Name,
					RawDefinition: tool.Definition,
				})
			} else {
				losses = append(losses, ir.NativeToolLoss(tool, fmt.Sprintf("tools[%d]", i)))
			}
			i++
			continue
		}

		if tool.Type == ir.ToolTypeApplyPatch {
			out = append(out, ToolDef{Type: ToolTypeApplyPatch})
			i++
			continue
		}

		cPath := metas[i].path
		if len(cPath) > 0 {
			root := cPath[0]
			j := i
			for j < len(tools) {
				subTool := tools[j]
				if subTool.Type == ir.ToolTypeNative || subTool.Type == ir.ToolTypeApplyPatch {
					break
				}
				p := metas[j].path
				if len(p) == 0 || p[0] != root {
					break
				}
				j++
			}
			cDef, _, err := buildNestedContainer(rootAndDesc(root, cPath), root.Name+".", tools[i:j], metas[i:j], 0)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, cDef)
			i = j
			continue
		}

		dotIdx := strings.Index(tool.Name, ".")
		if dotIdx > 0 {
			prefix := tool.Name[:dotIdx]
			var childRaw []json.RawMessage
			j := i
			for j < len(tools) {
				subTool := tools[j]
				if subTool.Type == ir.ToolTypeNative || subTool.Type == ir.ToolTypeApplyPatch {
					break
				}
				if !strings.HasPrefix(subTool.Name, prefix+".") {
					break
				}
				strippedName := strings.TrimPrefix(subTool.Name, prefix+".")
				subDef := ToolDef{
					Type:        ToolTypeFunction,
					Name:        strippedName,
					Description: subTool.Description,
					Parameters:  subTool.InputSchema,
					Strict:      subTool.Strict,
				}
				if subTool.Type == ir.ToolTypeCustom {
					subDef.Type = ToolTypeCustom
					subDef.Parameters = nil
					subDef.Format = encodeCustomFormat(subTool.Format)
				}
				for _, ann := range subTool.Native {
					if ann.Kind == ir.NativeKindDeferLoading && ann.Value == "true" {
						t := true
						subDef.DeferLoading = &t
					}
				}
				b, err := json.Marshal(subDef)
				if err != nil {
					return nil, nil, err
				}
				childRaw = append(childRaw, b)
				j++
			}
			out = append(out, ToolDef{
				Type:  ToolTypeNamespace,
				Name:  prefix,
				Tools: childRaw,
			})
			i = j
			continue
		}

		// Standalone tool
		tDef := ToolDef{
			Type:        ToolTypeFunction,
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.InputSchema,
			Strict:      tool.Strict,
		}
		if tool.Type == ir.ToolTypeCustom {
			tDef.Type = ToolTypeCustom
			tDef.Parameters = nil
			tDef.Format = encodeCustomFormat(tool.Format)
		}
		for _, ann := range tool.Native {
			if ann.Kind == ir.NativeKindDeferLoading && ann.Value == "true" {
				t := true
				tDef.DeferLoading = &t
			}
		}
		out = append(out, tDef)
		i++
	}

	return out, losses, nil
}

func rootAndDesc(root ContainerEntry, path []ContainerEntry) []ContainerEntry {
	res := make([]ContainerEntry, len(path))
	copy(res, path)
	if res[0].Description == "" && root.Description != "" {
		res[0].Description = root.Description
	}
	return res
}
