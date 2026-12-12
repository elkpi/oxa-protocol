package gemini

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// hand vectors are authored from spec/18 without consulting the converters:
// each test asserts the conversion against inline expectations that mirror the
// committed golden vector documents.
func TestVectorRequestText(t *testing.T) {
	req, losses, err := DecodeRequestJSON([]byte(`{"model":"gemini-2.5-flash","systemInstruction":{"parts":[{"text":"Be brief."}]},"contents":[{"role":"user","parts":[{"text":"Hello"}]}],"generationConfig":{"temperature":0.2,"topP":0.9,"maxOutputTokens":64,"stopSequences":["END"]}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if req.Model != "gemini-2.5-flash" || len(req.System) != 1 {
		t.Fatalf("request = %+v", req)
	}
	doc, err := ir.MarshalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var irDoc map[string]any
	if err := json.Unmarshal(doc, &irDoc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"specVersion": "0.3.0",
		"model":       "gemini-2.5-flash",
		"system":      []any{map[string]any{"type": "text", "text": "Be brief."}},
		"messages": []any{map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": "Hello"}},
		}},
		"params": map[string]any{
			"temperature": 0.2, "top_p": 0.9,
			"max_tokens": 64, "stop_sequences": []any{"END"},
		},
	}
	assertSubset(t, want, irDoc)
}

func TestVectorResponseText(t *testing.T) {
	resp, losses, err := DecodeResponseJSON([]byte(`{"responseId":"resp_sig","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Thinking...","thought":true},{"text":"Answer."},{"text":"","thoughtSignature":"SIG_END"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":7,"cachedContentTokenCount":2,"totalTokenCount":22}}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	doc, err := ir.MarshalResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	var irDoc map[string]any
	if err := json.Unmarshal(doc, &irDoc); err != nil {
		t.Fatal(err)
	}
	content := irDoc["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("content = %#v", content)
	}
	text := content[1].(map[string]any)
	if text["signature"] != "SIG_END" || text["text"] != "Answer." {
		t.Fatalf("text block = %#v", text)
	}
	usage := irDoc["usage"].(map[string]any)
	if usage["output_tokens"] != float64(12) || usage["input_tokens"] != float64(10) {
		t.Fatalf("usage = %#v", usage)
	}
}

func assertSubset(t *testing.T, want, got map[string]any) {
	t.Helper()
	for key, wantVal := range want {
		gotVal, ok := got[key]
		if !ok {
			t.Fatalf("missing key %q in %#v", key, got)
		}
		if !reflectJSON(wantVal, gotVal) {
			t.Fatalf("key %q: want %#v got %#v", key, wantVal, gotVal)
		}
	}
}

func reflectJSON(want, got any) bool {
	w, err := json.Marshal(want)
	if err != nil {
		return false
	}
	g, err := json.Marshal(got)
	if err != nil {
		return false
	}
	var a, b any
	if json.Unmarshal(w, &a) != nil || json.Unmarshal(g, &b) != nil {
		return false
	}
	return jsonEqual(a, b)
}

func jsonEqual(a, b any) bool {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok || bok {
		if !aok || !bok || len(am) != len(bm) {
			return false
		}
		for k, v := range am {
			nv, ok := bm[k]
			if !ok || !jsonEqual(v, nv) {
				return false
			}
		}
		return true
	}
	au, aok := a.([]any)
	bu, bok := b.([]any)
	if aok || bok {
		if !aok || !bok || len(au) != len(bu) {
			return false
		}
		for i := range au {
			if !jsonEqual(au[i], bu[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}
