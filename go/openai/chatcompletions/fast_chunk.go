package chatcompletions

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type chatFastCursor struct {
	raw []byte
	pos int
}

func (c *chatFastCursor) take(ch byte) bool {
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ch {
		return false
	}
	c.pos++
	return true
}

func skipFastJSONSpace(raw []byte, pos int) int {
	for pos < len(raw) {
		switch raw[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			return pos
		}
	}
	return pos
}

// fastStringEnd returns the index just past the string token at raw[pos].
// Stream events carry long text values, which the word-at-a-time scan reads
// faster than the byte loop the raw parsers use for short member names.
func fastStringEnd(raw []byte, pos int) int {
	if end, ok := ir.JSONStringEnd(raw, pos); ok {
		return end
	}
	return -1
}

func (c *chatFastCursor) stringValue() (string, bool) {
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != '"' {
		return "", false
	}
	end := fastStringEnd(c.raw, c.pos)
	if end < 0 {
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
// same decoded text, except that a member name the fast cursors compare
// against is returned as a string literal, so matching it allocates nothing.
// An escaped key still decodes to its text: "cont\u0065nt" is the member
// "content", exactly as encoding/json reads it.
func (c *chatFastCursor) keyValue() (string, bool) {
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	start := c.pos
	if start >= len(c.raw) || c.raw[start] != '"' {
		return "", false
	}
	end := fastStringEnd(c.raw, start)
	if end < 0 {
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
	// switch on the bytes compares against literals without allocating.
	switch len(body) {
	case 2:
		switch string(body) {
		case "id":
			return "id", true
		}
	case 4:
		switch string(body) {
		case "role":
			return "role", true
		}
	case 5:
		switch string(body) {
		case "index":
			return "index", true
		case "model":
			return "model", true
		case "delta":
			return "delta", true
		}
	case 6:
		switch string(body) {
		case "object":
			return "object", true
		}
	case 7:
		switch string(body) {
		case "created":
			return "created", true
		case "choices":
			return "choices", true
		case "content":
			return "content", true
		}
	case 13:
		switch string(body) {
		case "finish_reason":
			return "finish_reason", true
		}
	case 17:
		switch string(body) {
		case "reasoning_content":
			return "reasoning_content", true
		}
	}
	return string(body), true
}

// duplicateKeyChoiceDelta reports a repeated member name only when the document is valid JSON.
// A document that is both malformed and repetitive must take the fallback so
// it reports malformed JSON, matching main's error precedence.
func (c *chatFastCursor) duplicateKeyChoiceDelta(key string) (ChoiceDelta, bool, error) {
	if json.Valid(c.raw) {
		return ChoiceDelta{}, false, fmt.Errorf("duplicate object key %q", key)
	}
	return ChoiceDelta{}, false, nil
}

// duplicateKeyChunk reports a repeated member name only when the document is valid JSON.
// A document that is both malformed and repetitive must take the fallback so
// it reports malformed JSON, matching main's error precedence.
func (c *chatFastCursor) duplicateKeyChunk(key string) (Chunk, bool, error) {
	if json.Valid(c.raw) {
		return Chunk{}, false, fmt.Errorf("duplicate object key %q", key)
	}
	return Chunk{}, false, nil
}

// duplicateKeyDeltaPayload reports a repeated member name only when the document is valid JSON.
// A document that is both malformed and repetitive must take the fallback so
// it reports malformed JSON, matching main's error precedence.
func (c *chatFastCursor) duplicateKeyDeltaPayload(key string) (DeltaPayload, bool, error) {
	if json.Valid(c.raw) {
		return DeltaPayload{}, false, fmt.Errorf("duplicate object key %q", key)
	}
	return DeltaPayload{}, false, nil
}

func (c *chatFastCursor) decodeEscapedString(end int) (string, bool) {
	value, ok := ir.JSONStringValue(c.raw[c.pos:end])
	if !ok {
		return "", false
	}
	c.pos = end
	return value, true
}

func (c *chatFastCursor) int64Value() (int64, bool) {
	c.pos = skipFastJSONSpace(c.raw, c.pos)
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

func decodeSimpleTextChunkRaw(raw []byte) (Chunk, bool, error) {
	c := chatFastCursor{raw: raw}
	if !c.take('{') {
		return Chunk{}, false, nil
	}
	var chunk Chunk
	var seen uint8
	c.pos = skipFastJSONSpace(raw, c.pos)
	if c.pos < len(raw) && raw[c.pos] == '}' {
		return Chunk{}, false, nil
	}
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return Chunk{}, false, nil
		}
		switch key {
		case "id":
			if seen&1 != 0 {
				return c.duplicateKeyChunk(key)
			}
			seen |= 1
			value, ok := c.stringValue()
			if !ok {
				return Chunk{}, false, nil
			}
			chunk.ID = value
		case "object":
			if seen&2 != 0 {
				return c.duplicateKeyChunk(key)
			}
			seen |= 2
			value, ok := c.stringValue()
			if !ok {
				return Chunk{}, false, nil
			}
			chunk.Object = value
		case "created":
			if seen&4 != 0 {
				return c.duplicateKeyChunk(key)
			}
			seen |= 4
			value, ok := c.int64Value()
			if !ok {
				return Chunk{}, false, nil
			}
			chunk.Created = value
		case "model":
			if seen&8 != 0 {
				return c.duplicateKeyChunk(key)
			}
			seen |= 8
			value, ok := c.stringValue()
			if !ok {
				return Chunk{}, false, nil
			}
			chunk.Model = value
		case "choices":
			if seen&16 != 0 {
				return c.duplicateKeyChunk(key)
			}
			seen |= 16
			choice, ok, err := decodeSimpleTextChoiceRaw(&c)
			if err != nil {
				return Chunk{}, false, err
			}
			if !ok {
				return Chunk{}, false, nil
			}
			chunk.Choices = []ChoiceDelta{choice}
		default:
			return Chunk{}, false, nil
		}
		c.pos = skipFastJSONSpace(raw, c.pos)
		if c.pos >= len(raw) {
			return Chunk{}, false, nil
		}
		switch raw[c.pos] {
		case ',':
			c.pos++
			c.pos = skipFastJSONSpace(raw, c.pos)
			if c.pos < len(raw) && raw[c.pos] == '}' {
				return Chunk{}, false, nil
			}
		case '}':
			c.pos++
			if skipFastJSONSpace(raw, c.pos) != len(raw) {
				return Chunk{}, false, nil
			}
			return chunk, true, nil
		default:
			return Chunk{}, false, nil
		}
	}
}

func decodeSimpleTextChoiceRaw(c *chatFastCursor) (ChoiceDelta, bool, error) {
	if !c.take('[') {
		return ChoiceDelta{}, false, nil
	}
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != '{' {
		return ChoiceDelta{}, false, nil
	}
	c.pos++
	var choice ChoiceDelta
	var seen uint8
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return ChoiceDelta{}, false, nil
		}
		switch key {
		case "index":
			if seen&1 != 0 {
				return c.duplicateKeyChoiceDelta(key)
			}
			seen |= 1
			value, ok := c.int64Value()
			if !ok || int64(int(value)) != value {
				return ChoiceDelta{}, false, nil
			}
			choice.Index = int(value)
		case "delta":
			if seen&2 != 0 {
				return c.duplicateKeyChoiceDelta(key)
			}
			seen |= 2
			delta, ok, err := decodeSimpleTextDeltaRaw(c)
			if err != nil {
				return ChoiceDelta{}, false, err
			}
			if !ok {
				return ChoiceDelta{}, false, nil
			}
			choice.Delta = delta
		case "finish_reason":
			if seen&4 != 0 {
				return c.duplicateKeyChoiceDelta(key)
			}
			seen |= 4
			c.pos = skipFastJSONSpace(c.raw, c.pos)
			if c.pos >= len(c.raw) {
				return ChoiceDelta{}, false, nil
			}
			if c.raw[c.pos] == 'n' {
				if !c.take("null"[0]) {
					return ChoiceDelta{}, false, nil
				}
				if c.pos+3 > len(c.raw) || string(c.raw[c.pos:c.pos+3]) != "ull" {
					return ChoiceDelta{}, false, nil
				}
				c.pos += 3
				choice.FinishReason = nil
			} else {
				value, ok := c.stringValue()
				if !ok {
					return ChoiceDelta{}, false, nil
				}
				choice.FinishReason = &value
			}
		default:
			return ChoiceDelta{}, false, nil
		}
		c.pos = skipFastJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return ChoiceDelta{}, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			c.pos = skipFastJSONSpace(c.raw, c.pos)
			if c.pos < len(c.raw) && c.raw[c.pos] == '}' {
				return ChoiceDelta{}, false, nil
			}
		case '}':
			c.pos++
			c.pos = skipFastJSONSpace(c.raw, c.pos)
			if c.pos >= len(c.raw) || c.raw[c.pos] != ']' {
				return ChoiceDelta{}, false, nil
			}
			c.pos++
			return choice, true, nil
		default:
			return ChoiceDelta{}, false, nil
		}
	}
}

