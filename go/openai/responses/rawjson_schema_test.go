package responses

import (
	"encoding/json"
	"reflect"
	"strings"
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
		`{"type":"response.output_text.done","item_id":"m1","output_index":0,"content_index":0,"text":"done"}`,
		`{"type":"response.content_part.done","item_id":"m1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"done","annotations":[]}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done","annotations":[]}]}}`,
		`{"type":"response.completed","response":{"id":"r1","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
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

func TestTerminalSnapshotAuditsFieldsByVariant(t *testing.T) {
	for _, tc := range []struct{ item, path string }{
		{`{"type":"function_call","id":"f","role":"assistant"}`, "response.output[0].role"},
		{`{"type":"message","id":"m","content":[{"type":"reasoning_text","text":"x","annotations":[]}]}`, "response.output[0].content[0].annotations"},
	} {
		d := NewStreamDecoder()
		if _, err := d.FeedJSON([]byte(`{"type":"response.created","response":{"id":"r","model":"m","status":"in_progress","output":[]}}`)); err != nil {
			t.Fatal(err)
		}
		raw := `{"type":"response.completed","response":{"id":"r","model":"m","status":"completed","output":[` + tc.item + `]}}`
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		losses := d.Losses()
		if len(losses) != 1 || losses[0].Path != tc.path || losses[0].Reason != "unmapped-field" {
			t.Errorf("%s: want unmapped-field at %s, got %+v", tc.item, tc.path, losses)
		}
	}
}

func TestOutputItemJSONType(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{`{"type":"message","id":"m1"}`, "message", true},
		{`{"id":"m1","type":"web_search_call","action":{}}`, "web_search_call", true},
		{`{"id":"m1"}`, "", true},
		{`null`, "", false},
		{`{"Type":"message"}`, "", false},
		{`{"type":"a","type":"b"}`, "", false},
		{`{"type":"mess\u0061ge"}`, "", false},
		{`{"type":"message",}`, "", false},
	}
	for _, tc := range cases {
		got, ok := outputItemJSONType([]byte(tc.raw))
		if got != tc.want || ok != tc.ok {
			t.Fatalf("outputItemJSONType(%s) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDecodeSimpleTextStreamEventRawMatchesJSON(t *testing.T) {
	events := []string{
		`{"type":"response.output_text.delta","item_id":"m1","output_index":0,"content_index":0,"delta":"hi"}`,
		`{"delta":"","content_index":2,"output_index":1,"item_id":"m1","type":"response.output_text.delta","sequence_number":7}`,
		`{"type":"response.output_text.done","item_id":"m1","output_index":0,"content_index":0,"text":"done"}`,
		`{"text":"done","type":"response.output_text.done","sequence_number":3}`,
		`{"type":"response.output_text.delta","delta":"a\u0062"}`,
		`{"type":"response.output_text.delta","delta":"é"}`,
		`{"type":"response.output_text.done","item_id":"m\u0031","output_index":0,"content_index":0,"text":"line1\n\"q\"\t😀 你好"}`,
	}
	for _, raw := range events {
		got, ok, err := decodeSimpleTextStreamEventRaw([]byte(raw))
		if err != nil || !ok {
			t.Fatalf("decodeSimpleTextStreamEventRaw(%s) = ok=%v err=%v", raw, ok, err)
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
		`{"type":"response.content_part.done","item_id":"m1","part":{"type":"output_text","text":"x"}}`,
		`{"type":"response.output_text.delta","delta":"a","item_id":"m1","extra":1}`,
		`{"type":"response.output_text.delta","delta":"a","text":"x"}`,
		`{"type":"response.output_text.delta","output_index":1.0,"delta":"x"}`,
		`{"type":"response.output_text.delta","delta":"x",}`,
	}
	for _, raw := range fallback {
		if _, ok, err := decodeSimpleTextStreamEventRaw([]byte(raw)); ok || err != nil {
			t.Fatalf("decodeSimpleTextStreamEventRaw(%s) = ok=%v err=%v, want fallback", raw, ok, err)
		}
	}
	got, _, _ := decodeSimpleTextStreamEventRaw([]byte(`{"type":"response.output_text.done","item_id":"m1","output_index":0,"content_index":0,"text":"line1\n\"q\"\t😀 你好"}`))
	if got.Text != "line1\n\"q\"\t😀 你好" {
		t.Fatalf("escaped text = %q", got.Text)
	}
	if _, _, err := decodeSimpleTextStreamEventRaw([]byte(`{"type":"response.output_text.delta","delta":"a","delta":"b"}`)); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("duplicate key error = %v", err)
	}
}

func TestVariantCacheBounds(t *testing.T) {
	schema := schemaForRawTypeSeen(reflect.TypeOf(Request{}), make(map[reflect.Type]*rawJSONSchema))
	branch := schema.fields["tools"].items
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
