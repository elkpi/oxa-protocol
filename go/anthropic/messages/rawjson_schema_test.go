package messages

import (
	"reflect"
	"strings"
	"testing"
)

func TestSchemaForRawTypeCachesSchemas(t *testing.T) {
	first := schemaForRawType(reflect.TypeOf(BlockWire{}))
	second := schemaForRawType(reflect.TypeOf(BlockWire{}))
	if first == nil || first != second {
		t.Fatalf("schemaForRawType rebuilt schema: %p vs %p", first, second)
	}
}

func TestRawJSONSchemaSelectVariantMemoizesByType(t *testing.T) {
	schema := schemaForRawType(reflect.TypeOf(BlockWire{}))
	node, err := parseRawJSON([]byte(`{"type":"text","text":"hello"}`))
	if err != nil {
		t.Fatalf("parse raw node: %v", err)
	}
	first := schema.selectVariant(node)
	second := schema.selectVariant(node)
	if first == nil || first != second {
		t.Fatalf("selectVariant rebuilt branch schema: %p vs %p", first, second)
	}
}

func TestBlockFromRawMatchesLegacyDecode(t *testing.T) {
	valid := []string{
		`{"type":"text","text":"hello","citations":[{"type":"char_location","cited_text":"h","document_index":0,"start_char_index":0,"end_char_index":1}]}`,
		`{"type":"thinking","thinking":"hmm","signature":"sig"}`,
		`{"type":"redacted_thinking","data":"opaque"}`,
		`{"type":"tool_use","id":"t","name":"f","input":{"a":[1,2,3]}}`,
		`{"type":"tool_result","tool_use_id":"t","content":"ok","is_error":true}`,
		`{"type":"tool_result","tool_use_id":"t","content":[{"type":"text","text":"a"},{"type":"tool_result","tool_use_id":"u","content":[{"type":"text","text":"b"}]}]}`,
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"YQ=="}}`,
		`{"type":"document","source":{"type":"text","media_type":"text/plain","data":"hi"},"title":"T","context":"C"}`,
		`{"type":"server_tool_use","id":"s","name":"web_search","input":{"query":"q"}}`,
		`{"type":"web_search_tool_result","tool_use_id":"s","content":[{"type":"web_search_result","url":"https://e","title":"t","page_age":9007199254740993}]}`,
		`{"type":"text","text":"x","vendor_extra":{"a":1}}`,
		`{"type":"text","Text":"case"}`,
		`{"type":"text","text":"escaped \u0061\n"}`,
		`{"type":"tool_addition","tool":{"type":"tool_definition"}}`,
	}
	for _, rawBlock := range valid {
		raw := []byte("[" + rawBlock + "]")
		root, err := parseRawJSON(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", rawBlock, err)
		}
		got, gotErr := blockFromRaw(raw, root.items[0])
		want, wantErr := blockFromRawLegacy(raw, root.items[0])
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("%s: fast err=%v legacy err=%v", rawBlock, gotErr, wantErr)
		}
		if gotErr != nil {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: fast=%#v legacy=%#v", rawBlock, got, want)
		}
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"type":"document","title":null,"source":{"type":"text","media_type":"text/plain","data":"x"}}`, "document title must be a string"},
		{`{"type":"document","context":null,"source":{"type":"text","media_type":"text/plain","data":"x"}}`, "document context must be a string"},
		{`{"type":"redacted_thinking","data":null}`, "redacted_thinking data must be a string"},
	} {
		raw := []byte("[" + tc.raw + "]")
		root, err := parseRawJSON(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", tc.raw, err)
		}
		if _, err := blockFromRaw(raw, root.items[0]); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error = %v, want %q", tc.raw, err, tc.want)
		}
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
