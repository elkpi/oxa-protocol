package chatcompletions

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestChatDecodeSignatureBindingsRequireDeclaration(t *testing.T) {
	raw := []byte(`{"id":"r","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok","tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":"{}"},"extra_content":{"google":{"thought_signature":"S"}}}]},"finish_reason":"tool_calls"}]}`)
	var wire Response
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		opts []Option
		want int
	}{
		{nil, 0}, {[]Option{WithSignatureBindings()}, 0}, {[]Option{WithExpectedSignatureOrigin("google")}, 0},
		{[]Option{WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent)}, 1},
	} {
		r, bs, ls, err := DecodeResponseJSONWithSignatureBindings(raw, tc.opts...)
		if err != nil || len(ls) != 0 || len(bs) != tc.want || r.Content[1].(ir.ToolUseBlock).Signature != "S" {
			t.Fatal("bad declared response", err)
		}
		if tc.want == 1 && (bs[0].Origin != ir.SignatureOriginGenerateContent || !bs[0].Matches(ir.ResponseSignatureRef(1), r.Content[1])) {
			t.Error("wrong block binding")
		}
		_, typed, _, err := DecodeResponseWithSignatureBindings(&wire, tc.opts...)
		if err != nil || !slices.Equal(typed, bs) {
			t.Error("typed and JSON binding results differ", err)
		}
	}
}

func TestChatStreamSignatureBindingsAtStop(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings(), WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent))
	for _, raw := range []string{
		`{"id":"r","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}`,
		`{"id":"r","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{"}}]}}]}`,
		`{"id":"r","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"},"extra_content":{"google":{"thought_signature":"S"}}}]},"finish_reason":"tool_calls"}]}`,
	} {
		var chunk Chunk
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Feed(&chunk); err != nil {
			t.Fatal(err)
		}
		if len(d.SignatureBindings()) != 0 {
			t.Error("published open block")
		}
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	bs := d.SignatureBindings()
	if len(bs) != 1 || bs[0].Ref != ir.ResponseSignatureRef(1) || bs[0].CallFingerprint != ir.CallFingerprint("f", "{}") || bs[0].SignatureFingerprint != ir.SignatureFingerprint("S") {
		t.Fatal("wrong streamed binding")
	}
}
