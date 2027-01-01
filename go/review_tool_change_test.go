package oxa_test

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

func TestRequestEncodersRejectInvalidToolChanges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		encode func(*ir.Request) error
	}{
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
