package messages

import (
	"reflect"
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
