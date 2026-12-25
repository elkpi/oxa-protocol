package gemini

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type geminiFastCursor struct {
	raw []byte
	pos int
}

func (c *geminiFastCursor) take(ch byte) bool {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ch {
		return false
	}
	c.pos++
	return true
}

func (c *geminiFastCursor) stringValue() (string, bool) {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != '"' {
		return "", false
	}
	end, ok := geminiJSONStringEnd(c.raw, c.pos)
	if !ok {
		return "", false
	}
	body := c.raw[c.pos+1 : end-1]
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			return c.decodeEscapedString(end)
		}
	}
	c.pos = end
	return string(body), true
}

// keyValue reads a string token exactly like stringValue and returns the
// same decoded text, except that a member name the fast cursor compares
// against is returned as a string literal, so matching it allocates nothing.
// An escaped key still decodes to its text: "rol\u0065" is the member
// "role", exactly as encoding/json reads it.
func (c *geminiFastCursor) keyValue() (string, bool) {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	start := c.pos
	if start >= len(c.raw) || c.raw[start] != '"' {
		return "", false
	}
	end, ok := geminiJSONStringEnd(c.raw, start)
	if !ok {
		return "", false
	}
	body := c.raw[start+1 : end-1]
	plain := true
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			plain = false
			break
		}
	}
	if !plain {
		return c.decodeEscapedString(end)
	}
	c.pos = end
	if known, ok := knownFastKey(body); ok {
		return known, true
	}
	return string(body), true
}

// knownFastKey returns the member name of body when it is one the fast
// cursor compares against, so matching a key does not allocate.
func knownFastKey(body []byte) (string, bool) {
	switch len(body) {
	case 4:
		if string(body) == "text" {
			return "text", true
		}
		if string(body) == "role" {
			return "role", true
		}
	case 5:
		if string(body) == "index" {
			return "index", true
		}
		if string(body) == "parts" {
			return "parts", true
		}
	case 7:
		if string(body) == "content" {
			return "content", true
		}
	case 10:
		if string(body) == "candidates" {
			return "candidates", true
		}
		if string(body) == "responseId" {
			return "responseId", true
		}
	case 12:
		if string(body) == "finishReason" {
			return "finishReason", true
		}
		if string(body) == "modelVersion" {
			return "modelVersion", true
		}
	}
	return "", false
}

func (c *geminiFastCursor) decodeEscapedString(end int) (string, bool) {
	value, ok := ir.JSONStringValue(c.raw[c.pos:end])
	if !ok {
		return "", false
	}
	c.pos = end
	return value, true
}

