package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRawJSONNumberTokenValidation(t *testing.T) {
	for _, token := range []string{"0", "-0", "1", "123", "-123", "1.5", "1e+01", "1E-2", "0.0e0"} {
		if !validRawJSONNumber([]byte(token)) {
			t.Fatalf("validRawJSONNumber(%q) = false", token)
		}
	}
	for _, token := range []string{"", "-", "01", "+1", ".5", "1.", "1e", "1e+", "NaN", "Infinity", "true", "--1"} {
		if validRawJSONNumber([]byte(token)) {
			t.Fatalf("validRawJSONNumber(%q) = true", token)
		}
	}
}

func TestParseRawJSONRejectsInvalidTokens(t *testing.T) {
	for _, input := range []string{`tru`, `01`, `+1`, `1.`, `1e`, `NaN`, `{"a":tru}`, `[1,]`, `{"a":1,}`, `{"a":01}`} {
		if _, err := parseRawJSON([]byte(input)); err == nil {
			t.Fatalf("parseRawJSON(%q) succeeded", input)
		}
	}
}

func TestParseRawJSONRejectsDuplicateKeys(t *testing.T) {
	for _, input := range []string{
		`{"a":1,"a":2}`,
		`{"a":1,"\u0061":2}`,
		`{"outer":{"k":1,"k":2}}`,
		`{"a":1,"b":1,"c":1,"d":1,"e":1,"f":1,"g":1,"h":1,"i":1,"a":2}`,
	} {
		if _, err := parseRawJSON([]byte(input)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
			t.Fatalf("parseRawJSON(%s) error = %v, want duplicate object key", input, err)
		}
	}
	for _, input := range []string{
		`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}`,
		`[{"a":1},{"a":2}]`,
	} {
		if _, err := parseRawJSON([]byte(input)); err != nil {
			t.Fatalf("parseRawJSON(%s) error = %v, want nil", input, err)
		}
	}
}

// FuzzParseRawJSON 钉住 parseRawJSON 从 json.Valid 接手的契约：恰好接受语法
// 合法的文档，并且只对语法合法的文档报告重复键。
func FuzzParseRawJSON(f *testing.F) {
	for _, seed := range []string{
		`{}`, `[]`, `{"a":[1,2.5e-3,true,false,null,"x"]}`, `{"a":1,"a":2}`, `{"é":"\u0061\ud83d\ude00"}`,
		`{"a":01}`, `[1,]`, `{"a":`, `{"a":"\q"}`, " \"a\x01b\" ", `{"":[{"":[{}]}]}`, `-0.5e+2`, `{"a":"\u00"}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		valid := json.Valid(data)
		_, err := parseRawJSON(data)
		duplicate := err != nil && strings.Contains(err.Error(), "duplicate object key")
		switch {
		case err == nil && !valid:
			t.Fatalf("accepted invalid JSON %q", data)
		case err != nil && valid && !duplicate:
			t.Fatalf("rejected valid JSON %q: %v", data, err)
		case duplicate && !valid:
			t.Fatalf("duplicate-key verdict for invalid JSON %q", data)
		}
	})
}

// refScanRawJSONString is the byte-at-a-time scan the parser used before long
// strings switched to the word-at-a-time scanner.
func refScanRawJSONString(raw []byte, start int) int {
	if start >= len(raw) || raw[start] != '"' {
		return -1
	}
	for index := start + 1; index < len(raw); index++ {
		switch raw[index] {
		case '\\':
			index++
		case '"':
			return index + 1
		}
	}
	return -1
}

func TestScanRawJSONStringBoundaries(t *testing.T) {
	for body := 0; body <= 80; body++ {
		for _, tail := range []string{"", "x", `\"`, `\\`} {
			raw := []byte(`"` + strings.Repeat("a", body) + tail + `" trailing`)
			if got, want := scanRawJSONString(raw, 0), refScanRawJSONString(raw, 0); got != want {
				t.Fatalf("body=%d tail=%q: got %d want %d", body, tail, got, want)
			}
		}
		for _, pos := range []int{22, 23, 24, 25, 26, 27} {
			if pos >= body {
				continue
			}
			text := []byte(strings.Repeat("a", body))
			text[pos] = '\\'
			raw := append([]byte{'"'}, text...)
			raw = append(raw, '"', 'x')
			if got, want := scanRawJSONString(raw, 0), refScanRawJSONString(raw, 0); got != want {
				t.Fatalf("backslash at %d of %d: got %d want %d", pos, body, got, want)
			}
		}
	}
	long := append([]byte{'"'}, []byte(strings.Repeat("a", 100))...)
	if scanRawJSONString(long, 0) != -1 {
		t.Fatalf("unterminated long string was not rejected")
	}
	if got, want := scanRawJSONString([]byte("not a string"), 0), refScanRawJSONString([]byte("not a string"), 0); got != want {
		t.Fatalf("non-string start: got %d want %d", got, want)
	}
}
