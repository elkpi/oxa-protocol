package interactions

import (
	"slices"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestInteractionsDecodeThoughtSignatureBindings(t *testing.T) {
	r, bs, _, err := DecodeResponseJSONWithSignatureBindings([]byte(`{"id":"r","model":"m","status":"completed","steps":[{"type":"thought","signature":"S"}]}`))
	if err != nil || len(bs) != 1 || bs[0].Origin != ir.SignatureOriginInteractions || !bs[0].Matches(ir.ResponseSignatureRef(0), r.Content[0]) {
		t.Fatal("missing native thought binding", err)
	}
	d := NewStreamDecoder(WithSignatureBindings(), WithTerminalFacts())
	for _, event := range []string{
		`{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}`,
		`{"event_type":"step.start","index":4,"step":{"type":"thought"}}`,
		`{"event_type":"step.delta","index":4,"delta":{"type":"thought_signature","signature":"S"}}`,
	} {
		if _, err := d.FeedJSON([]byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"step.stop","index":5}`)); err == nil || len(d.SignatureBindings()) != 0 {
		t.Error("published on failed stop")
	}
	if _, err := d.FeedJSON([]byte(`{"event_type":"step.stop","index":4}`)); err != nil || !slices.Equal(bs, d.SignatureBindings()) {
		t.Fatal("failed to bind at IR index", err)
	}
	for _, event := range []string{
		`{"event_type":"step.start","index":7,"step":{"type":"function_call","id":"call","name":"f"}}`,
		`{"event_type":"step.delta","index":7,"delta":{"type":"arguments_delta","arguments":"{ }"}}`,
		`{"event_type":"step.delta","index":7,"delta":{"type":"thought_signature","signature":"T"}}`,
		`{"event_type":"step.stop","index":7}`,
	} {
		if _, err := d.FeedJSON([]byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	bs = d.SignatureBindings()
	if len(bs) != 2 || bs[1].Origin != ir.SignatureOriginInteractions || bs[1].Ref != ir.ResponseSignatureRef(1) || bs[1].CallFingerprint != ir.CallFingerprint("f", "{ }") || bs[1].SignatureFingerprint != ir.SignatureFingerprint("T") {
		t.Fatal("wrong buffered function binding")
	}
}
