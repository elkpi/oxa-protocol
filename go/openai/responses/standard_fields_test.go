package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func lossReasons(losses []ir.Loss) map[string]ir.LossReason {
	out := make(map[string]ir.LossReason, len(losses))
	for _, l := range losses {
		out[l.Path] = l.Reason
	}
	return out
}

func TestDecodeResponseReasoningContentAndSummary(t *testing.T) {
	cases := []struct {
		name       string
		reasoning  string
		wantBlocks []ir.ThinkingBlock
	}{
		{
			name:       "content-only",
			reasoning:  `{"type":"reasoning","id":"rs","content":[{"type":"reasoning_text","text":"step"}]}`,
			wantBlocks: []ir.ThinkingBlock{{Thinking: "step", Kind: ir.ThinkingKindReasoningText}},
		},
		{
			name:       "summary-only",
			reasoning:  `{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"sum"}]}`,
			wantBlocks: []ir.ThinkingBlock{{Thinking: "sum"}},
		},
		{
			name:      "both",
			reasoning: `{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"sum"}],"content":[{"type":"reasoning_text","text":"step"}]}`,
			wantBlocks: []ir.ThinkingBlock{
				{Thinking: "sum"},
				{Thinking: "step", Kind: ir.ThinkingKindReasoningText},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[` + tc.reasoning + `]}`)
			resp, losses, err := DecodeResponseJSON(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(losses) != 0 {
				t.Fatalf("losses = %+v", losses)
			}
			if len(resp.Content) != len(tc.wantBlocks) {
				t.Fatalf("content = %#v", resp.Content)
			}
			for i, want := range tc.wantBlocks {
				got, ok := resp.Content[i].(ir.ThinkingBlock)
				if !ok || got.Thinking != want.Thinking || got.Kind != want.Kind {
					t.Fatalf("content[%d] = %#v, want %#v", i, resp.Content[i], want)
				}
			}
		})
	}
}

func TestDecodeResponseReasoningContentUnknownMembers(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","content":[{"type":"reasoning_text","text":"ok","vendor":1},{"type":"vendor_part","text":"drop"}]}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("content = %#v", resp.Content)
	}
	if got, ok := resp.Content[0].(ir.ThinkingBlock); !ok || got.Thinking != "ok" || got.Kind != ir.ThinkingKindReasoningText {
		t.Fatalf("thinking = %#v", resp.Content[0])
	}
	byPath := lossReasons(losses)
	if byPath["output[0].content[0].vendor"] != ir.LossUnmappedField {
		t.Errorf("reasoning part unknown member loss = %+v", losses)
	}
	if byPath["output[0].content[1]"] != ir.LossUnsupportedSemantic {
		t.Errorf("unknown reasoning part loss = %+v", losses)
	}
	if len(losses) != 2 {
		t.Errorf("losses = %+v, want 2", losses)
	}
}

func TestDecodeRequestReasoningContentRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"role":"user","content":"hi"},{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"sum"}],"content":[{"type":"reasoning_text","text":"step"}],"encrypted_content":"enc"}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if len(req.Messages) != 2 || len(req.Messages[1].Content) != 3 {
		t.Fatalf("messages = %#v", req.Messages)
	}
	thinking := req.Messages[1].Content
	if got := thinking[0].(ir.ThinkingBlock); got.Thinking != "sum" || got.Kind != "" {
		t.Fatalf("summary block = %#v", got)
	}
	if got := thinking[1].(ir.ThinkingBlock); got.Thinking != "step" || got.Kind != ir.ThinkingKindReasoningText {
		t.Fatalf("content block = %#v", got)
	}
	if got := thinking[2].(ir.EncryptedContentBlock); got.Data != "enc" {
		t.Fatalf("encrypted block = %#v", got)
	}
	wire, encodeLosses, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(encodeLosses) != 0 {
		t.Fatalf("encode losses = %+v", encodeLosses)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"type":"reasoning"`,
		`"summary":[{"type":"output_text","text":"sum","annotations":[]}]`,
		`"content":[{"type":"reasoning_text","text":"step"}]`,
		`"encrypted_content":"enc"`,
	} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("encoded request missing %s: %s", want, encoded)
		}
	}
}

func TestDecodeRequestReasoningContentUnknownPart(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"role":"user","content":"hi"},{"type":"reasoning","id":"rs","content":[{"type":"vendor_part","text":"x"}]}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	byPath := lossReasons(losses)
	if byPath["input[1].content[0]"] != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", losses)
	}
	// The unsupported part leaves no reasoning content block behind.
	if len(req.Messages) != 1 {
		t.Fatalf("messages = %#v", req.Messages)
	}
}

