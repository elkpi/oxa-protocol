package main

import (
	"encoding/json"
	"testing"
)

func TestIRSchemaRejectsAssistantAudio(t *testing.T) {
	schs := testSchemas(t)
	audio := `{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}`
	for _, test := range []struct {
		name string
		raw  string
		ok   bool
	}{
		{
			name: "assistant",
			raw:  `{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},{"role":"assistant","content":[` + audio + `]}]}`,
			ok:   false,
		},
		{
			name: "assistant tool result",
			raw:  `{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"tool_result","tool_use_id":"c","content":[` + audio + `]}]}]}`,
			ok:   false,
		},
		{
			name: "assistant custom result",
			raw:  `{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"custom_tool_result","tool_use_id":"c","output":[` + audio + `]}]}]}`,
			ok:   false,
		},
		{
			name: "user",
			raw:  `{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[` + audio + `]}]}`,
			ok:   true,
		},
	} {
		var value any
		if err := json.Unmarshal([]byte(test.raw), &value); err != nil {
			t.Fatalf("%s: unmarshal: %v", test.name, err)
		}
		valid := schs.ir.Validate(value) == nil
		if valid != test.ok {
			t.Errorf("%s: valid = %v, want %v", test.name, valid, test.ok)
		}
	}
}
