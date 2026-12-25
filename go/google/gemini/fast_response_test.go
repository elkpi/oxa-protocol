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
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"text":"a\u0062"}]}}]}`,
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"text":"é"}]}}]}`,
		`{"responseId":"r","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"line1\n\"q\"\t😀 你好"}]},"finishReason":"STOP"}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[]}`,
		`{"candidates":[{"index":-2,"content":{"parts":[]}}]}`,
	}
	for _, raw := range valid {
		got, ok, err := decodeSimpleGeminiResponse([]byte(raw))
		if err != nil || !ok {
			t.Fatalf("decodeSimpleGeminiResponse(%s) = ok=%v err=%v", raw, ok, err)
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
		`{"responseId":"r","candidates":[{"index":0,"content":{"parts":[{"thought":true}]}}]}`,
		`{"responseId":"r","candidates":[],"usageMetadata":{"totalTokenCount":1}}`,
		`{"responseId":"r","candidates":[{"index":1.0,"content":{"parts":[]}}]}`,
		`{`,
	}
	if _, _, err := decodeSimpleGeminiResponse([]byte(`{"responseId":"a","responseId":"b","candidates":[]}`)); err == nil {
		t.Fatalf("duplicate response key was not rejected")
	}
	got, ok, _ := decodeSimpleGeminiResponse([]byte(`{"responseId":"r","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"line1\n\"q\"\t😀 你好"}]},"finishReason":"STOP"}]}`))
	if !ok || got.Candidates[0].Content.Parts[0].Text == nil || *got.Candidates[0].Content.Parts[0].Text != "line1\n\"q\"\t😀 你好" {
		t.Fatalf("escaped text = ok=%v %#v", ok, got)
	}
	for _, raw := range fallback {
		if _, ok, err := decodeSimpleGeminiResponse([]byte(raw)); ok || err != nil {
			t.Fatalf("decodeSimpleGeminiResponse(%s) = ok=%v err=%v, want fallback", raw, ok, err)
		}
	}
}
