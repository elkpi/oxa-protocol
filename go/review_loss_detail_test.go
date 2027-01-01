package oxa_test

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

func assertLossDetail(t *testing.T, losses []ir.Loss, path, want string) {
	t.Helper()
	for _, loss := range losses {
		if loss.Path == path {
			if loss.Detail != want {
				t.Fatalf("%s detail = %q, want %q", path, loss.Detail, want)
			}
			return
		}
	}
	t.Fatalf("missing loss at %s: %+v", path, losses)
}

func TestRequestEncodersUseFixedLossDetails(t *testing.T) {
	annotation := ir.NativeAnnotation{
		Source: "anthropic",
		Kind:   "cache_control",
		Value:  `{"type":"ephemeral"}`,
	}
	t.Run("interactions", func(t *testing.T) {
		req := &ir.Request{
			Model:  "m",
			System: []ir.SystemBlock{{Text: "sys", Native: []ir.NativeAnnotation{annotation}}},
			Messages: []ir.Message{{
				Role: ir.RoleUser,
				Content: []ir.Block{
					ir.CompactionBlock{},
					ir.TextBlock{Text: "hi"},
				},
			}},
			Metadata:        map[string]string{"user_id": "opaque"},
			CompactionItems: []ir.CompactionItem{{EncryptedContent: "cipher", AfterMessage: -1}},
			ToolChangeGroups: []ir.ToolChangeGroup{{
				MessageIndex: 1,
				ContentIndex: -1,
				Parts: []ir.ToolChangePart{{
					Type: ir.ToolChangePartTypeToolChange,
					Change: &ir.ToolChange{
						Op: ir.ToolChangeOpAdd,
						Tool: &ir.Tool{
							Name:        "f",
							InputSchema: json.RawMessage(`{"type":"object"}`),
							Native:      []ir.NativeAnnotation{annotation},
						},
						Extra: map[string]json.RawMessage{"future": json.RawMessage(`true`)},
					},
				}},
			}},
		}
		_, losses, err := interactions.EncodeRequestJSON(req)
		if err != nil {
			t.Fatal(err)
		}
		assertLossDetail(t, losses, "system[0].native[0]", "Interactions has no native annotation representation")
		assertLossDetail(t, losses, "messages[0].content[0]", "Anthropic compaction block cannot be represented on the target face")
		assertLossDetail(t, losses, "metadata", "Interactions has no metadata field")
		assertLossDetail(t, losses, "compaction_items[0]", ir.CompactionItemLossDetail)
		assertLossDetail(t, losses, "tool_change_groups[0].parts[0].change.tool.native[0]", "Interactions has no native annotation representation")
		assertLossDetail(t, losses, "tool_change_groups[0].parts[0].change.extra", "source-native tool change extension cannot be represented on the target face")
	})
	t.Run("gemini", func(t *testing.T) {
		req := &ir.Request{
			Model:  "m",
			System: []ir.SystemBlock{{Text: "sys", Native: []ir.NativeAnnotation{annotation}}},
			Messages: []ir.Message{{
				Role: ir.RoleUser,
				Content: []ir.Block{
					ir.CompactionBlock{},
					ir.TextBlock{Text: "hi"},
				},
			}},
			CompactionItems: []ir.CompactionItem{{EncryptedContent: "cipher", AfterMessage: -1}},
		}
		_, losses, err := gemini.EncodeRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		assertLossDetail(t, losses, "system[0].native.cache_control", "Gemini cache_control has no IR equivalent")
		assertLossDetail(t, losses, "messages[0].content[0]", "Anthropic compaction block cannot be represented on the target face")
		assertLossDetail(t, losses, "compaction_items[0]", ir.CompactionItemLossDetail)
	})
	t.Run("jev", func(t *testing.T) {
		req, _, err := jev.DecodeRequestJSON([]byte(`{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.System = []ir.SystemBlock{{Text: "sys", Native: []ir.NativeAnnotation{annotation}}}
		req.CompactionItems = []ir.CompactionItem{{EncryptedContent: "cipher", AfterMessage: 0}}
		_, losses, err := jev.EncodeRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		assertLossDetail(t, losses, "system[0].native[0]", "Jev has no native annotation representation")
		assertLossDetail(t, losses, "compaction_items[0]", ir.CompactionItemLossDetail)
	})
}
