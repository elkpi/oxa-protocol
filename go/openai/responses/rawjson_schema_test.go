package responses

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
