package oxa_test

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

func TestRequestEncodersRejectInvalidToolChanges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		encode func(*ir.Request) error
	}{
		{"chatcompletions", func(req *ir.Request) error { _, _, err := chatcompletions.EncodeRequest(req); return err }},
		{"responses", func(req *ir.Request) error { _, _, err := responses.EncodeRequest(req); return err }},
		{"anthropic", func(req *ir.Request) error { _, _, err := messages.EncodeRequest(req); return err }},
		{"interactions", func(req *ir.Request) error { _, _, err := interactions.EncodeRequestJSON(req); return err }},
		{"gemini", func(req *ir.Request) error { _, _, err := gemini.EncodeRequest(req); return err }},
		{"jev", func(req *ir.Request) error { _, _, err := jev.EncodeRequest(req); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, bad := range []string{"position", "both-targets"} {
				t.Run(bad, func(t *testing.T) {
					req, _, err := jev.DecodeRequestJSON([]byte(`{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}`))
					if err != nil {
						t.Fatal(err)
					}
					if err := tc.encode(req); err != nil {
						t.Fatalf("%s rejects valid baseline request: %v", tc.name, err)
					}
					group := ir.ToolChangeGroup{MessageIndex: 1, ContentIndex: -1, Parts: []ir.ToolChangePart{{
						Type: ir.ToolChangePartTypeToolChange,
						Change: &ir.ToolChange{Op: ir.ToolChangeOpAdd, Tool: &ir.Tool{
							Name: "f", InputSchema: json.RawMessage(`{}`),
						}},
					}}}
					if bad == "position" {
						group.MessageIndex = len(req.Messages) + 1
					} else {
						group.Parts[0].Change.Ref = &ir.ToolChangeRef{Type: ir.ToolChangeRefTypeToolReference, Name: "f"}
					}
					req.ToolChangeGroups = []ir.ToolChangeGroup{group}
					if err := tc.encode(req); err == nil {
						t.Fatalf("%s accepted invalid tool change %s", tc.name, bad)
					}
				})
			}
		})
	}
}

func TestRequestEncodersRejectInvalidCompactionItems(t *testing.T) {
	for _, tc := range []struct {
		name   string
		encode func(*ir.Request) error
	}{
		{"chatcompletions", func(req *ir.Request) error { _, _, err := chatcompletions.EncodeRequest(req); return err }},
		{"responses", func(req *ir.Request) error { _, _, err := responses.EncodeRequest(req); return err }},
		{"anthropic", func(req *ir.Request) error { _, _, err := messages.EncodeRequest(req); return err }},
		{"interactions", func(req *ir.Request) error { _, _, err := interactions.EncodeRequestJSON(req); return err }},
		{"gemini", func(req *ir.Request) error { _, _, err := gemini.EncodeRequest(req); return err }},
		{"jev", func(req *ir.Request) error { _, _, err := jev.EncodeRequest(req); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _, err := jev.DecodeRequestJSON([]byte(`{"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}}`))
			if err != nil {
				t.Fatal(err)
			}
			valid := *base
			valid.CompactionItems = []ir.CompactionItem{{EncryptedContent: "cipher", AfterMessage: -1}}
			if err := tc.encode(&valid); err != nil {
				t.Fatalf("%s rejects valid compaction item: %v", tc.name, err)
			}
			for _, invalid := range []struct {
				label string
				item  ir.CompactionItem
			}{
				{"after_message=-2", ir.CompactionItem{EncryptedContent: "cipher", AfterMessage: -2}},
				{"after_message=len(messages)", ir.CompactionItem{EncryptedContent: "cipher", AfterMessage: len(base.Messages)}},
				{"empty encrypted_content", ir.CompactionItem{EncryptedContent: "", AfterMessage: -1}},
			} {
				req := *base
				req.CompactionItems = []ir.CompactionItem{invalid.item}
				if err := tc.encode(&req); err == nil {
					t.Fatalf("%s accepted invalid compaction item %s", tc.name, invalid.label)
				}
			}
		})
	}
}
