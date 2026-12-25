package chatcompletions

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestRawJSONSchemaCachesAndMemoizesVariants(t *testing.T) {
	first := schemaForRawType(reflect.TypeOf(Request{}))
	second := schemaForRawType(reflect.TypeOf(Request{}))
	if first == nil || first != second {
		t.Fatalf("schemaForRawType rebuilt request schema: %p vs %p", first, second)
	}
	node, err := parseRawJSON([]byte(`{"type":"text","text":"hello"}`))
	if err != nil {
		t.Fatalf("parse raw node: %v", err)
	}
	messageSchema := schemaForRawType(reflect.TypeOf(Message{}))
	a := messageSchema.selectVariant(node)
	b := messageSchema.selectVariant(node)
	if a == nil || a != b {
		t.Fatalf("selectVariant rebuilt branch schema: %p vs %p", a, b)
	}
}

func TestCanonicalizeChoicesRawReusesCanonicalChunk(t *testing.T) {
	raw := []byte(`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}]}`)
	root, err := parseRawJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	out := canonicalizeChoicesRaw(root, raw)
	if len(out) != len(raw) || &out[0] != &raw[0] {
		t.Fatalf("canonicalizeChoicesRaw rebuilt canonical input")
	}
}

func TestDecodeSimpleChunkFromRawMatchesJSON(t *testing.T) {
	chunks := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":1700,"model":"m","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":-1,"model":"m","choices":[{"index":0,"delta":{"content":null,"reasoning_content":"think"},"finish_reason":"stop"}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`{"object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":""}}]}`,
	}
	for _, raw := range chunks {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		got, ok := decodeSimpleChunkFromRaw(root, []byte(raw))
		if !ok {
			t.Fatalf("decodeSimpleChunkFromRaw(%s) fell back", raw)
		}
		var want Chunk
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}],"extra":1}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"Content":"a"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null},{"index":1,"delta":{},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":1.0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null}]}`,
	}
	for _, raw := range fallback {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if _, ok := decodeSimpleChunkFromRaw(root, []byte(raw)); ok {
			t.Fatalf("decodeSimpleChunkFromRaw(%s) unexpectedly took fast path", raw)
		}
	}
}

func TestDecodeSimpleRequestFromRawMatchesJSON(t *testing.T) {
	requests := []string{
		`{"model":"m","messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"m","messages":[]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","description":"d","parameters":{"type":"object"}}}]}`,
		`{"messages":[{"role":"user","content":"a"},{"role":"assistant","content":"b"}],"model":"m"}`,
	}
	for _, raw := range requests {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		got, ok := decodeSimpleRequestFromRaw(root, []byte(raw))
		if !ok {
			t.Fatalf("decodeSimpleRequestFromRaw(%s) fell back", raw)
		}
		var want Request
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi","name":"n"}]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":1}`,
		`{"model":1,"messages":[]}`,
		`{"model":"m","messages":[{"role":"user"}]}`,
	}
	for _, raw := range fallback {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if _, ok := decodeSimpleRequestFromRaw(root, []byte(raw)); ok {
			t.Fatalf("decodeSimpleRequestFromRaw(%s) unexpectedly took fast path", raw)
		}
	}
}

func TestDecodeSimpleTextChunkRawMatchesJSON(t *testing.T) {
	chunks := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`{"choices":[{"finish_reason":null,"delta":{"content":"hi"},"index":0}],"created":-1,"model":"m","object":"chat.completion.chunk","id":"c"}`,
		`{"id":"c","object":"chat.completion.chunk","created":7,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":null,"reasoning_content":"think"}}]}`,
		`{ "id" : "c" , "object" : "chat.completion.chunk" , "created" : 0 , "model" : "m" , "choices" : [ { "index" : 0 , "delta" : { "content" : "" } , "finish_reason" : null } ] }`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a\u0062"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"é"},"finish_reason":null}]}`,
		`{"id":"id\n\"q\\","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"line1\nline2\t😀 你好 \/"},"finish_reason":"stop"}]}`,
	}
	for _, raw := range chunks {
		got, ok, err := decodeSimpleTextChunkRaw([]byte(raw))
		if err != nil || !ok {
			t.Fatalf("decodeSimpleTextChunkRaw(%s) = ok=%v err=%v", raw, ok, err)
		}
		var want Chunk
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[],"usage":{}}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}],"extra":1}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"Content":"a"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null},{"index":1,"delta":{},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":1.0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":null},]}`,
	}
	for _, raw := range fallback {
		if _, ok, err := decodeSimpleTextChunkRaw([]byte(raw)); ok || err != nil {
			t.Fatalf("decodeSimpleTextChunkRaw(%s) = ok=%v err=%v, want fallback", raw, ok, err)
		}
	}
	got, _, _ := decodeSimpleTextChunkRaw([]byte(`{"id":"c","object":"o","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"line1\nline2\t😀 你好 \/"},"finish_reason":"stop"}]}`))
	content := ""
	if got.Choices[0].Delta.Content != nil {
		content = *got.Choices[0].Delta.Content
	}
	if content != "line1\nline2\t😀 你好 /" {
		t.Fatalf("escaped content = %q", content)
	}
	if _, _, err := decodeSimpleTextChunkRaw([]byte(`{"id":"a","id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[]}`)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("duplicate key error = %v", err)
	}
}

