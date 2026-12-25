package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
)

type duplicateObjectKey struct {
	start   int
	end     int
	decoded string
	plain   bool
}

type duplicateObjectFrame struct {
	start int
	set   map[string]bool
}

// RejectDuplicateObjectKeys reports the first object member name that repeats
// anywhere in a raw JSON document. A raw JSON decoding entrypoint must treat
// such a document as malformed JSON and return a structural error, never a
// semantic loss (spec/02 §4).
func RejectDuplicateObjectKeys(raw []byte) error {
	var framesBuf [8]duplicateObjectFrame
	frames := framesBuf[:0]
	var keysBuf [16]duplicateObjectKey
	keys := keysBuf[:0]
	depth := 0
	inString := false
	escaped := false
	stringStart := 0
	for index := 0; index < len(raw); index++ {
		char := raw[index]
		if inString {
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
				lookahead := index + 1
				for lookahead < len(raw) && (raw[lookahead] == ' ' || raw[lookahead] == '\t' || raw[lookahead] == '\r' || raw[lookahead] == '\n') {
					lookahead++
				}
				if lookahead < len(raw) && raw[lookahead] == ':' && depth > 0 {
					key := duplicateObjectKey{start: stringStart + 1, end: index, plain: true}
					for _, b := range raw[key.start:key.end] {
						if b < 0x20 || b >= 0x80 || b == '\\' {
							key.plain = false
							break
						}
					}
					if !key.plain {
						if err := json.Unmarshal(raw[stringStart:index+1], &key.decoded); err != nil {
							key.decoded = string(raw[stringStart : index+1])
						}
					}
					frame := &frames[depth-1]
					if frame.set != nil {
						name := duplicateObjectKeyString(raw, key)
						if frame.set[name] {
							return fmt.Errorf("duplicate object key %q", name)
						}
						frame.set[name] = true
					} else {
						for _, previous := range keys[frame.start:] {
							if duplicateObjectKeyEqual(raw, previous, key) {
								return fmt.Errorf("duplicate object key %q", duplicateObjectKeyString(raw, key))
							}
						}
						keys = append(keys, key)
						if len(keys)-frame.start >= 8 {
							frame.set = make(map[string]bool, len(keys)-frame.start+1)
							for _, previous := range keys[frame.start:] {
								frame.set[duplicateObjectKeyString(raw, previous)] = true
							}
						}
					}
				}
			}
			continue
		}
		switch char {
		case '"':
			inString = true
			stringStart = index
		case '{':
			if depth == len(frames) {
				frames = append(frames, duplicateObjectFrame{start: len(keys)})
			} else {
				frames[depth].start = len(keys)
				if frames[depth].set != nil {
					clear(frames[depth].set)
				}
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				keys = keys[:frames[depth].start]
			}
		}
	}
	return nil
}

func duplicateObjectKeyString(raw []byte, key duplicateObjectKey) string {
	if key.plain {
		return string(raw[key.start:key.end])
	}
	return key.decoded
}

func duplicateObjectKeyEqual(raw []byte, first, second duplicateObjectKey) bool {
	switch {
	case first.plain && second.plain:
		return bytes.Equal(raw[first.start:first.end], raw[second.start:second.end])
	case first.plain:
		return string(raw[first.start:first.end]) == second.decoded
	case second.plain:
		return string(raw[second.start:second.end]) == first.decoded
	default:
		return first.decoded == second.decoded
	}
}
