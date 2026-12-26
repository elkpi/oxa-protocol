package ir

import (
	"encoding/json"
	"fmt"
	"testing"
)

// refDuplicateKeys is main's straightforward scanner: a key is any string
// followed by optional whitespace and a colon while inside an object.
func refDuplicateKeys(raw []byte) error {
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

// FuzzRejectDuplicateObjectKeys pins the optimized linear/map scanner to the
// reference implementation used before it, including the error text.
func FuzzRejectDuplicateObjectKeys(f *testing.F) {
	for _, seed := range []string{
		`{}`, `{"a":1,"a":2}`, `{"a":1,"b":2}`, `{"a":{"b":1,"b":2}}`, `[{"a":1},{"a":2}]`,
		`{"a":[{"b":1},{"b":2}]}`, `{"a":1,"\u0061":2}`, `{"é":1,"\u00e9":2}`, `{"":1,"":2}`,
		`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9,"a":2}`,
		`{"arguments":"{\"a\":1,\"b\":2}","arguments":"{\"a\":2}"}`,
		"{\"a\":1,\"b\x01\":2,\"b\x01\":3}", `{"a\q":1,"a\q":2}`, `{"a" : 1, "a": 2}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got := RejectDuplicateObjectKeys(raw)
		want := refDuplicateKeys(raw)
		if (got == nil) != (want == nil) || (got != nil && got.Error() != want.Error()) {
			t.Fatalf("RejectDuplicateObjectKeys(%q) = %v, reference = %v", raw, got, want)
		}
	})
}
