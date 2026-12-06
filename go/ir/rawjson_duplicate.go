package ir

import (
	"encoding/json"
	"fmt"
)

// RejectDuplicateObjectKeys reports the first object member name that repeats
// anywhere in a raw JSON document. A raw JSON decoding entrypoint must treat
// such a document as malformed JSON and return a structural error, never a
// semantic loss (spec/02 §4).
func RejectDuplicateObjectKeys(raw []byte) error {
	type frame map[string]bool
	var stack []frame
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
				if lookahead < len(raw) && raw[lookahead] == ':' && len(stack) != 0 {
					var key string
					if err := json.Unmarshal(raw[stringStart:index+1], &key); err != nil {
						key = string(raw[stringStart : index+1])
					}
					keys := stack[len(stack)-1]
					if keys[key] {
						return fmt.Errorf("duplicate object key %q", key)
					}
					keys[key] = true
				}
			}
			continue
		}
		switch char {
		case '"':
			inString = true
			stringStart = index
		case '{':
			stack = append(stack, frame{})
		case '}':
			if len(stack) != 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return nil
}
