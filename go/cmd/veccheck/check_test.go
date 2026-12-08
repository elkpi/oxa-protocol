package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

func TestValidateEventStream(t *testing.T) {
	tests := []struct {
		name                      string
		doc                       string
		allowSynthesizedToolInput bool
		want                      string
	}{
		{
			name: "missing message_start",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[0]",
		},
		{
			name: "content delta without a start",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[1]",
		},
		{
			name: "second open block before first stop",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_start","index":1,"block":{"type":"text","text":""}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2]",
		},
		{
			name: "first IR block index is not zero",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":1,"block":{"type":"text","text":""}},
				{"type":"content_block_stop","index":1},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[1].index",
		},
		{
			name: "text delta applied to tool use block",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].delta",
		},
		{
			name: "input JSON delta applied to text block",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].delta",
		},
		{
			name: "tool input does not equal exact fragment concatenation",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[3].input",
		},
		{
			name: "tool input is not a JSON string token",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":{}}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[1].block.input",
		},
		{
			name: "input JSON delta is not a JSON string token",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":{}}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].delta.partial_json",
		},
		{
			name: "content delta index differs from open block",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hello"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].index",
		},
		{
			name: "content stop index differs from open block",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_stop","index":1},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].index",
		},
		{
			name: "message done without immediately preceding message delta",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"message_done"}
			]}`,
			want: "events[1]",
		},
		{
			name: "event after message done",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"},
				{"type":"message_done"}
			]}`,
			want: "events[3]",
		},
		{
			name: "accepts encoder shorthand without input fragments",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{\"x\":1e+01}"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			allowSynthesizedToolInput: true,
		},
		{
			name: "rejects decoder output without input fragments",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{\"x\":1e+01}"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "events[2].input",
		},
		{
			name: "accepts empty tool input without input fragments",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":""}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
		},
		{
			name: "missing message delta at EOF",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"}
			]}`,
			want: "events: missing message_delta",
		},
		{
			name: "missing message done at EOF",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}
			]}`,
			want: "events: missing message_done",
		},
		{
			name: "open block at EOF",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}}
			]}`,
			want: "events: block index 0 is not stopped",
		},
		{
			name: "accepts text and tool block with empty and incomplete raw fragments",
			doc: `{"specVersion":"0.1.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}},
				{"type":"content_block_stop","index":0},
				{"type":"content_block_start","index":1,"block":{"type":"tool_use","id":"call","name":"tool","input":"{\"x\":1"}},
				{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}},
				{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1"}},
				{"type":"content_block_stop","index":1},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
		},
		{
			name: "duplicate signature delta on thinking block",
			doc: `{"specVersion":"0.2.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"thinking","thinking":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","text":"thought"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig1"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig2"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "thinking block admits at most one signature_delta",
		},
		{
			name: "thinking delta after signature delta",
			doc: `{"specVersion":"0.2.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"thinking","thinking":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig1"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","text":"late thought"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "thinking_delta cannot follow signature_delta",
		},
		{
			name: "signature delta closes a text block",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":"","signature":"SIG_START"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
		},
		{
			name: "signature delta closes a tool use block",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
		},
		{
			name: "text delta after signature delta",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"late"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "text_delta cannot follow signature_delta",
		},
		{
			name: "citation delta after signature delta",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"citation_delta","citation":{"source":"anthropic","value":"{\"cited_text\":\"sample citation\",\"document_index\":0,\"document_title\":null,\"end_char_index\":20,\"file_id\":null,\"start_char_index\":5,\"type\":\"char_location\"}"}}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "citation_delta cannot follow signature_delta",
		},
		{
			name: "input JSON delta after signature delta",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":"{}"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "input_json_delta cannot follow signature_delta",
		},
		{
			name: "duplicate signature delta on text block",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"text","text":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG1"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG2"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "text block admits at most one signature_delta",
		},
		{
			name: "duplicate signature delta on tool use block",
			doc: `{"specVersion":"0.3.0","events":[
				{"type":"message_start","id":"m","model":"model"},
				{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":""}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG1"}},
				{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG2"}},
				{"type":"content_block_stop","index":0},
				{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
				{"type":"message_done"}
			]}`,
			want: "tool_use block admits at most one signature_delta",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			es, err := ir.UnmarshalEventStream([]byte(tt.doc))
			if err != nil {
				t.Fatalf("ir.UnmarshalEventStream() error = %v", err)
			}

			err = validateEventStream(es, tt.allowSynthesizedToolInput)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("validateEventStream() unexpected error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateEventStream() error = nil, want substring %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateEventStream() error = %q, want substring %q", err, tt.want)
			}
		})
	}
}