func TestDecodeResponseMessagePhaseAndRoundTrip(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"m1","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"A","annotations":[]}]},{"type":"message","id":"m2","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"B","annotations":[]}]},{"type":"message","id":"m3","role":"assistant","phase":null,"content":[{"type":"output_text","text":"C","annotations":[]}]}]}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	wantPhases := []string{"commentary", "final_answer", ""}
	if len(resp.Content) != 3 {
		t.Fatalf("content = %#v", resp.Content)
	}
	for i, want := range wantPhases {
		block, ok := resp.Content[i].(ir.TextBlock)
		if !ok || block.Phase != want {
			t.Fatalf("content[%d] = %#v, want phase %q", i, resp.Content[i], want)
		}
	}

	wire, encodeLosses, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(encodeLosses) != 0 {
		t.Fatalf("encode losses = %+v", encodeLosses)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Output []struct {
			Type  string `json:"type"`
			Phase *string
			Text  string `json:"text"`
		} `json:"output"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Output) != 3 {
		t.Fatalf("output = %s", encoded)
	}
	for i, want := range []string{"commentary", "final_answer", ""} {
		item := decoded.Output[i]
		if item.Type != ItemTypeMessage {
			t.Fatalf("output[%d] = %s", i, encoded)
		}
		if want == "" {
			if item.Phase != nil {
				t.Fatalf("output[%d] phase = %q, want absent", i, *item.Phase)
			}
		} else if item.Phase == nil || *item.Phase != want {
			t.Fatalf("output[%d] phase = %v, want %q", i, item.Phase, want)
		}
	}
	round, roundLosses, err := DecodeResponseJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(roundLosses) != 0 {
		t.Fatalf("round losses = %+v", roundLosses)
	}
	for i, want := range wantPhases {
		if got := round.Content[i].(ir.TextBlock).Phase; got != want {
			t.Fatalf("round content[%d] phase = %q, want %q", i, got, want)
		}
	}
}

func TestDecodeMessagePhaseUnknownAndInvalid(t *testing.T) {
	unknown := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","phase":"draft","content":[{"type":"output_text","text":"A","annotations":[]}]}]}`)
	resp, losses, err := DecodeResponseJSON(unknown)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Content[0].(ir.TextBlock).Phase; got != "" {
		t.Fatalf("unknown phase carried as %q", got)
	}
	byPath := lossReasons(losses)
	if byPath["output[0].phase"] != ir.LossUnmappedValue {
		t.Fatalf("losses = %+v", losses)
	}
	if len(losses) != 1 {
		t.Fatalf("losses = %+v, want 1", losses)
	}

	invalid := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","phase":1,"content":[{"type":"output_text","text":"A","annotations":[]}]}]}`)
	if _, _, err := DecodeResponseJSON(invalid); err == nil {
		t.Fatal("non-string phase accepted")
	}
}

func TestRequestMessagePhaseRoundTrip(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"role":"user","content":"hi"},{"role":"assistant","phase":"commentary","content":"ack"}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if got := req.Messages[1].Content[0].(ir.TextBlock).Phase; got != ir.MessagePhaseCommentary {
		t.Fatalf("phase = %q", got)
	}
	wire, encodeLosses, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(encodeLosses) != 0 {
		t.Fatalf("encode losses = %+v", encodeLosses)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"phase":"commentary"`) {
		t.Fatalf("encoded request missing phase: %s", encoded)
	}

	unknown := []byte(`{"model":"m","input":[{"role":"user","content":"hi"},{"role":"assistant","phase":"draft","content":"ack"}]}`)
	_, unknownLosses, err := DecodeRequestJSON(unknown)
	if err != nil {
		t.Fatal(err)
	}
	if lossReasons(unknownLosses)["input[1].phase"] != ir.LossUnmappedValue {
		t.Fatalf("unknown request phase losses = %+v", unknownLosses)
	}
}

func TestDecodeResponseCacheWriteUsage(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK","annotations":[]}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":3}},"output_tokens_details":{"reasoning_tokens":1}}}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	details := resp.Usage.InputTokensDetails
	if details == nil || details.CachedTokens == nil || *details.CachedTokens != 2 ||
		details.CacheWriteTokens == nil || *details.CacheWriteTokens != 3 ||
		details.CacheWriteTokensDetails == nil ||
		details.CacheWriteTokensDetails.TTL30mTokens == nil || *details.CacheWriteTokensDetails.TTL30mTokens != 0 ||
		details.CacheWriteTokensDetails.TTL12hTokens == nil || *details.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("usage details = %#v", details)
	}
	if resp.Usage.OutputTokensDetails == nil || resp.Usage.OutputTokensDetails.ReasoningTokens == nil || *resp.Usage.OutputTokensDetails.ReasoningTokens != 1 {
		t.Fatalf("output details = %#v", resp.Usage.OutputTokensDetails)
	}

	// A partial TTL breakdown is accepted and absent TTL stays absent.
	partial := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":0,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":2,"cache_write_tokens_details":{"ttl_12h_tokens":2}}}}`)
	partialResp, partialLosses, err := DecodeResponseJSON(partial)
	if err != nil {
		t.Fatal(err)
	}
	if len(partialLosses) != 0 {
		t.Fatalf("partial losses = %+v", partialLosses)
	}
	pd := partialResp.Usage.InputTokensDetails.CacheWriteTokensDetails
	if pd == nil || pd.TTL30mTokens != nil || pd.TTL12hTokens == nil || *pd.TTL12hTokens != 2 {
		t.Fatalf("partial details = %#v", pd)
	}

	// Unknown extensions under the detail objects stay fail-closed.
	unknown := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":0,"input_tokens_details":{"cached_tokens":0,"vendor_tokens":7,"cache_write_tokens_details":{"ttl_5m_tokens":1,"ttl_12h_tokens":2}}}}`)
	unknownResp, unknownLosses, err := DecodeResponseJSON(unknown)
	if err != nil {
		t.Fatal(err)
	}
	byPath := lossReasons(unknownLosses)
	if byPath["usage.input_tokens_details.vendor_tokens"] != ir.LossUnmappedField ||
		byPath["usage.input_tokens_details.cache_write_tokens_details.ttl_5m_tokens"] != ir.LossUnmappedField {
		t.Fatalf("unknown usage losses = %+v", unknownLosses)
	}
	if unknownResp.Usage.InputTokensDetails.CacheWriteTokensDetails == nil ||
		unknownResp.Usage.InputTokensDetails.CacheWriteTokensDetails.TTL12hTokens == nil ||
		*unknownResp.Usage.InputTokensDetails.CacheWriteTokensDetails.TTL12hTokens != 2 {
		t.Fatalf("known usage fields dropped: %#v", unknownResp.Usage.InputTokensDetails)
	}
}

