package responses

import (
	"reflect"
	"testing"
)

// FuzzDecodeToolItemMatchesLegacy pins the raw-node direct decoder in
// container.go to the encoding/json implementation it replaced: for any tool
// item object, both must produce the same tools, losses, and error.
func FuzzDecodeToolItemMatchesLegacy(f *testing.F) {
	for _, seed := range []string{
		`{"type":"function","name":"f","parameters":{"type":"object"}}`,
		`{"type":"function","name":"f","parameters":{"type":"object"},"strict":true}`,
		`{"type":"function","name":"f","description":"d","strict":null,"parameters":null}`,
		`{"type":"custom","name":"c","format":{"type":"grammar","syntax":"lark","definition":"start: x"}}`,
		`{"type":"custom","name":"c","format":null}`,
		`{"type":"apply_patch"}`,
		`{"type":"namespace","name":"ns","tools":[{"type":"function","name":"f","parameters":{}}]}`,
		`{"type":"namespace","name":"ns","description":"d","tools":[{"type":"namespace","name":"inner","tools":[{"type":"function","name":"f"}]}]}`,
		`{"type":"toolbox","name":"tb","tools":[{"type":"function","name":"f"}]}`,
		`{"type":"namespace","name":"ns","tools":[]}`,
		`{"type":"web_search"}`,
		`{"type":"mcp","server_label":"s","name":"m"}`,
		`{"type":"function","name":"f","defer_loading":true}`,
		`{"type":"function","name":"f","defer_loading":false}`,
		`{"type":"function","name":"f","defer_loading":null}`,
		`{"type":"function","name":"f","strict":"yes"}`,
		`{"type":"function","name":"f","Parameters":{}}`,
		`{"Type":"function","name":"f"}`,
		`{"type":"function","name":null}`,
		`{"type":"function","name":"f","format":{"type":"text"}}`,
		`{"type":"namespace","name":"ns","tools":[{"type":"custom","name":"c","format":{"type":"text"}}]}`,
		`{"type":"namespace","name":"ns","tools":[1]}`,
		`{"type":"namespace","name":"ns","tools":[null]}`,
		`{}`, `null`, `[]`, `1`, `"x"`,
		`{"type":"function","name":"f","parameters":{"a":1,}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		stack := []ContainerEntry{{Type: ToolTypeNamespace, Name: "outer"}}
		gotTools, gotLosses, gotErr := decodeToolItem(raw, append([]ContainerEntry(nil), stack...), "pre", "tools[0]", map[string]bool{})
		wantTools, wantLosses, wantErr := decodeToolItemLegacy(raw, append([]ContainerEntry(nil), stack...), "pre", "tools[0]", map[string]bool{})
		if (gotErr == nil) != (wantErr == nil) || (gotErr != nil && gotErr.Error() != wantErr.Error()) {
			t.Fatalf("error mismatch for %s:\n fast: %v\n legacy: %v", raw, gotErr, wantErr)
		}
		if !reflect.DeepEqual(gotTools, wantTools) {
			t.Fatalf("tools mismatch for %s:\n fast: %#v\n legacy: %#v", raw, gotTools, wantTools)
		}
		if !reflect.DeepEqual(gotLosses, wantLosses) {
			t.Fatalf("losses mismatch for %s:\n fast: %#v\n legacy: %#v", raw, gotLosses, wantLosses)
		}
	})
}
