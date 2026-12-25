package chatcompletions

import (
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