func TestEncodeResponseCacheWriteUsageRoundTrip(t *testing.T) {
	resp := &ir.Response{
		ID: "r", Model: "m", StopReason: ir.StopEndTurn,
		Content: []ir.Block{ir.TextBlock{Text: "OK"}},
		Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 5,
			InputTokensDetails: &ir.InputTokensDetails{
				CachedTokens:     ptr(int64(2)),
				CacheWriteTokens: ptr(int64(3)),
				CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{
					TTL30mTokens: ptr(int64(0)),
					TTL12hTokens: ptr(int64(3)),
				},
			},
		},
	}
	wire, losses, err := EncodeResponse(resp)
	if err != nil || len(losses) != 0 {
		t.Fatalf("encode: losses=%+v err=%v", losses, err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"cached_tokens":2`,
		`"cache_write_tokens":3`,
		`"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":3}`,
	} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("encoded missing %s: %s", want, encoded)
		}
	}
	back, backLosses, err := DecodeResponseJSON(encoded)
	if err != nil || len(backLosses) != 0 {
		t.Fatalf("decode back: losses=%+v err=%v", backLosses, err)
	}
	if d := back.Usage.InputTokensDetails; d == nil || d.CacheWriteTokens == nil || *d.CacheWriteTokens != 3 ||
		d.CacheWriteTokensDetails == nil || *d.CacheWriteTokensDetails.TTL30mTokens != 0 || *d.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("round-trip usage = %#v", back.Usage)
	}
}

func TestStreamDecoderReasoningContent(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.reasoning_summary_part.added","sequence_number":2,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":""}}`,
		`{"type":"response.reasoning_summary_text.delta","sequence_number":3,"output_index":0,"item_id":"rs","content_index":0,"delta":"sum"}`,
		`{"type":"response.reasoning_summary_text.done","sequence_number":4,"output_index":0,"item_id":"rs","content_index":0,"text":"sum"}`,
		`{"type":"response.reasoning_summary_part.done","sequence_number":5,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":"sum"}}`,
		`{"type":"response.content_part.added","sequence_number":6,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":""}}`,
		`{"type":"response.reasoning_text.delta","sequence_number":7,"output_index":0,"item_id":"rs","content_index":0,"delta":"step"}`,
		`{"type":"response.reasoning_text.done","sequence_number":8,"output_index":0,"item_id":"rs","content_index":0,"text":"step"}`,
		`{"type":"response.content_part.done","sequence_number":9,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":"step"}}`,
		`{"type":"response.output_item.done","sequence_number":10,"output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"sum"}],"content":[{"type":"reasoning_text","text":"step"}]}}`,
		`{"type":"response.completed","sequence_number":11,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"sum"}],"content":[{"type":"reasoning_text","text":"step"}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	}
	var all []ir.Event
	for _, raw := range events {
		got, err := d.FeedJSON([]byte(raw))
		if err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
		all = append(all, got...)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	var starts []ir.ContentBlockStart
	var deltas []ir.ContentBlockDelta
	for _, ev := range all {
		switch value := ev.(type) {
		case ir.ContentBlockStart:
			starts = append(starts, value)
		case ir.ContentBlockDelta:
			if _, ok := value.Delta.(ir.ThinkingDelta); ok {
				deltas = append(deltas, value)
			}
		}
	}
	if len(starts) != 2 {
		t.Fatalf("starts = %#v", starts)
	}
	if b := starts[0].Block.(ir.ThinkingBlock); b.Thinking != "" || b.Kind != "" {
		t.Fatalf("summary start block = %#v", b)
	}
	if b := starts[1].Block.(ir.ThinkingBlock); b.Thinking != "" || b.Kind != ir.ThinkingKindReasoningText {
		t.Fatalf("content start block = %#v", b)
	}
	if len(deltas) != 2 ||
		deltas[0].Delta.(ir.ThinkingDelta).Text != "sum" ||
		deltas[1].Delta.(ir.ThinkingDelta).Text != "step" {
		t.Fatalf("thinking deltas = %#v", deltas)
	}
}

func TestStreamDecoderReasoningTextDoneMismatchIsStructuralError(t *testing.T) {
	for name, events := range map[string][]string{
		"summary": {
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
			`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":""}}`,
			`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"sum"}`,
			`{"type":"response.reasoning_summary_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"other"}`,
		},
		"content": {
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
			`{"type":"response.content_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":""}}`,
			`{"type":"response.reasoning_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"step"}`,
			`{"type":"response.reasoning_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"other"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := NewStreamDecoder()
			if err := feedResponseStream(d, events); err == nil {
				t.Fatal("mismatched reasoning text.done accepted")
			}
		})
	}
}

func TestStreamDecoderReasoningSnapshotMismatchIsStructuralError(t *testing.T) {
	prefix := []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":""}}`,
		`{"type":"response.reasoning_text.delta","output_index":0,"item_id":"rs","content_index":0,"delta":"step"}`,
		`{"type":"response.reasoning_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"step"}`,
		`{"type":"response.content_part.done","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":"step"}}`,
	}
	t.Run("output_item.done", func(t *testing.T) {
		d := NewStreamDecoder()
		err := feedResponseStream(d, append(append([]string{}, prefix...),
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"changed"}]}}`,
		))
		if err == nil {
			t.Fatal("mismatched output_item.done reasoning snapshot accepted")
		}
	})
	t.Run("terminal", func(t *testing.T) {
		d := NewStreamDecoder()
		err := feedResponseStream(d, append(append([]string{}, prefix...),
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"step"}]}}`,
			`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"changed"}]}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		))
		if err == nil {
			t.Fatal("mismatched terminal reasoning snapshot accepted")
		}
	})
}

func TestStreamDecoderReasoningSnapshotOnlyLoss(t *testing.T) {
	d := NewStreamDecoder()
	if err := feedResponseStream(d, []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"only"}]}}`,
		`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"only"}]}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
	}); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Path != "output[0].summary[0]" ||
		d.Losses()[0].Reason != ir.LossUnsupportedSemantic ||
		d.Losses()[0].Detail != "Responses reasoning summary part appears only in the output item snapshot and is not decoded from the stream" {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamDecoderReasoningContentUnknownPart(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"vendor_part","text":""}}`,
		`{"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"rs","content_index":0,"part":{"type":"vendor_part","text":""}}`,
		`{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"vendor_part","text":""}]}}`,
		`{"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"vendor_part","text":""}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	}
	for _, raw := range events {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	byPath := lossReasons(d.Losses())
	if byPath["output[0].content[0]"] != ir.LossUnsupportedSemantic {
		t.Fatalf("losses = %+v", d.Losses())
	}
	if len(d.Losses()) != 1 {
		t.Fatalf("losses = %+v, want 1", d.Losses())
	}
}

func TestStreamDecoderMessagePhase(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg","role":"assistant","phase":"commentary","content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.delta","sequence_number":3,"output_index":0,"item_id":"msg","content_index":0,"delta":"hello"}`,
		`{"type":"response.output_text.done","sequence_number":4,"output_index":0,"item_id":"msg","content_index":0,"text":"hello"}`,
		`{"type":"response.content_part.done","sequence_number":5,"output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"hello","annotations":[]}}`,
		`{"type":"response.output_item.done","sequence_number":6,"output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"hello","annotations":[]}]}}`,
		`{"type":"response.completed","sequence_number":7,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"hello","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	}
	var all []ir.Event
	for _, raw := range events {
		got, err := d.FeedJSON([]byte(raw))
		if err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
		all = append(all, got...)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	var start ir.ContentBlockStart
	for _, ev := range all {
		if value, ok := ev.(ir.ContentBlockStart); ok {
			start = value
			break
		}
	}
	block, ok := start.Block.(ir.TextBlock)
	if !ok || block.Text != "" || block.Phase != ir.MessagePhaseCommentary {
		t.Fatalf("start block = %#v", start.Block)
	}
}

func TestStreamDecoderMessagePhaseUnknownAndLate(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		d := NewStreamDecoder()
		events := []string{
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","phase":"draft","content":[]}}`,
			`{"type":"response.content_part.added","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
			`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":""}`,
			`{"type":"response.content_part.done","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","content":[{"type":"output_text","text":"","annotations":[]}]}}`,
			`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		}
		for _, raw := range events {
			if _, err := d.FeedJSON([]byte(raw)); err != nil {
				t.Fatalf("feed %s: %v", raw, err)
			}
		}
		byPath := lossReasons(d.Losses())
		if byPath["output[0].phase"] != ir.LossUnmappedValue {
			t.Fatalf("losses = %+v", d.Losses())
		}
	})

	t.Run("late", func(t *testing.T) {
		d := NewStreamDecoder()
		events := []string{
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","content":[]}}`,
			`{"type":"response.content_part.added","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
			`{"type":"response.output_text.delta","output_index":0,"item_id":"msg","content_index":0,"delta":"hi"}`,
			`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":"hi"}`,
			`{"type":"response.content_part.done","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"hi","annotations":[]}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"hi","annotations":[]}]}}`,
			`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		}
		for _, raw := range events {
			if _, err := d.FeedJSON([]byte(raw)); err != nil {
				t.Fatalf("feed %s: %v", raw, err)
			}
		}
		byPath := lossReasons(d.Losses())
		if byPath["output[0].phase"] != ir.LossUnsupportedSemantic {
			t.Fatalf("losses = %+v", d.Losses())
		}
	})
}

func TestStreamEncoderReasoningContentAndPhase(t *testing.T) {
	e := NewStreamEncoder()
	apply := func(ev ir.Event) []*StreamEvent {
		out, losses, err := e.Apply(ev)
		if err != nil {
			t.Fatalf("apply %#v: %v", ev, err)
		}
		if len(losses) != 0 {
			t.Fatalf("apply %#v losses = %+v", ev, losses)
		}
		return out
	}
	var events []*StreamEvent
	events = append(events, apply(ir.MessageStart{ID: "r", Model: "m"})...)
	events = append(events, apply(ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Thinking: "", Kind: ir.ThinkingKindReasoningText}})...)
	events = append(events, apply(ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "step"}})...)
	events = append(events, apply(ir.ContentBlockStop{Index: 0})...)
	events = append(events, apply(ir.ContentBlockStart{Index: 1, Block: ir.TextBlock{Text: "", Phase: ir.MessagePhaseCommentary}})...)
	events = append(events, apply(ir.ContentBlockDelta{Index: 1, Delta: ir.TextDelta{Text: "A"}})...)
	events = append(events, apply(ir.ContentBlockStop{Index: 1})...)
	events = append(events, apply(ir.ContentBlockStart{Index: 2, Block: ir.TextBlock{Text: "", Phase: ir.MessagePhaseFinalAnswer}})...)
	events = append(events, apply(ir.ContentBlockDelta{Index: 2, Delta: ir.TextDelta{Text: "B"}})...)
	events = append(events, apply(ir.ContentBlockStop{Index: 2})...)
	events = append(events, apply(ir.MessageDelta{
		StopReason: ir.StopEndTurn,
		Usage: ir.Usage{
			InputTokens: 10, OutputTokens: 5,
			InputTokensDetails: &ir.InputTokensDetails{
				CachedTokens:     ptr(int64(2)),
				CacheWriteTokens: ptr(int64(3)),
				CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{
					TTL30mTokens: ptr(int64(0)),
					TTL12hTokens: ptr(int64(3)),
				},
			},
		},
	})...)
	apply(ir.MessageDone{})

	var reasoningAdded, reasoningPartAdded, reasoningTextDone bool
	var messageAddedPhases []string
	var outputDonePhases []string
	var final *Response
	for _, ev := range events {
		switch ev.Type {
		case EventTypeResponseOutputItemAdded:
			if ev.Item.Type == ItemTypeReasoning {
				reasoningAdded = true
			}
			if ev.Item.Type == ItemTypeMessage && ev.Item.Phase != nil {
				messageAddedPhases = append(messageAddedPhases, *ev.Item.Phase)
			}
		case EventTypeResponseContentPartAdded:
			if ev.Part.Type == PartTypeReasoningText {
				reasoningPartAdded = true
			}
		case EventTypeResponseReasoningTextDelta:
			if ev.Delta != "step" {
				t.Fatalf("reasoning delta = %q", ev.Delta)
			}
		case EventTypeResponseReasoningTextDone:
			reasoningTextDone = true
			if ev.Text != "step" {
				t.Fatalf("reasoning done text = %q", ev.Text)
			}
		case EventTypeResponseContentPartDone:
			if ev.Part.Type == PartTypeReasoningText && ev.Part.Annotations != nil {
				t.Fatalf("reasoning_text part emitted annotations: %#v", ev.Part)
			}
		case EventTypeResponseOutputItemDone:
			if ev.Item.Type == ItemTypeMessage && ev.Item.Phase != nil {
				outputDonePhases = append(outputDonePhases, *ev.Item.Phase)
			}
			if ev.Item.Type == ItemTypeReasoning && len(ev.Item.Content) == 0 {
				t.Fatalf("reasoning done item has no content: %#v", ev.Item)
			}
		case EventTypeResponseCompleted:
			final = ev.Response
		}
	}
	if !reasoningAdded || !reasoningPartAdded || !reasoningTextDone {
		t.Fatalf("reasoning lifecycle incomplete: added=%v part=%v done=%v", reasoningAdded, reasoningPartAdded, reasoningTextDone)
	}
	if strings.Join(messageAddedPhases, ",") != "commentary,final_answer" {
		t.Fatalf("message added phases = %v", messageAddedPhases)
	}
	if strings.Join(outputDonePhases, ",") != "commentary,final_answer" {
		t.Fatalf("message done phases = %v", outputDonePhases)
	}
	if final == nil {
		t.Fatal("missing terminal event")
	}
	if len(final.Output) != 3 {
		t.Fatalf("terminal output = %#v", final.Output)
	}
	if final.Usage == nil || final.Usage.InputTokenDetails == nil ||
		final.Usage.InputTokenDetails.CacheWriteTokens == nil || *final.Usage.InputTokenDetails.CacheWriteTokens != 3 ||
		final.Usage.InputTokenDetails.CacheWriteTokensDetails == nil ||
		final.Usage.InputTokenDetails.CacheWriteTokensDetails.TTL30mTokens == nil || *final.Usage.InputTokenDetails.CacheWriteTokensDetails.TTL30mTokens != 0 ||
		final.Usage.InputTokenDetails.CacheWriteTokensDetails.TTL12hTokens == nil || *final.Usage.InputTokenDetails.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("terminal usage = %#v", final.Usage)
	}
}

func TestStreamDecoderTerminalCacheWriteDetails(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":3}},"output_tokens_details":{"reasoning_tokens":1}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	usage := events[0].(ir.MessageDelta).Usage
	details := usage.InputTokensDetails
	if details == nil || details.CachedTokens == nil || *details.CachedTokens != 2 ||
		details.CacheWriteTokens == nil || *details.CacheWriteTokens != 3 ||
		details.CacheWriteTokensDetails == nil ||
		details.CacheWriteTokensDetails.TTL30mTokens == nil || *details.CacheWriteTokensDetails.TTL30mTokens != 0 ||
		details.CacheWriteTokensDetails.TTL12hTokens == nil || *details.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("terminal usage details = %#v", usage)
	}
	if usage.OutputTokensDetails == nil || usage.OutputTokensDetails.ReasoningTokens == nil || *usage.OutputTokensDetails.ReasoningTokens != 1 {
		t.Fatalf("terminal output details = %#v", usage.OutputTokensDetails)
	}
}

func TestCacheWriteUsageValidation(t *testing.T) {
	negative := int64(-1)
	for _, details := range []*ir.InputTokensDetails{
		{CachedTokens: ptr(int64(1)), CacheWriteTokens: &negative},
		{CachedTokens: ptr(int64(1)), CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL30mTokens: &negative}},
		{CachedTokens: ptr(int64(1)), CacheWriteTokensDetails: &ir.CacheWriteTokensDetails{TTL12hTokens: &negative}},
	} {
		if _, _, err := EncodeResponse(&ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokensDetails: details}}); err == nil {
			t.Errorf("negative cache-write usage accepted on encode: %#v", details)
		}
	}
	bad := []string{
		`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":0,"input_tokens_details":{"cached_tokens":1,"cache_write_tokens":-1}}}`,
		`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":0,"input_tokens_details":{"cached_tokens":1,"cache_write_tokens_details":{"ttl_12h_tokens":-1}}}}`,
		`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":0,"input_tokens_details":{"cached_tokens":1,"cache_write_tokens_details":1}}}`,
	}
	for _, raw := range bad {
		if _, _, err := DecodeResponseJSON([]byte(raw)); err == nil {
			t.Errorf("invalid cache-write usage accepted: %s", raw)
		}
	}
}

