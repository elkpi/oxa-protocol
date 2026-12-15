package gemini

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestGeminiDecodeResponseSignatureBindings(t *testing.T) {
	raw := []byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"plan","thought":true,"thoughtSignature":"A"},{"text":"answer"},{"text":"","thoughtSignature":"B"},{"functionCall":{"name":"f","args":{}},"thoughtSignature":"C"}]},"finishReason":"STOP"}]}`)
	resp, bindings, losses, err := DecodeResponseJSONWithSignatureBindings(raw, WithExpectedSignatureOrigin(ir.SignatureOriginAnthropic))
	if err != nil || len(losses) != 0 || len(bindings) != 3 || len(resp.Content) != 3 {
		t.Fatal("expected three native bindings after merging", err)
	}
	for i, b := range bindings {
		if b.Origin != ir.SignatureOriginGenerateContent || !b.Matches(ir.ResponseSignatureRef(i), resp.Content[i]) {
			t.Error("wrong native response binding", i)
		}
	}
	var wire Response
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	_, typed, _, err := DecodeResponseWithSignatureBindings(&wire)
	if err != nil || !slices.Equal(typed, bindings) {
		t.Error("typed and raw bindings differ", err)
	}
	if _, bs, _, err := DecodeResponseJSONWithSignatureBindings([]byte(`{"responseId":"r","responseId":"s"}`)); err == nil || len(bs) != 0 {
		t.Error("invalid raw input produced bindings")
	}
}

func TestGeminiStreamSignatureBindings(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		var opts []Option
		if enabled {
			opts = append(opts, WithSignatureBindings())
		}
		d := NewStreamDecoder(opts...)
		_, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"start"},{"text":"","thoughtSignature":"S"},{"functionCall":{"id":"c","name":"f","args":{"x":1}},"thoughtSignature":"T"}]}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if enabled && len(d.SignatureBindings()) != 1 {
			t.Fatal("buffered call published before finish or text not bound")
		}
		_, err = d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		bs := d.SignatureBindings()
		if !enabled {
			if len(bs) != 0 {
				t.Fatal("legacy collector enabled")
			}
			continue
		}
		if len(bs) != 2 || bs[0].Ref != ir.ResponseSignatureRef(0) || bs[0].SignatureFingerprint != ir.SignatureFingerprint("S") || bs[1].Ref != ir.ResponseSignatureRef(1) || bs[1].CallID != "c" || bs[1].CallFingerprint != ir.CallFingerprint("f", `{"x":1}`) {
			t.Fatal("wrong closed block metadata")
		}
		bs[0] = ir.SignatureBinding{}
		if d.SignatureBindings()[0].Origin != ir.SignatureOriginGenerateContent {
			t.Error("accessor exposed internal storage")
		}
	}
}
