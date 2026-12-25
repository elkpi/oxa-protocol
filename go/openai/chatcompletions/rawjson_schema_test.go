package chatcompletions

import (
	"encoding/json"
	"reflect"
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