func (c *geminiFastCursor) int64Value() (int64, bool) {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) {
		return 0, false
	}
	neg := false
	if c.raw[c.pos] == '-' {
		neg = true
		c.pos++
		if c.pos >= len(c.raw) {
			return 0, false
		}
	}
	if c.raw[c.pos] == '0' {
		c.pos++
		if c.pos < len(c.raw) && c.raw[c.pos] >= '0' && c.raw[c.pos] <= '9' {
			return 0, false
		}
		if neg {
			return 0, true
		}
		return 0, true
	}
	if c.raw[c.pos] < '1' || c.raw[c.pos] > '9' {
		return 0, false
	}
	var magnitude uint64
	for c.pos < len(c.raw) && c.raw[c.pos] >= '0' && c.raw[c.pos] <= '9' {
		digit := uint64(c.raw[c.pos] - '0')
		if magnitude > (^uint64(0)-digit)/10 {
			return 0, false
		}
		magnitude = magnitude*10 + digit
		c.pos++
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

func decodeSimpleGeminiResponse(raw []byte) (Response, bool, error) {
	c := geminiFastCursor{raw: raw}
	if !c.take('{') {
		return Response{}, false, nil
	}
	var response Response
	var seen uint8
	c.pos = geminiJSONSpace(raw, c.pos)
	if c.pos < len(raw) && raw[c.pos] == '}' {
		return Response{}, false, nil
	}
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return Response{}, false, nil
		}
		switch key {
		case "responseId":
			if seen&1 != 0 {
				return Response{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 1
			value, ok := c.stringValue()
			if !ok {
				return Response{}, false, nil
			}
			response.ResponseID = value
		case "modelVersion":
			if seen&2 != 0 {
				return Response{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 2
			value, ok := c.stringValue()
			if !ok {
				return Response{}, false, nil
			}
			response.ModelVersion = value
		case "candidates":
			if seen&4 != 0 {
				return Response{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 4
			candidates, ok, err := decodeSimpleGeminiCandidates(&c)
			if err != nil {
				return Response{}, false, err
			}
			if !ok {
				return Response{}, false, nil
			}
			response.Candidates = candidates
		default:
			return Response{}, false, nil
		}
		c.pos = geminiJSONSpace(raw, c.pos)
		if c.pos >= len(raw) {
			return Response{}, false, nil
		}
		switch raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
		default:
			return Response{}, false, nil
		}
		break
	}
	if geminiJSONSpace(raw, c.pos) != len(raw) {
		return Response{}, false, nil
	}
	return response, true, nil
}

func decodeSimpleGeminiCandidates(c *geminiFastCursor) ([]Candidate, bool, error) {
	if !c.take('[') {
		return nil, false, nil
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos < len(c.raw) && c.raw[c.pos] == ']' {
		c.pos++
		return []Candidate{}, true, nil
	}
	candidate, ok, err := decodeSimpleGeminiCandidate(c)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ']' {
		return nil, false, nil
	}
	c.pos++
	return []Candidate{candidate}, true, nil
}

func decodeSimpleGeminiCandidate(c *geminiFastCursor) (Candidate, bool, error) {
	if !c.take('{') {
		return Candidate{}, false, nil
	}
	var candidate Candidate
	var seen uint8
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return Candidate{}, false, nil
		}
		switch key {
		case "index":
			if seen&1 != 0 {
				return Candidate{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 1
			value, ok := c.int64Value()
			if !ok {
				return Candidate{}, false, nil
			}
			candidate.Index = value
		case "content":
			if seen&2 != 0 {
				return Candidate{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 2
			content, ok, err := decodeSimpleGeminiContent(c)
			if err != nil {
				return Candidate{}, false, err
			}
			if !ok {
				return Candidate{}, false, nil
			}
			candidate.Content = &content
		case "finishReason":
			if seen&4 != 0 {
				return Candidate{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 4
			value, ok := c.stringValue()
			if !ok {
				return Candidate{}, false, nil
			}
			candidate.FinishReason = value
		default:
			return Candidate{}, false, nil
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Candidate{}, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return candidate, true, nil
		default:
			return Candidate{}, false, nil
		}
	}
}

func decodeSimpleGeminiContent(c *geminiFastCursor) (Content, bool, error) {
	if !c.take('{') {
		return Content{}, false, nil
	}
	var content Content
	var seen uint8
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return Content{}, false, nil
		}
		switch key {
		case "role":
			if seen&1 != 0 {
				return Content{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 1
			value, ok := c.stringValue()
			if !ok {
				return Content{}, false, nil
			}
			content.Role = value
		case "parts":
			if seen&2 != 0 {
				return Content{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			seen |= 2
			parts, ok, err := decodeSimpleGeminiParts(c)
			if err != nil {
				return Content{}, false, err
			}
			if !ok {
				return Content{}, false, nil
			}
			content.Parts = parts
		default:
			return Content{}, false, nil
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Content{}, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return content, true, nil
		default:
			return Content{}, false, nil
		}
	}
}

func decodeSimpleGeminiParts(c *geminiFastCursor) ([]Part, bool, error) {
	if !c.take('[') {
		return nil, false, nil
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos < len(c.raw) && c.raw[c.pos] == ']' {
		c.pos++
		return []Part{}, true, nil
	}
	var parts []Part
	for {
		part, ok, err := decodeSimpleGeminiPart(c)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
		parts = append(parts, part)
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return nil, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case ']':
			c.pos++
			return parts, true, nil
		default:
			return nil, false, nil
		}
	}
}

func decodeSimpleGeminiPart(c *geminiFastCursor) (Part, bool, error) {
	if !c.take('{') {
		return Part{}, false, nil
	}
	var part Part
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return Part{}, false, nil
		}
		switch key {
		case "text":
			if part.Text != nil {
				return Part{}, false, fmt.Errorf("duplicate object key %q", key)
			}
			value, ok := c.stringValue()
			if !ok {
				return Part{}, false, nil
			}
			part.Text = &value
		default:
			return Part{}, false, nil
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Part{}, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return part, true, nil
		default:
			return Part{}, false, nil
		}
	}
}
