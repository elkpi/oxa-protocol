package ir

import (
	"encoding/json"
	"testing"
)

// containerFallbackMustSucceed runs the exact check validateAnnotations
// performs when validContainerAnnotationString returns false.
func containerFallbackMustSucceed(text string) bool {
	var obj struct {
		Path []struct {
			Type        string `json:"type"`
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
		} `json:"path"`
	}
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		var str string
		if err := json.Unmarshal([]byte(text), &str); err != nil {
			return false
		}
	}
	return true
}

// TestValidateNativeRequestRejectsMalformedContainerAnnotation checks the
// public symptom: a container annotation whose value is not valid JSON is
// rejected by ValidateNativeRequest.
func TestValidateNativeRequestRejectsMalformedContainerAnnotation(t *testing.T) {
	malformed := []string{
		`"unterminated`,
		`"abc" trailing`,
		`null trailing`,
		`nxxx`,
		`nu`,
		`{"path":nxxx}`,
		`{"path":` + "\"str",
		`{"path":[` + "\"n\"",
		`{"path":[{"type":nxxx}]}`,
		`{"path":[{"type":` + "\"unterminated}]",
		`{"path":[{"type":"x", "name":`,
		`{ "path": [{"type": "s", "unknown": nxxx}] }`,
		`{"path":null trailing}`,
	}
	for _, text := range malformed {
		if json.Valid([]byte(text)) {
			t.Fatalf("test bug: encoding/json accepts %q", text)
		}
		ann := NativeAnnotation{Source: NativeSourceOpenAI, Kind: NativeKindContainer, Value: text}
		tool := Tool{Type: ToolTypeFunction, Name: "t", Native: []NativeAnnotation{ann}}
		if err := ValidateNativeRequest(&Request{Tools: []Tool{tool}}); err == nil {
			t.Errorf("ValidateNativeRequest accepted malformed container annotation %q", text)
		}
	}
	// A well-formed container value is accepted.
	ann := NativeAnnotation{Source: NativeSourceOpenAI, Kind: NativeKindContainer,
		Value: `{"path":[{"type":"tool","name":"x","description":"d"}]}`}
	tool := Tool{Type: ToolTypeFunction, Name: "t", Native: []NativeAnnotation{ann}}
	if err := ValidateNativeRequest(&Request{Tools: []Tool{tool}}); err != nil {
		t.Errorf("ValidateNativeRequest rejected a valid container annotation: %v", err)
	}
}

// TestValidContainerAnnotationNeverAcceptsWhatFallbackRejects pins the
// pre-check contract on its actual input domain: validateAnnotations only
// passes values that are valid JSON, and returning false merely defers to the
// encoding/json fallback. A true verdict on valid JSON must agree with the
// fallback accepting the value.
func TestValidContainerAnnotationNeverAcceptsWhatFallbackRejects(t *testing.T) {
	valid := []string{
		`{"path":[{"type":"tool","name":"x","description":"d"}]}`,
		`{"path":[]}`, `{"path":null}`, `{}`, `null`, `"a string path"`, `  "s"  `,
		`{"path":[{"type":"tool","extra":{"a":[1,2,"x"]}}]}`,
		`{"path":[{"type":"tool","unknown":null}]}`,
		`{"path":[{"type":null}]}`,
		`{"other":[1,2,3]}`,
		// Accepted by the fallback (unknown members ignored), rejected by the
		// fast path (non-lowercase key) — falls through, still valid.
		`{"Path":[]}`,
	}
	for _, text := range valid {
		if !json.Valid([]byte(text)) || !containerFallbackMustSucceed(text) {
			t.Fatalf("test bug: fallback rejects %q", text)
		}
		_ = validContainerAnnotationString(text) // either verdict may be right as long as it is sound
	}
	// Valid JSON that the fallback type-checks and rejects must never be
	// accepted by the fast path.
	rejected := []string{
		`{"path":1}`, `{"path":"x"}`, `{"path":[1]}`, `{"path":[{"type":1}]}`,
		`{"path":[{"name":true}]}`, `{"path":[{"description":[]}]}`,
		`{"path":[{"type":"a","type":2}]}`, `5`, `true`, `[]`,
	}
	for _, text := range rejected {
		if !json.Valid([]byte(text)) {
			t.Fatalf("test bug: %q is not valid JSON", text)
		}
		if containerFallbackMustSucceed(text) {
			t.Fatalf("test bug: fallback accepts %q", text)
		}
		if validContainerAnnotationString(text) {
			t.Errorf("validContainerAnnotationString(%q) = true, but encoding/json rejects it", text)
		}
	}
}

func FuzzValidContainerAnnotation(f *testing.F) {
	for _, seed := range []string{
		`{"path":[{"type":"tool","name":"n","description":"d"}]}`, `"x"`, `null`, `{}`, `{"path":null}`, `{"path":[]}`,
		`"a`, `null x`, `{"path":["n"]}`, `{"path":[{"type":null}]}`, `{"path":[{"type":"a\\"b"}]}`,
		`{"path":[{"type":1}]}`, `{"path":[true]}`, `{"a":1}`, `{"Path":[]}`, `{"path":[{"type":"x"}],"path":[]}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		// validateAnnotations guarantees valid JSON before this check runs;
		// invalid text is rejected by validJSONTextString / json.Unmarshal first.
		if !json.Valid([]byte(text)) {
			return
		}
		if validContainerAnnotationString(text) && !containerFallbackMustSucceed(text) {
			t.Fatalf("validContainerAnnotationString(%q) accepted valid JSON the encoding/json check rejects", text)
		}
	})
}

// TestValidJSONTextStringMatchesEncodingJSON pins validJSONTextString to
// json.Unmarshal into json.RawMessage.
func TestValidJSONTextStringMatchesEncodingJSON(t *testing.T) {
	for _, text := range []string{
		`{}`, `[]`, `null`, `true`, `false`, `0`, `-0`, `0.5`, `1e5`, `"a"`, `""`, `  {"a":[1,2]} `,
		`{"a":01}`, `1.`, `+1`, `.5`, `1e`, `tru`, `nul`, `True`, `{"a":1,}`, `[1,]`, `{"a" 1}`, `"a" "b"`, `"a" garbage`,
		`"\u12"`, `"\q"`, `"\ud800"`, "\"\x00\"", `"unterminated`, ``,
	} {
		var raw json.RawMessage
		want := json.Unmarshal([]byte(text), &raw) == nil
		if got := validJSONTextString(text); got != want {
			t.Errorf("validJSONTextString(%q) = %v, encoding/json says %v", text, got, want)
		}
	}
}

func FuzzValidJSONTextString(f *testing.F) {
	for _, seed := range []string{`{}`, `null`, `true`, `"a"`, `[1.5e-2,-0]`, `{"a":"\u0041"}`, `"a`, `nul`, `01`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		var raw json.RawMessage
		want := json.Unmarshal([]byte(text), &raw) == nil
		if got := validJSONTextString(text); got != want {
			t.Fatalf("validJSONTextString(%q) = %v, encoding/json says %v", text, got, want)
		}
	})
}
