package responses

import (
	"encoding/json"
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

type responseFastCursor struct {
	raw []byte
	pos int
}

func (c *responseFastCursor) take(ch byte) bool {
	skipRawJSONSpace(c.raw, &c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ch {
		return false
	}
	c.pos++
	return true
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

func (c *responseFastCursor) stringValue() (string, bool) {
	skipRawJSONSpace(c.raw, &c.pos)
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
// same decoded text, except that a member name the fast cursor compares
// against is returned as a string literal, so matching it allocates nothing.
// An escaped key still decodes to its text: "delt\u0061" is the member
// "delta", exactly as encoding/json reads it.
func (c *responseFastCursor) keyValue() (string, bool) {
	skipRawJSONSpace(c.raw, &c.pos)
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
	case 4:
		switch string(body) {
		case "type":
			return "type", true
		case "text":
			return "text", true
		}
	case 5:
		switch string(body) {
		case "delta":
			return "delta", true
		}
	case 7:
		switch string(body) {
		case "item_id":
			return "item_id", true
		}
	case 12:
		switch string(body) {
		case "output_index":
			return "output_index", true
		}
	case 13:
		switch string(body) {
		case "content_index":
			return "content_index", true
		}
	case 15:
		switch string(body) {
		case "sequence_number":
			return "sequence_number", true
		}
	}
	return string(body), true
}

// duplicateKeyStreamEvent reports a repeated member name only when the document is valid JSON.
// A document that is both malformed and repetitive must take the fallback so
// it reports malformed JSON, matching main's error precedence.
func (c *responseFastCursor) duplicateKeyStreamEvent(key string) (StreamEvent, bool, error) {
	if json.Valid(c.raw) {
		return StreamEvent{}, false, fmt.Errorf("duplicate object key %q", key)
	}
	return StreamEvent{}, false, nil
}

func (c *responseFastCursor) decodeEscapedString(end int) (string, bool) {
	value, ok := ir.JSONStringValue(c.raw[c.pos:end])
	if !ok {
		return "", false
	}
	c.pos = end
	return value, true
}

func (c *responseFastCursor) int64Value() (int64, bool) {
	skipRawJSONSpace(c.raw, &c.pos)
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

func decodeSimpleTextStreamEventRaw(raw []byte) (StreamEvent, bool, error) {
	c := responseFastCursor{raw: raw}
	if !c.take('{') {
		return StreamEvent{}, false, nil
	}
	var event StreamEvent
	var seen uint8
	hasKind := false
	hasDelta, hasText := false, false
	skipRawJSONSpace(raw, &c.pos)
	if c.pos < len(raw) && raw[c.pos] == '}' {
		return StreamEvent{}, false, nil
	}
	for {
		key, ok := c.keyValue()
		if !ok || !c.take(':') {
			return StreamEvent{}, false, nil
		}
		switch key {
		case "type":
			if seen&1 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 1
			value, ok := c.stringValue()
			if !ok || (value != EventTypeResponseOutputTextDelta && value != EventTypeResponseOutputTextDone) {
				return StreamEvent{}, false, nil
			}
			event.Type = value
			hasKind = true
		case "item_id":
			if seen&2 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 2
			value, ok := c.stringValue()
			if !ok {
				return StreamEvent{}, false, nil
			}
			event.ItemID = value
		case "output_index":
			if seen&4 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 4
			value, ok := c.int64Value()
			if !ok || int64(int(value)) != value {
				return StreamEvent{}, false, nil
			}
			event.OutputIndex = int(value)
		case "content_index":
			if seen&8 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 8
			value, ok := c.int64Value()
			if !ok || int64(int(value)) != value {
				return StreamEvent{}, false, nil
			}
			event.ContentIndex = int(value)
		case "delta":
			if seen&16 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 16
			value, ok := c.stringValue()
			if !ok {
				return StreamEvent{}, false, nil
			}
			event.Delta = value
			hasDelta = true
		case "text":
			if seen&32 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 32
			value, ok := c.stringValue()
			if !ok {
				return StreamEvent{}, false, nil
			}
			event.Text = value
			hasText = true
		case "sequence_number":
			if seen&64 != 0 {
				return c.duplicateKeyStreamEvent(key)
			}
			seen |= 64
			value, ok := c.int64Value()
			if !ok {
				return StreamEvent{}, false, nil
			}
			event.SequenceNumber = value
		default:
			return StreamEvent{}, false, nil
		}
		skipRawJSONSpace(raw, &c.pos)
		if c.pos >= len(raw) {
			return StreamEvent{}, false, nil
		}
		switch raw[c.pos] {
		case ',':
			c.pos++
			skipRawJSONSpace(raw, &c.pos)
			if c.pos < len(raw) && raw[c.pos] == '}' {
				return StreamEvent{}, false, nil
			}
		case '}':
			c.pos++
			skipRawJSONSpace(raw, &c.pos)
			if c.pos != len(raw) {
				return StreamEvent{}, false, nil
			}
			if !hasKind {
				return StreamEvent{}, false, nil
			}
			if event.Type == EventTypeResponseOutputTextDelta && hasText || event.Type == EventTypeResponseOutputTextDone && hasDelta {
				return StreamEvent{}, false, nil
			}
			return event, true, nil
		default:
			return StreamEvent{}, false, nil
		}
	}
}
