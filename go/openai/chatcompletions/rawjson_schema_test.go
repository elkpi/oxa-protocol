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
