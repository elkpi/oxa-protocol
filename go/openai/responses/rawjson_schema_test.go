package responses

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
	node, err := parseRawJSON([]byte(`{"type":"message","role":"user","content":"hi"}`))
	if err != nil {
		t.Fatalf("parse raw node: %v", err)
	}
	itemSchema := schemaForRawType(reflect.TypeOf(InputItem{}))
	a := itemSchema.selectVariant(node)
	b := itemSchema.selectVariant(node)
	if a == nil || a != b {
		t.Fatalf("selectVariant rebuilt branch schema: %p vs %p", a, b)
	}
}

func TestDecodeSimpleStreamEventFromRawMatchesJSON(t *testing.T) {
	events := []string{
		`{"type":"response.output_text.delta","item_id":"m1","output_index":0,"content_index":0,"delta":"hi"}`,
		`{"type":"response.output_text.delta","item_id":"m1","output_index":1,"content_index":2,"delta":"","sequence_number":7}`,
		`{"delta":"x","type":"response.output_text.delta"}`,
	}
	for _, raw := range events {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		got, ok := decodeSimpleStreamEventFromRaw(root, []byte(raw))
		if !ok {
			t.Fatalf("decodeSimpleStreamEventFromRaw(%s) fell back", raw)
		}
		var want StreamEvent
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v want=%#v", raw, got, want)
		}
	}
	fallback := []string{
		`{"type":"response.created","response":{}}`,
		`{"type":"response.output_text.delta","item_id":"m1","output_index":0,"content_index":0,"delta":"hi","extra":1}`,
		`{"Type":"response.output_text.delta","item_id":"m1","output_index":0,"content_index":0,"delta":"hi"}`,
		`{"type":"response.output_text.delta","item_id":"m1","output_index":0,"content_index":0,"delta":1}`,
		`{"type":"response.output_text.delta","item_id":"m1","output_index":1.0,"content_index":0,"delta":"hi"}`,
	}
	for _, raw := range fallback {
		root, err := parseRawJSON([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if _, ok := decodeSimpleStreamEventFromRaw(root, []byte(raw)); ok {
			t.Fatalf("decodeSimpleStreamEventFromRaw(%s) unexpectedly took fast path", raw)
		}
	}
}