func TestCheckVectorFileValidatesSelectedStreamIR(t *testing.T) {
	s := testSchemas(t)
	invalidStream := `{"specVersion":"0.1.0","events":[
		{"type":"message_start","id":"m","model":"model"},
		{"type":"content_block_start","index":1,"block":{"type":"text","text":""}},
		{"type":"content_block_stop","index":1},
		{"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}},
		{"type":"message_done"}
	]}`

	for _, conversion := range []string{"to-ir", "from-ir"} {
		t.Run(conversion, func(t *testing.T) {
			vectorsDir := t.TempDir()
			relFile := conversion + ".json"
			raw := streamVectorJSON(conversion, conversion, invalidStream)
			if err := os.WriteFile(filepath.Join(vectorsDir, relFile), raw, 0o600); err != nil {
				t.Fatalf("write test vector: %v", err)
			}

			_, errs := checkVectorFile(s, vectorsDir, relFile, map[string]bool{})
			if len(errs) != 1 {
				t.Fatalf("checkVectorFile() returned %d errors, want 1: %v", len(errs), errs)
			}
			want := conversionField(conversion) + " violates stream invariants: events[1].index"
			if !strings.Contains(errs[0].Error(), want) {
				t.Fatalf("checkVectorFile() error = %q, want substring %q", errs[0], want)
			}
		})
	}
}

func TestCheckVectorFileReportsSchemaAndManualStreamErrors(t *testing.T) {
	s := testSchemas(t)
	vectorsDir := t.TempDir()
	invalidIR := `{"specVersion":"0.1.0","events":[
		{"type":"message_start","id":"m","model":"model"},
		{"type":"content_block_start","index":0,"block":{"type":"tool_use","id":"call","name":"tool","input":{}}},
		{"type":"content_block_stop","index":0},
		{"type":"message_delta","stop_reason":"tool_use","usage":{"input_tokens":0,"output_tokens":0}},
		{"type":"message_done"}
	]}`
	relFile := "invalid.json"
	if err := os.WriteFile(filepath.Join(vectorsDir, relFile), streamVectorJSON("to-ir", "invalid", invalidIR), 0o600); err != nil {
		t.Fatalf("write test vector: %v", err)
	}

	_, errs := checkVectorFile(s, vectorsDir, relFile, map[string]bool{})
	if len(errs) != 2 {
		t.Fatalf("checkVectorFile() returned %d errors, want schema and manual errors: %v", len(errs), errs)
	}
	joined := make([]string, 0, len(errs))
	for _, err := range errs {
		joined = append(joined, err.Error())
	}
	errors := strings.Join(joined, "\n")
	for _, want := range []string{
		"expected_ir does not validate against ir.schema.json",
		"expected_ir violates stream invariants: events[1].block.input",
	} {
		if !strings.Contains(errors, want) {
			t.Errorf("combined errors = %q, want substring %q", errors, want)
		}
	}
}

func TestVectorSchemaRejectsInputSSEForNonstreamVectors(t *testing.T) {
	s := testSchemas(t)
	vector := map[string]any{
		"name":            "nonstream.no-sse",
		"description":     "schema contract regression",
		"spec_version":    s.specVersion,
		"mode":            "nonstream",
		"conversion":      "to-ir",
		"source":          map[string]any{"protocol": "chatcompletions"},
		"input":           map[string]any{},
		"expected_ir":     map[string]any{},
		"expected_losses": []any{},
		"tags":            []any{"schema"},
	}
	if err := s.vector.Validate(vector); err != nil {
		t.Fatalf("nonstream vector without input_sse: %v", err)
	}
	vector["input_sse"] = "data: ignored"
	if err := s.vector.Validate(vector); err == nil {
		t.Fatal("nonstream vector with input_sse: want schema error")
	}
}