func TestStreamEncoderReasoningContentMixedWithSummary(t *testing.T) {
	e := NewStreamEncoder()
	apply := func(ev ir.Event) []*StreamEvent {
		out, losses, err := e.Apply(ev)
		if err != nil || len(losses) != 0 {
			t.Fatalf("apply %#v: losses=%+v err=%v", ev, losses, err)
		}
		return out
	}
	apply(ir.MessageStart{ID: "r", Model: "m"})
	summaryStart := apply(ir.ContentBlockStart{Index: 0, Block: ir.ThinkingBlock{Thinking: ""}})
	if len(summaryStart) == 0 || summaryStart[len(summaryStart)-1].Type != EventTypeResponseReasoningSummaryPartAdded {
		t.Fatalf("summary start = %#v", summaryStart)
	}
	apply(ir.ContentBlockDelta{Index: 0, Delta: ir.ThinkingDelta{Text: "S"}})
	apply(ir.ContentBlockStop{Index: 0})
	contentStart := apply(ir.ContentBlockStart{Index: 1, Block: ir.ThinkingBlock{Thinking: "", Kind: ir.ThinkingKindReasoningText}})
	if len(contentStart) == 0 || contentStart[len(contentStart)-1].Type != EventTypeResponseContentPartAdded {
		t.Fatalf("content start = %#v", contentStart)
	}
	var contentIndex int
	for _, ev := range contentStart {
		if ev.Type == EventTypeResponseContentPartAdded {
			contentIndex = ev.ContentIndex
		}
	}
	if contentIndex != 0 {
		t.Fatalf("reasoning content index = %d, want independent index 0", contentIndex)
	}
	apply(ir.ContentBlockDelta{Index: 1, Delta: ir.ThinkingDelta{Text: "R"}})
	apply(ir.ContentBlockStop{Index: 1})
	done := apply(ir.MessageDelta{StopReason: ir.StopEndTurn})
	var outputItemDone *OutputItem
	for _, ev := range done {
		if ev.Type == EventTypeResponseOutputItemDone && ev.Item.Type == ItemTypeReasoning {
			outputItemDone = ev.Item
		}
	}
	if outputItemDone == nil || len(outputItemDone.Summary) != 1 || outputItemDone.Summary[0].Text != "S" ||
		len(outputItemDone.Content) != 1 || outputItemDone.Content[0].Type != PartTypeReasoningText || outputItemDone.Content[0].Text != "R" {
		t.Fatalf("reasoning snapshot = %#v", outputItemDone)
	}
	apply(ir.MessageDone{})
}

