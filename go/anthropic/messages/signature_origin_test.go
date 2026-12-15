package messages

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestAnthropicDecodeThinkingSignatureBindings(t *testing.T) {
	raw := []byte(`{"id":"r","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"plan","signature":"S"},{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}`)
	r, bs, _, err := DecodeResponseJSONWithSignatureBindings(raw)
	if err != nil || len(bs) != 1 || bs[0].Origin != ir.SignatureOriginAnthropic || !bs[0].Matches(ir.ResponseSignatureRef(0), r.Content[0]) {
		t.Fatal("missing thinking binding", err)
	}
	var wire Response
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	_, typed, _, err := DecodeResponseWithSignatureBindings(&wire)
	if err != nil || !slices.Equal(typed, bs) {
		t.Error("typed and JSON binding results differ", err)
	}
	d := NewStreamDecoder(WithSignatureBindings())
	for _, event := range []string{
		`{"type":"message_start","message":{"id":"r","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"S"}}`,
	} {
		if _, err := d.FeedJSON([]byte(event)); err != nil {
			t.Fatal(err)
		}
		if len(d.SignatureBindings()) != 0 {
			t.Fatal("published open thinking block")
		}
	}
	if _, err := d.FeedJSON([]byte(`{"type":"content_block_stop","index":0}`)); err != nil || !slices.Equal(d.SignatureBindings(), bs) {
		t.Fatal("wrong thinking delta binding", err)
	}
}
