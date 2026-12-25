package responses

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func decodeWebSearchCall(id, status string, action json.RawMessage, extra map[string]json.RawMessage, path string) (ir.WebSearchCallBlock, []ir.Loss, error) {
	action, losses, err := ir.InspectWebSearchCall(id, status, action, path+".action")
	if err != nil {
		return ir.WebSearchCallBlock{}, nil, fmt.Errorf("responses: %s: %w", path, err)
	}
	if err := ir.ValidateWebSearchExtra(extra); err != nil {
		return ir.WebSearchCallBlock{}, nil, err
	}
	return ir.WebSearchCallBlock{ID: id, Status: status, Action: action, Extra: extra}, losses, nil
}

func webSearchExtra(data []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for _, key := range []string{"type", "id", "status", "action"} {
		delete(fields, key)
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return fields, nil
}

func mergeWebSearchExtra(encoded []byte, extra map[string]json.RawMessage) ([]byte, error) {
	if err := ir.ValidateWebSearchExtra(extra); err != nil {
		return nil, err
	}
	if len(extra) == 0 {
		return encoded, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	for key, value := range extra {
		fields[key] = value
	}
	return json.Marshal(fields)
}

func (item *InputItem) UnmarshalJSON(data []byte) error {
	var header struct {
		Type   string          `json:"type"`
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Action json.RawMessage `json:"action"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Type == ItemTypeWebSearchCall {
		extra, err := webSearchExtra(data)
		if err != nil {
			return err
		}
		*item = InputItem{Type: header.Type, ID: header.ID, Status: header.Status, Action: header.Action, Extra: extra}
		return nil
	}
	type alias InputItem
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*item = InputItem(decoded)
	if header.Type == ItemTypeReasoning {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if raw, ok := fields["content"]; ok {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && string(trimmed) != "null" {
				var parts []OutputContent
				if err := json.Unmarshal(trimmed, &parts); err != nil {
					return fmt.Errorf("responses: reasoning content must be an array: %w", err)
				}
				item.Content = parts
			}
		}
	}
	if header.Type == ItemTypeAdditionalTools {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		for key, value := range fields {
			switch key {
			case "type", "role", "id", "tools":
			default:
				if item.Extra == nil {
					item.Extra = map[string]json.RawMessage{}
				}
				item.Extra[key] = value
			}
		}
	}
	return nil
}

func (item InputItem) MarshalJSON() ([]byte, error) {
	type alias InputItem
	encoded, err := json.Marshal(alias(item))
	if err == nil && item.Type == ItemTypeAdditionalTools {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &fields); err != nil {
			return nil, err
		}
		tools, err := json.Marshal(item.Tools)
		if err != nil {
			return nil, err
		}
		fields["tools"] = tools
		for key, value := range item.Extra {
			switch key {
			case "type", "role", "id", "tools":
				return nil, fmt.Errorf("responses: additional_tools extra conflicts with %s", key)
			}
			fields[key] = value
		}
		return json.Marshal(fields)
	}
	if err != nil || item.Type != ItemTypeWebSearchCall {
		return encoded, err
	}
	return mergeWebSearchExtra(encoded, item.Extra)
}

func outputItemJSONType(data []byte) (string, bool) {
	pos := 0
	skipRawJSONSpace(data, &pos)
	if pos >= len(data) || data[pos] != '{' {
		return "", false
	}
	pos++
	itemType := ""
	found := false
	for {
		skipRawJSONSpace(data, &pos)
		if pos >= len(data) {
			return "", false
		}
		if data[pos] == '}' {
			return itemType, true
		}
		if data[pos] != '"' {
			return "", false
		}
		keyStart := pos
		keyEnd := scanRawJSONString(data, pos)
		if keyEnd < 0 {
			return "", false
		}
		key := data[keyStart+1 : keyEnd-1]
		for _, b := range key {
			if (b >= 'A' && b <= 'Z') || b == '\\' || b < 0x20 || b >= 0x80 {
				return "", false
			}
		}
		pos = keyEnd
		skipRawJSONSpace(data, &pos)
		if pos >= len(data) || data[pos] != ':' {
			return "", false
		}
		valueStart := pos + 1
		skipRawJSONSpace(data, &valueStart)
		valueEnd, ok := scanRawJSONValueEnd(data, valueStart)
		if !ok {
			return "", false
		}
		if len(key) == 4 && key[0] == 't' && key[1] == 'y' && key[2] == 'p' && key[3] == 'e' {
			if found || valueStart >= len(data) || data[valueStart] != '"' {
				return "", false
			}
			body := data[valueStart+1 : valueEnd-1]
			for _, b := range body {
				if b == '\\' || b < 0x20 || b >= 0x80 {
					return "", false
				}
			}
			itemType = string(body)
			found = true
		}
		pos = valueEnd
		skipRawJSONSpace(data, &pos)
		if pos >= len(data) {
			return "", false
		}
		switch data[pos] {
		case ',':
			pos++
			skipRawJSONSpace(data, &pos)
			if pos < len(data) && data[pos] == '}' {
				return "", false
			}
		case '}':
			return itemType, true
		default:
			return "", false
		}
	}
}

func scanRawJSONValueEnd(data []byte, start int) (int, bool) {
	if start >= len(data) {
		return 0, false
	}
	switch data[start] {
	case '"':
		end := scanRawJSONString(data, start)
		if end < 0 {
			return 0, false
		}
		return end, true
	case '{', '[':
		depth := 0
		for index := start; index < len(data); index++ {
			switch data[index] {
			case '"':
				end := scanRawJSONString(data, index)
				if end < 0 {
					return 0, false
				}
				index = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return index + 1, true
				}
				if depth < 0 {
					return 0, false
				}
			}
		}
		return 0, false
	default:
		index := start
		for index < len(data) {
			switch data[index] {
			case ',', ']', '}', ' ', '\t', '\r', '\n':
				if index == start {
					return 0, false
				}
				return index, true
			}
			index++
		}
		if index == start {
			return 0, false
		}
		return index, true
	}
}

func (item *OutputItem) UnmarshalJSON(data []byte) error {
	if itemType, ok := outputItemJSONType(data); ok && itemType != ItemTypeWebSearchCall {
		type alias OutputItem
		var decoded alias
		if err := json.Unmarshal(data, &decoded); err != nil {
			return err
		}
		*item = OutputItem(decoded)
		return nil
	}
	var header struct {
		Type   string          `json:"type"`
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Action json.RawMessage `json:"action"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Type == ItemTypeWebSearchCall {
		extra, err := webSearchExtra(data)
		if err != nil {
			return err
		}
		*item = OutputItem{Type: header.Type, ID: header.ID, Status: header.Status, Action: header.Action, Extra: extra}
		return nil
	}
	type alias OutputItem
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*item = OutputItem(decoded)
	return nil
}

func (item OutputItem) MarshalJSON() ([]byte, error) {
	type alias OutputItem
	encoded, err := json.Marshal(alias(item))
	if err != nil || item.Type != ItemTypeWebSearchCall {
		return encoded, err
	}
	return mergeWebSearchExtra(encoded, item.Extra)
}

func encodeWebSearchCall(block ir.WebSearchCallBlock, path string) (InputItem, error) {
	if err := ir.ValidateWebSearchExtra(block.Extra); err != nil {
		return InputItem{}, err
	}
	action, _, err := ir.InspectWebSearchCall(block.ID, block.Status, block.Action, path+".action")
	if err != nil {
		return InputItem{}, fmt.Errorf("responses: %s: %w", path, err)
	}
	return InputItem{Type: ItemTypeWebSearchCall, ID: block.ID, Status: block.Status, Action: action, Extra: block.Extra}, nil
}