func TestOutputContentReasoningTextWireShape(t *testing.T) {
	raw, err := json.Marshal(OutputContent{Type: PartTypeReasoningText, Text: "step"})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"type":"reasoning_text","text":"step"}` {
		t.Fatalf("reasoning_text wire = %s", raw)
	}
}

func TestStreamDecoderReasoningContentInitialPartText(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":"initial"}}`,
		`{"type":"response.reasoning_text.done","output_index":0,"item_id":"rs","content_index":0,"text":"initial"}`,
		`{"type":"response.content_part.done","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"reasoning_text","text":"initial"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","content":[{"type":"reasoning_text","text":"initial"}]}}`,
		`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
	}
	var start ir.ContentBlockStart
	for _, raw := range events {
		got, err := d.FeedJSON([]byte(raw))
		if err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
		for _, ev := range got {
			if value, ok := ev.(ir.ContentBlockStart); ok {
				start = value
			}
		}
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	block, ok := start.Block.(ir.ThinkingBlock)
	if !ok || block.Thinking != "initial" || block.Kind != ir.ThinkingKindReasoningText {
		t.Fatalf("start block = %#v", start.Block)
	}
}

func TestStreamDecoderReasoningSummaryInitialPartText(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
		`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":"early"}}`,
		`{"type":"response.reasoning_summary_part.done","output_index":0,"item_id":"rs","content_index":0,"part":{"type":"summary_text","text":"early"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","status":"completed","summary":[{"type":"summary_text","text":"early"}]}}`,
		`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
	}
	var start ir.ContentBlockStart
	for _, raw := range events {
		got, err := d.FeedJSON([]byte(raw))
		if err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
		for _, ev := range got {
			if value, ok := ev.(ir.ContentBlockStart); ok {
				start = value
			}
		}
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	block, ok := start.Block.(ir.ThinkingBlock)
	if !ok || block.Thinking != "early" || block.Kind != "" {
		t.Fatalf("start block = %#v", start.Block)
	}
	if len(d.Losses()) != 0 {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func responseStreamPhaseEvents(doneEvent, completedEvent string) []string {
	return []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":""}`,
		`{"type":"response.content_part.done","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		doneEvent,
		completedEvent,
	}
}

func feedResponseStream(d *StreamDecoder, events []string) error {
	for _, raw := range events {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			return err
		}
	}
	return nil
}

func TestStreamDecoderMessagePhaseDoneOnlyState(t *testing.T) {
	done := `{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"","annotations":[]}]}}`
	snapshot := func(phase string) string {
		return `{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"` + phase + `","content":[{"type":"output_text","text":"","annotations":[]}]}],"usage":{"input_tokens":0,"output_tokens":0}}}`
	}
	t.Run("matching terminal snapshot", func(t *testing.T) {
		d := NewStreamDecoder()
		if err := feedResponseStream(d, responseStreamPhaseEvents(done, snapshot("final_answer"))); err != nil {
			t.Fatal(err)
		}
		if len(d.Losses()) != 1 || d.Losses()[0].Path != "output[0].phase" ||
			d.Losses()[0].Reason != ir.LossUnsupportedSemantic {
			t.Fatalf("losses = %+v", d.Losses())
		}
	})
	t.Run("conflicting terminal snapshot", func(t *testing.T) {
		d := NewStreamDecoder()
		err := feedResponseStream(d, responseStreamPhaseEvents(done, snapshot("commentary")))
		if err == nil {
			t.Fatal("conflicting terminal message phase accepted")
		}
	})
}

func TestStreamDecoderMessagePhaseUnknownDoneDedup(t *testing.T) {
	done := `{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"draft","content":[{"type":"output_text","text":"","annotations":[]}]}}`
	completed := `{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"draft","content":[{"type":"output_text","text":"","annotations":[]}]}],"usage":{"input_tokens":0,"output_tokens":0}}}`
	d := NewStreamDecoder()
	if err := feedResponseStream(d, responseStreamPhaseEvents(done, completed)); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Path != "output[0].phase" ||
		d.Losses()[0].Reason != ir.LossUnmappedValue {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamDecoderMessagePhaseUnknownAddedThenRecognizedDone(t *testing.T) {
	d := NewStreamDecoder()
	events := []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","phase":"draft","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":""}`,
		`{"type":"response.content_part.done","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"","annotations":[]}]}}`,
		`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`,
	}
	if err := feedResponseStream(d, events); err != nil {
		t.Fatal(err)
	}
	reasons := map[ir.LossReason]bool{}
	for _, l := range d.Losses() {
		if l.Path == "output[0].phase" {
			reasons[l.Reason] = true
		}
	}
	if !reasons[ir.LossUnmappedValue] || !reasons[ir.LossUnsupportedSemantic] {
		t.Fatalf("losses = %+v", d.Losses())
	}
}

