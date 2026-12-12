package chatcompletions

import (
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestDecodeJSONRejectsDuplicateObjectKeys(t *testing.T) {
	request := []byte(`{"model":"m","model":"other","messages":[{"role":"user","content":"hi"}]}`)
	if _, _, err := DecodeRequestJSON(request); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("request error = %v, want duplicate object key", err)
	}
	response := []byte(`{"id":"r","id":"dup","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
	if _, _, err := DecodeResponseJSON(response); err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("response error = %v, want duplicate object key", err)
	}
}

// Standard Chat response members the IR does not model are reported with
// unmapped-standard-field; a member no protocol schema declares stays
// unmapped-field (spec/02 s4.1, spec/10 s4).
func TestDecodeResponseStandardMembersAreDistinguishedFromUnknown(t *testing.T) {
	body := []byte(`{"id":"c","object":"chat.completion","created":1,"model":"m","service_tier":"default","system_fingerprint":"fp","vendor_extension":true,"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"logprobs":{"content":[{"token":"OK","top_logprobs":[]}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"cached_tokens":4,"text_tokens":10},"completion_tokens_details":{"reasoning_tokens":1,"accepted_prediction_tokens":0}}}`)
	resp, losses, err := DecodeResponseJSON(body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokensDetails == nil || *resp.Usage.InputTokensDetails.CachedTokens != 4 {
		t.Fatalf("cached tokens were not mapped: %#v", resp.Usage)
	}
	byPath := map[string]ir.LossReason{}
	for _, l := range losses {
		byPath[l.Path] = l.Reason
	}
	for _, path := range []string{
		"service_tier",
		"system_fingerprint",
		"choices[0].logprobs",
		"usage.prompt_tokens_details.text_tokens",
		"usage.completion_tokens_details.accepted_prediction_tokens",
	} {
		if byPath[path] != ir.LossUnmappedStandardField {
			t.Errorf("%s reason = %q, want unmapped-standard-field (losses %+v)", path, byPath[path], losses)
		}
	}
	if byPath["vendor_extension"] != ir.LossUnmappedField {
		t.Errorf("vendor_extension reason = %q, want unmapped-field", byPath["vendor_extension"])
	}
	// A standard member is one loss whatever its inner structure.
	if _, ok := byPath["choices[0].logprobs.content"]; ok {
		t.Errorf("logprobs content was audited separately: %+v", losses)
	}
}

// A stream chunk carries the response members at its own root and reports
// standard members the same way a response does (spec/02 s4.1).
func TestStreamChunkStandardMembersAreDistinguishedFromUnknown(t *testing.T) {
	raw := `{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","service_tier":"default","vendor_extension":1,"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"prompt_tokens_details":{"cached_tokens":0,"text_tokens":1}}}`
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]ir.LossReason{}
	for _, l := range d.Losses() {
		byPath[l.Path] = l.Reason
	}
	for _, path := range []string{"service_tier", "usage.prompt_tokens_details.text_tokens"} {
		if byPath[path] != ir.LossUnmappedStandardField {
			t.Errorf("%s reason = %q, want unmapped-standard-field (losses %+v)", path, byPath[path], d.Losses())
		}
	}
	if byPath["vendor_extension"] != ir.LossUnmappedField {
		t.Errorf("vendor_extension reason = %q, want unmapped-field", byPath["vendor_extension"])
	}
}
