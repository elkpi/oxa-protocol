package chatcompletions

import "testing"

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

func TestSimpleRawJSONString(t *testing.T) {
	for _, raw := range []string{`""`, `"abc"`, `"key_123"`} {
		value, ok := simpleRawJSONString([]byte(raw))
		if !ok || value != raw[1:len(raw)-1] {
			t.Fatalf("simpleRawJSONString(%q) = (%q, %v)", raw, value, ok)
		}
	}
	for _, raw := range []string{`"a\nb"`, `"a\u0041"`, `"é"`, "\"a\x00b\""} {
		if _, ok := simpleRawJSONString([]byte(raw)); ok {
			t.Fatalf("simpleRawJSONString(%q) unexpectedly accepted", raw)
		}
	}
}
