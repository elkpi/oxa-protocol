package responses

import (
	"reflect"
	"strings"
	"testing"
)

func TestFilterKnownJSONForFormatCapturesNestedTextFormat(t *testing.T) {
	raw := []byte(`{"model":"m","input":"hi","text":{"verbosity":"low","format":{"type":"json_schema","name":"x","schema":{"n":9007199254740993}},"unknown":true}}`)
	root, err := parseRawJSON(raw)
	if err != nil {
		t.Fatalf("parse raw: %v", err)
	}
	schema := schemaForRawType(reflect.TypeOf(Request{}))
	clean, format := filterKnownJSONForFormat(raw, root, schema, []string{"text", "format"})
	wantFormat := `{"type":"json_schema","name":"x","schema":{"n":9007199254740993}}`
	if string(format) != wantFormat {
		t.Fatalf("format = %s, want %s", format, wantFormat)
	}
	if !strings.Contains(string(clean), `"format":null`) || strings.Contains(string(clean), "unknown") {
		t.Fatalf("clean JSON did not mask format: %s", clean)
	}
}