func decodeSimpleTextDeltaRaw(c *chatFastCursor) (DeltaPayload, bool, error) {
	if !c.take('{') {
		return DeltaPayload{}, false, nil
	}
	var delta DeltaPayload
	var seen uint8
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	if c.pos < len(c.raw) && c.raw[c.pos] == '}' {
		c.pos++
		return delta, true, nil
	}
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return DeltaPayload{}, false, nil
		}
		switch key {
		case "role":
			if seen&1 != 0 {
				return c.duplicateKeyDeltaPayload(key)
			}
			seen |= 1
			value, ok := c.stringValue()
			if !ok {
				return DeltaPayload{}, false, nil
			}
			delta.Role = value
		case "content":
			if seen&2 != 0 {
				return c.duplicateKeyDeltaPayload(key)
			}
			seen |= 2
			value, ok := decodeFastNullableString(c)
			if !ok {
				return DeltaPayload{}, false, nil
			}
			delta.Content = value
		case "reasoning_content":
			if seen&4 != 0 {
				return c.duplicateKeyDeltaPayload(key)
			}
			seen |= 4
			value, ok := decodeFastNullableString(c)
			if !ok {
				return DeltaPayload{}, false, nil
			}
			delta.ReasoningContent = value
		default:
			return DeltaPayload{}, false, nil
		}
		c.pos = skipFastJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return DeltaPayload{}, false, nil
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			c.pos = skipFastJSONSpace(c.raw, c.pos)
			if c.pos < len(c.raw) && c.raw[c.pos] == '}' {
				return DeltaPayload{}, false, nil
			}
		case '}':
			c.pos++
			return delta, true, nil
		default:
			return DeltaPayload{}, false, nil
		}
	}
}

func decodeFastNullableString(c *chatFastCursor) (*string, bool) {
	c.pos = skipFastJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) {
		return nil, false
	}
	if c.raw[c.pos] == 'n' {
		if c.pos+4 > len(c.raw) || string(c.raw[c.pos:c.pos+4]) != "null" {
			return nil, false
		}
		c.pos += 4
		return nil, true
	}
	value, ok := c.stringValue()
	if !ok {
		return nil, false
	}
	return &value, true
}