func TestStreamDecoderMessagePhaseRecognizedRequiresSnapshotMatch(t *testing.T) {
	added := `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","phase":"commentary","content":[]}}`
	partAdded := `{"type":"response.content_part.added","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`
	partDone := `{"type":"response.content_part.done","output_index":0,"item_id":"msg","content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`
	t.Run("done omits phase", func(t *testing.T) {
		d := NewStreamDecoder()
		err := feedResponseStream(d, []string{
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			added, partAdded,
			`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":""}`,
			partDone,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","content":[{"type":"output_text","text":"","annotations":[]}]}}`,
		})
		if err == nil {
			t.Fatal("missing done phase accepted after recognized added phase")
		}
	})
	t.Run("terminal omits phase", func(t *testing.T) {
		d := NewStreamDecoder()
		err := feedResponseStream(d, []string{
			`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
			added, partAdded,
			`{"type":"response.output_text.done","output_index":0,"item_id":"msg","content_index":0,"text":""}`,
			partDone,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"","annotations":[]}]}}`,
			`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg","role":"assistant","status":"completed","content":[{"type":"output_text","text":"","annotations":[]}]}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		})
		if err == nil {
			t.Fatal("missing terminal phase accepted after recognized streamed phase")
		}
	})
}

func TestRequestMessagePhaseEmptyAndNoCarrier(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"message","role":"user","phase":"commentary","content":[]},{"type":"message","role":"user","phase":"final_answer","content":[{"type":"input_image","image_url":"https://example.test/i.jpg"}]},{"type":"message","role":"assistant","phase":"commentary","content":[]}]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) != 2 {
		t.Fatalf("messages = %#v", req.Messages)
	}
	block, ok := req.Messages[0].Content[0].(ir.TextBlock)
	if !ok || block.Text != "" || block.Phase != ir.MessagePhaseCommentary {
		t.Fatalf("empty user message block = %#v", req.Messages[0].Content)
	}
	image, ok := req.Messages[1].Content[0].(ir.ImageBlock)
	if !ok || image.URL != "https://example.test/i.jpg" {
		t.Fatalf("image-only user message = %#v", req.Messages[1].Content)
	}
	byPath := lossReasons(losses)
	if byPath["input[1].phase"] != ir.LossUnmappedField || byPath["input[2].phase"] != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
	if _, exists := byPath["input[0].phase"]; exists {
		t.Fatalf("unexpected empty-message phase loss: %+v", losses)
	}
}

func TestResponsesEncodeNestedToolResultPhase(t *testing.T) {
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{ir.ToolResultBlock{
				ToolUseID: "call_1",
				Content:   []ir.Block{ir.TextBlock{Text: "ok", Phase: ir.MessagePhaseCommentary}},
			}},
		}},
	}
	_, losses, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if lossReasons(losses)["messages[0].content[0].content[0].phase"] != ir.LossUnmappedField {
		t.Fatalf("losses = %+v", losses)
	}
	invalid := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Content: []ir.Block{ir.ToolResultBlock{
				ToolUseID: "call_1",
				Content:   []ir.Block{ir.TextBlock{Text: "ok", Phase: "vendor"}},
			}},
		}},
	}
	if _, _, err := EncodeRequest(invalid); err == nil {
		t.Fatal("invalid nested tool-result phase accepted")
	}
}
