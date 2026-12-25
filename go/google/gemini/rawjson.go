package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func geminiJSONSpace(data []byte, pos int) int {
	for pos < len(data) {
		switch data[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func geminiJSONStringEnd(data []byte, pos int) (int, bool) {
	if pos >= len(data) || data[pos] != '"' {
		return 0, false
	}
	for index := pos + 1; index < len(data); index++ {
		switch data[index] {
		case '\\':
			index++
			if index >= len(data) {
				return 0, false
			}
		case '"':
			return index + 1, true
		}
	}
	return 0, false
}

func geminiJSONValueEnd(data []byte, pos int) (int, bool) {
	pos = geminiJSONSpace(data, pos)
	if pos >= len(data) {
		return 0, false
	}
	switch data[pos] {
	case '"':
		return geminiJSONStringEnd(data, pos)
	case '{', '[':
		depth := 0
		for index := pos; index < len(data); index++ {
			switch data[index] {
			case '"':
				end, ok := geminiJSONStringEnd(data, index)
				if !ok {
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
	case 't':
		if pos+4 <= len(data) && bytes.Equal(data[pos:pos+4], []byte("true")) {
			return pos + 4, true
		}
		return 0, false
	case 'f':
		if pos+5 <= len(data) && bytes.Equal(data[pos:pos+5], []byte("false")) {
			return pos + 5, true
		}
		return 0, false
	case 'n':
		if pos+4 <= len(data) && bytes.Equal(data[pos:pos+4], []byte("null")) {
			return pos + 4, true
		}
		return 0, false
	default:
		index := pos
		for index < len(data) {
			switch data[index] {
			case ',', ']', '}', ' ', '\t', '\r', '\n':
				goto done
			}
			index++
		}
	done:
		if index == pos {
			return 0, false
		}
		return index, true
	}
}

func geminiKeyMatches(data []byte, start, end int, target string) (bool, bool) {
	body := data[start+1 : end-1]
	simple := true
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			simple = false
			break
		}
	}
	if simple {
		if len(body) != len(target) {
			return false, true
		}
		for index := range body {
			if body[index] != target[index] {
				return false, true
			}
		}
		return true, true
	}
	var key string
	if err := json.Unmarshal(data[start:end], &key); err != nil {
		return false, false
	}
	return key == target, true
}

func geminiKeyKnown(data []byte, start, end int, known []string) (string, bool, bool) {
	body := data[start+1 : end-1]
	simple := true
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			simple = false
			break
		}
	}
	if simple {
		for _, candidate := range known {
			if len(candidate) != len(body) {
				continue
			}
			match := true
			for index := range body {
				if body[index] != candidate[index] {
					match = false
					break
				}
			}
			if match {
				return "", true, true
			}
		}
		return string(body), false, true
	}
	var key string
	if err := json.Unmarshal(data[start:end], &key); err != nil {
		return "", false, false
	}
	for _, candidate := range known {
		if key == candidate {
			return "", true, true
		}
	}
	return key, false, true
}

func captureExtra(data []byte, extra *map[string]json.RawMessage, known ...string) error {
	const invalid = "gemini: value must be a JSON object"
	pos := geminiJSONSpace(data, 0)
	if pos >= len(data) || data[pos] != '{' {
		return fmt.Errorf("%s", invalid)
	}
	pos = geminiJSONSpace(data, pos+1)
	var out map[string]json.RawMessage
	if pos < len(data) && data[pos] == '}' {
		*extra = nil
		return nil
	}
	for {
		pos = geminiJSONSpace(data, pos)
		if pos >= len(data) || data[pos] != '"' {
			return fmt.Errorf("%s", invalid)
		}
		keyStart := pos
		keyEnd, ok := geminiJSONStringEnd(data, pos)
		if !ok {
			return fmt.Errorf("%s", invalid)
		}
		pos = geminiJSONSpace(data, keyEnd)
		if pos >= len(data) || data[pos] != ':' {
			return fmt.Errorf("%s", invalid)
		}
		valueStart := geminiJSONSpace(data, pos+1)
		valueEnd, ok := geminiJSONValueEnd(data, valueStart)
		if !ok {
			return fmt.Errorf("%s", invalid)
		}
		key, isKnown, ok := geminiKeyKnown(data, keyStart, keyEnd, known)
		if !ok {
			return fmt.Errorf("%s", invalid)
		}
		if !isKnown {
			if out == nil {
				out = make(map[string]json.RawMessage)
			}
			out[key] = append(json.RawMessage(nil), data[valueStart:valueEnd]...)
		}
		pos = geminiJSONSpace(data, valueEnd)
		if pos >= len(data) {
			return fmt.Errorf("%s", invalid)
		}
		switch data[pos] {
		case ',':
			pos++
			continue
		case '}':
			*extra = out
			return nil
		default:
			return fmt.Errorf("%s", invalid)
		}
	}
}

func maskExtraCandidatesFast(raw []byte) ([]byte, bool) {
	pos := geminiJSONSpace(raw, 0)
	if pos >= len(raw) || raw[pos] != '{' {
		return nil, false
	}
	pos = geminiJSONSpace(raw, pos+1)
	var masked []byte
	if pos < len(raw) && raw[pos] == '}' {
		return raw, true
	}
	for {
		pos = geminiJSONSpace(raw, pos)
		if pos >= len(raw) || raw[pos] != '"' {
			return nil, false
		}
		keyStart := pos
		keyEnd, ok := geminiJSONStringEnd(raw, pos)
		if !ok {
			return nil, false
		}
		isCandidates, ok := geminiKeyMatches(raw, keyStart, keyEnd, "candidates")
		if !ok {
			return nil, false
		}
		pos = geminiJSONSpace(raw, keyEnd)
		if pos >= len(raw) || raw[pos] != ':' {
			return nil, false
		}
		valueStart := geminiJSONSpace(raw, pos+1)
		valueEnd, ok := geminiJSONValueEnd(raw, valueStart)
		if !ok {
			return nil, false
		}
		if isCandidates {
			if raw[valueStart] != '[' {
				return nil, false
			}
			itemPos := geminiJSONSpace(raw, valueStart+1)
			count := 0
			firstStart, firstEnd := 0, 0
			if itemPos >= len(raw) || raw[itemPos] != ']' {
				for {
					itemStart := geminiJSONSpace(raw, itemPos)
					itemEnd, ok := geminiJSONValueEnd(raw, itemStart)
					if !ok {
						return nil, false
					}
					if count == 0 {
						firstStart, firstEnd = itemStart, itemEnd
					}
					count++
					itemPos = geminiJSONSpace(raw, itemEnd)
					if itemPos >= len(raw) {
						return nil, false
					}
					if raw[itemPos] == ',' {
						itemPos++
						continue
					}
					if raw[itemPos] == ']' {
						break
					}
					return nil, false
				}
			}
			if count > 1 {
				// 边界扫描只定位候选。替换前必须验证原文，否则会掩盖被丢弃候选中的语法错误。
				if masked != nil || !json.Valid(raw) {
					return nil, false
				}
				buf := make([]byte, 0, len(raw))
				buf = append(buf, raw[:valueStart]...)
				buf = append(buf, '[')
				buf = append(buf, raw[firstStart:firstEnd]...)
				for index := 1; index < count; index++ {
					buf = append(buf, ',', '{', '}')
				}
				buf = append(buf, ']')
				buf = append(buf, raw[valueEnd:]...)
				masked = buf
			}
		}
		pos = geminiJSONSpace(raw, valueEnd)
		if pos >= len(raw) {
			return nil, false
		}
		if raw[pos] == ',' {
			pos++
			continue
		}
		if raw[pos] == '}' {
			if masked != nil {
				return masked, true
			}
			return raw, true
		}
		return nil, false
	}
}
