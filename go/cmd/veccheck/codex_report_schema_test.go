package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func repoRootForTest(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(filename), "../../.."))
}

func compileCodexReportSchema(t *testing.T, root string) *jsonschema.Schema {
	t.Helper()
	path := filepath.Join(root, schemaRelPath, "codex-report.schema.json")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open schema: %v", err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("close schema: %v", err)
		}
	})
	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("codex-report.schema.json", doc); err != nil {
		t.Fatalf("add schema: %v", err)
	}
	schema, err := compiler.Compile("codex-report.schema.json")
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}
	return schema
}

func TestCodexReportSchemaAcceptsCorpus(t *testing.T) {
	root := repoRootForTest(t)
	schema := compileCodexReportSchema(t, root)
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "codex-metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Expected any    `json:"expected"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty corpus")
	}
	for _, c := range cases {
		if err := schema.Validate(c.Expected); err != nil {
			t.Errorf("%s: expected report rejected by schema: %v", c.Name, err)
		}
	}
}

func TestCodexReportSchemaRejectsInvalidReports(t *testing.T) {
	schema := compileCodexReportSchema(t, repoRootForTest(t))
	cases := []struct {
		name string
		raw  string
	}{
		{"malformed with fields", `{"source":"request","status":"malformed","code":"invalid_json","fields":[{"path":["client_metadata","x"],"classification":"unknown","type":"string"}]}`},
		{"limit with malformed code", `{"source":"turn","status":"limit_exceeded","code":"duplicate_key","fields":[]}`},
		{"malformed with limit code", `{"source":"turn","status":"malformed","code":"key_limit","fields":[]}`},
		{"absent from turn", `{"source":"turn","status":"absent","fields":[]}`},
		{"absent with code", `{"source":"request","status":"absent","code":"invalid_json","fields":[]}`},
		{"arbitrary root path", `{"source":"turn","status":"parsed","fields":[{"path":["other","key"],"classification":"unknown","type":"array"}]}`},
		{"ui_locale without field", `{"source":"turn","status":"parsed","fields":[],"ui_locale":"test"}`},
		{"ui_locale on failure", `{"source":"turn","status":"malformed","code":"invalid_json","fields":[],"ui_locale":"x"}`},
		{"turn with outer path", `{"source":"turn","status":"parsed","fields":[{"path":["client_metadata","outer"],"classification":"unknown","type":"string"}]}`},
		{"outer member non-string", `{"source":"request","status":"parsed","fields":[{"path":["client_metadata","outer"],"classification":"unknown","type":"array"}]}`},
		{"inner field without carrier", `{"source":"request","status":"parsed","fields":[{"path":["client_metadata","x-codex-turn-metadata","ui_locale"],"classification":"observed","type":"string"}],"ui_locale":"zh-CN"}`},
		{"outer member observed", `{"source":"request","status":"parsed","fields":[{"path":["client_metadata","ui_locale"],"classification":"observed","type":"string"}]}`},
	}
	for _, c := range cases {
		var value any
		if err := json.Unmarshal([]byte(c.raw), &value); err != nil {
			t.Fatalf("%s: unmarshal: %v", c.name, err)
		}
		if err := schema.Validate(value); err == nil {
			t.Errorf("%s: invalid report accepted by schema", c.name)
		}
	}
}