func TestDecodeSimpleToolChunkFromRawMatchesJSON(t *testing.T) {
	chunks := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"tool_0","arguments":""}}]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"i\":0"}}]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"x"}},{"index":1,"id":"b","function":{"name":"g"}}]},"finish_reason":"tool_calls"}]}`,
	}
	for _, raw := range chunks {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		got, ok := decodeSimpleToolChunkFromRaw(root, []byte(raw))
		if !ok {
			t.Fatalf("decodeSimpleToolChunkFromRaw(%s) fell back", raw)
		}
		var want Chunk
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"custom","custom":{"name":"f"}}]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"extra_content":{}}]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"f","arguments":"x","extra":1}}]},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0}],"other":1},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":null},"finish_reason":null}]}`,
	}
	for _, raw := range fallback {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if _, ok := decodeSimpleToolChunkFromRaw(root, []byte(raw)); ok {
			t.Fatalf("decodeSimpleToolChunkFromRaw(%s) unexpectedly took fast path", raw)
		}
	}
}

func TestConcurrentRequestVariantInitialization(t *testing.T) {
	// 两个分支共享同一份反射类型表，首次访问也必须可以并发。
	schema := schemaForRawTypeSeen(reflect.TypeOf(Request{}), make(map[reflect.Type]*rawJSONSchema))
	var wg sync.WaitGroup
	for _, tc := range []struct{ branch, raw, field string }{
		{"messages", `{"role":"user","content":"hi"}`, "content"},
		{"tools", `{"type":"function","function":{"name":"f"}}`, "function"},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			node, err := parseRawJSON([]byte(tc.raw))
			if err != nil {
				t.Error(err)
				return
			}
			shape := schema.fields[tc.branch].items.selectVariant(node)
			if shape == nil || shape.fields[tc.field] == nil {
				t.Errorf("missing %s.%s schema", tc.branch, tc.field)
			}
		}()
	}
	wg.Wait()
}

func TestVariantCacheBounds(t *testing.T) {
	schema := schemaForRawTypeSeen(reflect.TypeOf(Request{}), make(map[reflect.Type]*rawJSONSchema))
	branch := schema.fields["tool_choice"]
	for i := 1; i <= 128; i++ {
		node, err := parseRawJSON([]byte(`{"type":"vendor_` + strings.Repeat("x", i) + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		branch.selectVariant(node)
	}
	var count, bytes int
	branch.variants.Range(func(key, _ any) bool {
		count++
		bytes += len(key.(rawJSONVariantKey).typeName)
		return true
	})
	if count >= 128 || bytes > 4096 {
		t.Fatalf("retained %d variants (%d type bytes) from 128 vendor names", count, bytes)
	}
}