// A conversion whose contract is "losses and no output" (spec/23 refused
// strict-schema encodes) declares expected_omitted instead of expected_output.
func TestVectorSchemaExpectedOmitted(t *testing.T) {
	s := testSchemas(t)
	omitted := func() map[string]any {
		return map[string]any{
			"name":             "cross.nonstream.strict-refused",
			"description":      "schema contract regression",
			"spec_version":     s.specVersion,
			"mode":             "nonstream",
			"conversion":       "protocol-to-protocol",
			"source":           map[string]any{"protocol": "gemini"},
			"target":           map[string]any{"protocol": "responses"},
			"input":            map[string]any{},
			"expected_omitted": true,
			"expected_losses":  []any{},
			"tags":             []any{"strict-schema"},
		}
	}
	if err := s.vector.Validate(omitted()); err != nil {
		t.Fatalf("protocol-to-protocol vector with expected_omitted: %v", err)
	}
	fromIR := omitted()
	fromIR["conversion"] = "from-ir"
	if err := s.vector.Validate(fromIR); err != nil {
		t.Fatalf("from-ir vector with expected_omitted: %v", err)
	}

	falsy := omitted()
	falsy["expected_omitted"] = false
	if err := s.vector.Validate(falsy); err == nil {
		t.Fatal("expected_omitted false: want schema error")
	}
	neither := omitted()
	delete(neither, "expected_omitted")
	if err := s.vector.Validate(neither); err == nil {
		t.Fatal("protocol-to-protocol vector with neither expected_output nor expected_omitted: want schema error")
	}
	both := omitted()
	both["expected_output"] = map[string]any{}
	if err := s.vector.Validate(both); err == nil {
		t.Fatal("expected_output together with expected_omitted: want schema error")
	}
	withIR := omitted()
	withIR["expected_ir"] = map[string]any{}
	if err := s.vector.Validate(withIR); err == nil {
		t.Fatal("expected_ir together with expected_omitted: want schema error")
	}
	toIR := omitted()
	toIR["conversion"] = "to-ir"
	toIR["expected_ir"] = map[string]any{}
	delete(toIR, "target")
	if err := s.vector.Validate(toIR); err == nil {
		t.Fatal("to-ir vector with expected_omitted: want schema error")
	}
}

func testSchemas(t *testing.T) *schemas {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(filename), "../../.."))
	s, err := loadSchemas(root)
	if err != nil {
		t.Fatalf("loadSchemas() error = %v", err)
	}
	return s
}

func conversionField(conversion string) string {
	if conversion == "to-ir" {
		return "expected_ir"
	}
	return "input"
}

func streamVectorJSON(conversion, name, irDoc string) []byte {
	if conversion == "to-ir" {
		return []byte(fmt.Sprintf(`{"name":%q,"description":"test","spec_version":"0.1.0","mode":"stream","conversion":"to-ir","source":{"protocol":"anthropic"},"input":{},"expected_ir":%s,"expected_losses":[],"tags":["stream"]}`, name, irDoc))
	}
	return []byte(fmt.Sprintf(`{"name":%q,"description":"test","spec_version":"0.1.0","mode":"stream","conversion":"from-ir","source":{"protocol":"anthropic"},"target":{"protocol":"anthropic"},"input":%s,"expected_output":{},"expected_losses":[],"tags":["stream"]}`, name, irDoc))
}

func TestIRSchema030(t *testing.T) {
	s := testSchemas(t)
	doc := `{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"compaction","content":"summary","tool_changes":[{"op":"remove","ref":{"type":"tool_reference","name":"calc"}}]}]},{"role":"assistant","content":[{"type":"text","text":"ok"}]}],"tool_change_groups":[{"message_index":1,"content_index":-1,"parts":[{"type":"tool_change","change":{"op":"add","tool":{"name":"calc","input_schema":{"type":"object"}}}}]}]}`
	var val any
	if err := json.Unmarshal([]byte(doc), &val); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if err := s.ir.Validate(val); err != nil {
		t.Fatalf("IR 0.3.0 validate error: %v", err)
	}
}
