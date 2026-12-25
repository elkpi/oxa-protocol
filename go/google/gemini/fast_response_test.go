package gemini

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecodeSimpleGeminiResponseMatchesUnmarshal(t *testing.T) {
	valid := []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hi"}]}}]}`,
		`{ "candidates" : [ { "index" : 0 , "content" : { "parts" : [ { "text" : "a" } , { "text" : "" } ] , "role" : "model" } , "finishReason" : "STOP" } ] , "responseId" : "r" , "modelVersion" : "m" }`,
		`{"responseId":"r","modelVersion":"m","candidates":[]}`,
		`{"candidates":[{"index":-2,"content":{"parts":[]}}]}`,
	}
	for _, raw := range valid {
		got, ok := decodeSimpleGeminiResponse([]byte(raw))
		if !ok {
			t.Fatalf("decodeSimpleGeminiResponse(%s) fell back", raw)
		}
		var want Response
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"responseId":"r","candidates":[],"extra":1}`,
		`{"ResponseId":"r","candidates":[]}`,
		`{"responseId":"r","candidates":[{"index":0},{"index":1}]}`,
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"text":"a\u0062"}]}}]}`,
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"text":"é"}]}}]}`,
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"thought":true}]}}]}`,
		`{"responseId":"r","candidates":[],"usageMetadata":{"totalTokenCount":1}}`,
		`{"responseId":"r","candidates":[{"index":1.0,"content":{"parts":[]}}]}`,
		`{`,
	}
	for _, raw := range fallback {
		if _, ok := decodeSimpleGeminiResponse([]byte(raw)); ok {
			t.Fatalf("decodeSimpleGeminiResponse(%s) unexpectedly took fast path", raw)
		}
	}
}
