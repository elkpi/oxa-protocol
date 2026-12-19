package gemini

import (
	"encoding/json"
	"slices"
	"strings"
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

func TestGeminiFailedBatchCommitsNothing(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings())
	feed := func(raw string) ([]ir.Event, error) {
		events, err := d.FeedJSON([]byte(raw))
		if err != nil {
			return nil, err
		}
		return events, nil
	}
	if _, err := feed(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}`); err != nil {
		t.Fatal(err)
	}
	_, err := feed(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}`)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatal("expected duplicate id error:", err)
	}
	if before := len(d.SignatureBindings()); before != 0 {
		t.Fatal("binding published on failed batch")
	}
	events, err := feed(`{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if start, ok := event.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok && tool.Signature != "" {
				t.Fatal("failed batch replayed a signed call")
			}
		}
	}
	if bs := d.SignatureBindings(); len(bs) != 0 {
		t.Fatal("binding published after rollback")
	}
	if len(d.Losses()) != 0 {
		t.Fatal("failed batch committed losses")
	}
}

func TestGeminiFailedBatchCanBeRetried(t *testing.T) {
	d := NewStreamDecoder(WithSignatureBindings())
	if _, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"x"}]}}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"},{"functionCall":{"id":"c","name":"f","args":{}}}]}}]}`)); err == nil {
		t.Fatal("expected duplicate id error")
	}
	if _, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":"T"}]}}]}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(`{"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, event := range events {
		if start, ok := event.(ir.ContentBlockStart); ok {
			if tool, ok := start.Block.(ir.ToolUseBlock); ok {
				calls++
				if tool.Signature != "T" {
					t.Fatal("retried call lost its signature")
				}
			}
		}
	}
	if calls != 1 {
		t.Fatal("expected exactly one replayed call, got", calls)
	}
	if bs := d.SignatureBindings(); len(bs) != 1 {
		t.Fatal("expected one binding after retry")
	}
	if len(d.Losses()) != 0 {
		t.Fatal("unexpected losses")
	}
}

func TestGeminiDuplicateSyntheticToolIDAcrossTurns(t *testing.T) {
	raw := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"Q"}]},{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"weather","input":"{}"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"A"}]}]},{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"clock","input":"{}"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"B"}]}]}]}`)
	request, err := ir.UnmarshalRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := EncodeRequestJSON(request); err == nil || !strings.Contains(err.Error(), "duplicate tool-use id") {
		t.Fatalf("expected duplicate tool-use id error, got %v", err)
	}
}
