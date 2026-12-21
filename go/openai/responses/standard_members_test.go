package responses

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// loadStreamVectorEvents reads the input events of a shared stream vector so
// the ordered-loss regression tests exercise the same source document as the
// golden set.
func loadStreamVectorEvents(t *testing.T, name string) []json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "vectors", "responses", "stream", name+".json"))
	if err != nil {
		t.Fatalf("read vector %s: %v", name, err)
	}
	var vector struct {
		Input struct {
			Events []json.RawMessage `json:"events"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatalf("parse vector %s: %v", name, err)
	}
	if len(vector.Input.Events) == 0 {
		t.Fatalf("vector %s has no input events", name)
	}
	return vector.Input.Events
}

// The Responses schema spells the usage detail members input_tokens_details
// and output_tokens_details; both spellings decode to the same IR fields
// (spec/11 s4).
func TestDecodeResponseUsageDetailSpellings(t *testing.T) {
	for _, spelling := range []struct{ input, output string }{
		{"input_tokens_details", "output_tokens_details"},
		{"input_token_details", "output_token_details"},
	} {
		raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":60,"output_tokens":30,"total_tokens":90,"` +
			spelling.input + `":{"cached_tokens":50},"` + spelling.output + `":{"reasoning_tokens":20}}}`)
		resp, losses, err := DecodeResponseJSON(raw)
		if err != nil {
			t.Fatalf("%s: %v", spelling.input, err)
		}
		if resp.Usage.InputTokensDetails == nil || *resp.Usage.InputTokensDetails.CachedTokens != 50 ||
			resp.Usage.OutputTokensDetails == nil || *resp.Usage.OutputTokensDetails.ReasoningTokens != 20 {
			t.Fatalf("%s: usage details were not mapped: %#v", spelling.input, resp.Usage)
		}
		if len(losses) != 0 {
			t.Fatalf("%s: losses = %+v", spelling.input, losses)
		}
	}
}

func TestEncodeResponseEmitsProtocolUsageDetailSpelling(t *testing.T) {
	cached, reasoning := int64(50), int64(20)
	resp := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Usage: ir.Usage{
		InputTokensDetails:  &ir.InputTokensDetails{CachedTokens: &cached},
		OutputTokensDetails: &ir.OutputTokensDetails{ReasoningTokens: &reasoning},
	}}
	wire, _, err := EncodeResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	out := string(encoded)
	if !strings.Contains(out, `"input_tokens_details":{"cached_tokens":50}`) || !strings.Contains(out, `"output_tokens_details":{"reasoning_tokens":20}`) {
		t.Fatalf("expected the protocol's usage detail spelling, got %s", out)
	}
	if strings.Contains(out, "input_token_details") || strings.Contains(out, "output_token_details") {
		t.Fatalf("emitted the spelling the protocol does not define: %s", out)
	}
}

// Standard Responses response members the IR does not model are reported with
// unmapped-standard-field; a member no protocol schema declares stays
// unmapped-field. Cache-write usage details are modeled since 4.2.0.
func TestDecodeResponseStandardMembersAreDistinguishedFromUnknown(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","service_tier":"default","vendor_extension":true,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":60,"output_tokens":30,"total_tokens":90,"input_tokens_details":{"cached_tokens":50,"cache_write_tokens":5,"cache_write_tokens_details":{"ttl_12h_tokens":3}}}}`)
	resp, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.InputTokensDetails == nil || *resp.Usage.InputTokensDetails.CachedTokens != 50 ||
		resp.Usage.InputTokensDetails.CacheWriteTokens == nil || *resp.Usage.InputTokensDetails.CacheWriteTokens != 5 ||
		resp.Usage.InputTokensDetails.CacheWriteTokensDetails == nil ||
		resp.Usage.InputTokensDetails.CacheWriteTokensDetails.TTL12hTokens == nil ||
		*resp.Usage.InputTokensDetails.CacheWriteTokensDetails.TTL12hTokens != 3 {
		t.Fatalf("cache-write tokens were not mapped: %#v", resp.Usage)
	}
	byPath := map[string]ir.LossReason{}
	for _, l := range losses {
		byPath[l.Path] = l.Reason
	}
	if byPath["service_tier"] != ir.LossUnmappedStandardField {
		t.Errorf("service_tier reason = %q, want unmapped-standard-field (losses %+v)", byPath["service_tier"], losses)
	}
	if byPath["vendor_extension"] != ir.LossUnmappedField {
		t.Errorf("vendor_extension reason = %q, want unmapped-field", byPath["vendor_extension"])
	}
	if len(losses) != 2 {
		t.Errorf("losses = %+v, want exactly two", losses)
	}
}

// A stream event that carries a response reports its standard members the
// same way a response does (spec/02 s4.1).
func TestStreamEventStandardMembersAreDistinguishedFromUnknown(t *testing.T) {
	raw := `{"type":"response.completed","sequence_number":3,"response":{"id":"r","object":"response","status":"completed","model":"m","service_tier":"default","vendor_extension":1,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,"input_tokens_details":{"cached_tokens":5,"cache_write_tokens":2}}}}`
	d := NewStreamDecoder()
	// A response lifecycle must start with response.created (INV-5).
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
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
	if byPath["response.service_tier"] != ir.LossUnmappedStandardField {
		t.Errorf("response.service_tier reason = %q, want unmapped-standard-field (losses %+v)", byPath["response.service_tier"], d.Losses())
	}
	if byPath["response.vendor_extension"] != ir.LossUnmappedField {
		t.Errorf("response.vendor_extension reason = %q, want unmapped-field", byPath["response.vendor_extension"])
	}
	// Losses keep source encounter order; the shared vector set compares them
	// as an unordered set, so this assertion is the ordering guard.
	wantOrder := []string{"response.service_tier", "response.vendor_extension"}
	if len(d.Losses()) != len(wantOrder) {
		t.Fatalf("losses = %+v, want %d", d.Losses(), len(wantOrder))
	}
	for i, path := range wantOrder {
		if d.Losses()[i].Path != path {
			t.Fatalf("loss[%d] path = %q, want %q (losses %+v)", i, d.Losses()[i].Path, path, d.Losses())
		}
	}
}

// Terminal status losses are rooted at the event's response member, so a
// root extension cannot steal their position (spec/11 s4).
func TestStreamTerminalLossesAnchorAtResponse(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	_, err := d.FeedJSON([]byte(`{"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"boom"},"service_tier":"default","output":[]},"vendor_extra":null}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"response.error", "response.service_tier", "vendor_extra"}
	if len(d.Losses()) != len(want) {
		t.Fatalf("losses = %+v, want %d", d.Losses(), len(want))
	}
	for i, path := range want {
		if d.Losses()[i].Path != path {
			t.Fatalf("loss[%d] path = %q, want %q (losses %+v)", i, d.Losses()[i].Path, path, d.Losses())
		}
	}
}

// A case-variant usage member is audited but cannot override the exact one.
func TestStreamCaseVariantUsageMemberDoesNotOverride(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	events, err := d.FeedJSON([]byte(`{"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":1,"input_tokens_details":{"cached_tokens":5},"Input_Tokens_Details":"ignored"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[0].(ir.MessageDelta).Usage.InputTokensDetails == nil || *events[0].(ir.MessageDelta).Usage.InputTokensDetails.CachedTokens != 5 {
		t.Fatalf("case-variant usage overrode the exact member: %+v", events)
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Path != "response.usage.Input_Tokens_Details" || d.Losses()[0].Reason != ir.LossUnmappedField {
		t.Fatalf("losses = %+v, want one unmapped-field at response.usage.Input_Tokens_Details", d.Losses())
	}
}

// A skipped item's lifecycle identity survives event filtering, so descendant
// matching still validates it (spec/20 N-S-3).
func TestStreamSkippedItemIdentitySurvivesFiltering(t *testing.T) {
	created := []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)
	// Matching identity: the done event is absorbed.
	d := NewStreamDecoder()
	if _, err := d.FeedJSON(created); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"fco_1","call_id":"call_1","status":"in_progress"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"fco_1","call_id":"call_1","status":"completed","output":"done"}}`)); err != nil {
		t.Fatalf("matching identity rejected: %v", err)
	}
	// Mismatched identity: the done event is a structural error.
	d2 := NewStreamDecoder()
	if _, err := d2.FeedJSON(created); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"fco_1","call_id":"call_1","status":"in_progress"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.FeedJSON([]byte(`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"fco_2","call_id":"call_2","status":"completed","output":"done"}}`)); err == nil {
		t.Fatal("mismatched identity accepted")
	}
}

// A streamed unsupported part anchors its semantic loss at the part's source
// position; a literal root key that spells the logical path cannot steal it
// (spec/02 s4.1 rule 6).
func TestStreamPartLossAnchorsAtSource(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"output_image"},"vendor_extra":null,"output[0].content[0]":null}`)); err != nil {
		t.Fatal(err)
	}
	want := []string{"output[0].content[0]", "vendor_extra", "output[0].content[0]"}
	if len(d.Losses()) != len(want) {
		t.Fatalf("losses = %+v, want %d", d.Losses(), len(want))
	}
	for i, path := range want {
		if d.Losses()[i].Path != path {
			t.Fatalf("loss[%d] path = %q, want %q (losses %+v)", i, d.Losses()[i].Path, path, d.Losses())
		}
	}
	if d.Losses()[0].Reason != ir.LossUnsupportedSemantic || d.Losses()[2].Reason != ir.LossUnmappedField {
		t.Fatalf("reasons = %+v, want semantic then unmapped", d.Losses())
	}
}

// A case-variant key on an unknown event cannot redirect it to a terminal
// type; it stays one unsupported unknown event and later events still flow
// (spec/20 N-S-3).
func TestStreamUnknownEventCaseVariantDoesNotTerminate(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"vendor.notice","Type":"response.completed","response":{"id":"r","object":"response","status":"completed","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 1 || d.Losses()[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("unknown event losses = %+v, want one unsupported-semantic", d.Losses())
	}
	events, err := d.FeedJSON([]byte(`{"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[]}}`))
	if err != nil {
		t.Fatalf("real terminal after unknown event: %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("terminal events = %+v, want MessageDelta and MessageDone", events)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatal(err)
	}
}

// A skipped part's whole-block loss absorbs unmodeled fields inside that
// part; a root extension keeps its own loss (spec/02 §4).
func TestStreamPartLossAbsorbsPartMembers(t *testing.T) {
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_detail":null},"vendor_added":null}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_done":null}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no","vendor_detail":null}]}}`)); err != nil {
		t.Fatal(err)
	}
	if len(d.Losses()) != 2 {
		t.Fatalf("losses = %+v, want 2", d.Losses())
	}
	if d.Losses()[0].Path != "output[0].content[0]" || d.Losses()[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("block loss = %+v", d.Losses()[0])
	}
	if d.Losses()[1].Path != "vendor_added" || d.Losses()[1].Reason != ir.LossUnmappedField {
		t.Fatalf("root extra = %+v", d.Losses()[1])
	}
}

// A skipped unit absorbs only its own payload: two skipped parts do not hide
// each other's snapshot members, a later supported part is audited again, an
// event-level extension keeps its loss, and the terminal response snapshot
// does not repeat a skipped unit's members (spec/02 §4, spec/20 N-S-3).
func TestStreamSkippedUnitsAbsorbOnlyTheirOwnPayload(t *testing.T) {
	d := NewStreamDecoder()
	events := loadStreamVectorEvents(t, "skipped-unit-absorption-to-ir")
	for _, raw := range events {
		if _, err := d.FeedJSON(raw); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	got := make([][2]string, 0, len(d.Losses()))
	for _, loss := range d.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	want := [][2]string{
		{"output[0].content[0]", string(ir.LossUnsupportedSemantic)},
		{"vendor_event", string(ir.LossUnmappedField)},
		{"output[0].content[1]", string(ir.LossUnsupportedSemantic)},
		{"part.vendor_added", string(ir.LossUnmappedField)},
		{"part.vendor_done", string(ir.LossUnmappedField)},
		{"item.content[2].vendor_out", string(ir.LossUnmappedField)},
		{"response.output[0].content[2].vendor_term_out", string(ir.LossUnmappedField)},
	}
	if len(got) != len(want) {
		t.Fatalf("losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("loss[%d] = %v, want %v (all: %v)", i, got[i], want[i], got)
		}
	}

	// A skipped item keeps its snapshot absorbed but not an extension on the
	// event root.
	d2 := NewStreamDecoder()
	if _, err := d2.FeedJSON([]byte(events[0])); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_item":null}}`,
		`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_snap":null},"vendor_event":null}`,
	} {
		if _, err := d2.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	got = got[:0]
	for _, loss := range d2.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	want = [][2]string{
		{"output[0]", string(ir.LossUnsupportedSemantic)},
		{"vendor_event", string(ir.LossUnmappedField)},
	}
	if len(got) != len(want) {
		t.Fatalf("skipped item losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("skipped item loss[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	// The terminal snapshot is matched by item id and type, not array
	// position: omitting the skipped first item must not absorb the message
	// that shifts into its place.
	d3 := NewStreamDecoder()
	for _, raw := range []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}}`,
		`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}}`,
		`{"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"msg_1","content_index":0,"delta":"ok"}`,
		`{"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"msg_1","content_index":0,"text":"ok"}`,
		`{"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":"ok"}}`,
		`{"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}}`,
		`{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	} {
		if _, err := d3.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	want = [][2]string{
		{"output[0]", string(ir.LossUnsupportedSemantic)},
		{"response.output[0].content[0].vendor_term", string(ir.LossUnmappedField)},
	}
	got = got[:0]
	for _, loss := range d3.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	if len(got) != len(want) {
		t.Fatalf("shifted snapshot losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("shifted snapshot loss[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	// A snapshot part that no longer matches the dropped part's native type is
	// not inside the dropped unit.
	d4 := NewStreamDecoder()
	for _, raw := range []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a","vendor_a":null}}`,
		`{"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a"}}`,
		`{"type":"response.content_part.added","sequence_number":4,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","sequence_number":5,"output_index":0,"item_id":"msg_1","content_index":1,"delta":"ok"}`,
		`{"type":"response.output_text.done","sequence_number":6,"output_index":0,"item_id":"msg_1","content_index":1,"text":"ok"}`,
		`{"type":"response.content_part.done","sequence_number":7,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":"ok"}}`,
		`{"type":"response.output_item.done","sequence_number":8,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"replaced","vendor_snap":null},{"type":"output_text","text":"ok"}]}}`,
		`{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	} {
		if _, err := d4.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	want = [][2]string{
		{"output[0].content[0]", string(ir.LossUnsupportedSemantic)},
		{"item.content[0].vendor_snap", string(ir.LossUnmappedField)},
	}
	got = got[:0]
	for _, loss := range d4.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	if len(got) != len(want) {
		t.Fatalf("retyped snapshot losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("retyped snapshot loss[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	// An empty item id cannot identify a snapshot entry when another streamed
	// item has the same empty id and type: the message keeps its loss.
	d5 := NewStreamDecoder()
	for _, raw := range []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"in_progress","content":[]}}`,
		`{"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"completed","content":[]}}`,
		`{"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"","content_index":0,"delta":"ok"}`,
		`{"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"","content_index":0,"text":"ok"}`,
		`{"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":"ok"}}`,
		`{"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}}`,
		`{"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	} {
		if _, err := d5.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	want = [][2]string{
		{"output[0]", string(ir.LossUnsupportedSemantic)},
		{"response.output[0].content[0].vendor_term", string(ir.LossUnmappedField)},
	}
	got = got[:0]
	for _, loss := range d5.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	if len(got) != len(want) {
		t.Fatalf("empty-id snapshot losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("empty-id snapshot loss[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	// A skipped reasoning summary part keeps its summary[i] path and is
	// anchored at the event's part member; its done event closes it.
	d6 := NewStreamDecoder()
	for _, raw := range []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","id":"reason","summary":[]}}`,
		`{"type":"response.reasoning_summary_part.added","sequence_number":2,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"},"vendor_after_part":null}`,
		`{"type":"response.reasoning_summary_part.done","sequence_number":3,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"}}`,
		`{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"reasoning","id":"reason","status":"completed","summary":[{"type":"vendor_summary","text":"x","vendor_snap":null}]}}`,
		`{"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`,
	} {
		if _, err := d6.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("feed %s: %v", raw, err)
		}
	}
	want = [][2]string{
		{"output[0].summary[0]", string(ir.LossUnsupportedSemantic)},
		{"vendor_after_part", string(ir.LossUnmappedField)},
	}
	got = got[:0]
	for _, loss := range d6.Losses() {
		got = append(got, [2]string{loss.Path, string(loss.Reason)})
	}
	if len(got) != len(want) {
		t.Fatalf("summary part losses = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("summary part loss[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

// A non-object payload at a variant position is a structural error: filtering
// must keep its shape so typed decoding rejects it instead of producing an
// empty unit the lifecycle would accept (spec/20 N-S-3).
func TestStreamNonObjectLifecyclePayloadIsRejected(t *testing.T) {
	created := []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)
	d := NewStreamDecoder()
	if _, err := d.FeedJSON(created); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":[]}`)); err == nil {
		t.Fatal("array item accepted as an output item")
	}
	d2 := NewStreamDecoder()
	if _, err := d2.FeedJSON(created); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.FeedJSON([]byte(`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.FeedJSON([]byte(`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":[]}`)); err == nil {
		t.Fatal("array part accepted as a content part")
	}
}

// A derived total outside int64 is a structural error on both entrypoints
// (spec/11 s5).
func TestDerivedTotalOverflowIsStructuralError(t *testing.T) {
	max := int64(math.MaxInt64)
	resp := &ir.Response{Model: "m", StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokens: max, OutputTokens: 1}}
	if _, _, err := EncodeResponse(resp); err == nil {
		t.Fatal("non-stream encode accepted an overflowing total")
	}
	enc := NewStreamEncoder()
	dec := NewStreamDecoder()
	apply := func(event ir.Event) []*StreamEvent {
		chunks, _, err := enc.Apply(event)
		if err != nil {
			t.Fatalf("apply %T: %v", event, err)
		}
		for _, chunk := range chunks {
			if _, err := dec.Feed(chunk); err != nil {
				t.Fatalf("decode %s: %v", chunk.Type, err)
			}
		}
		return chunks
	}
	apply(ir.MessageStart{ID: "r", Model: "m"})
	apply(ir.ContentBlockStart{Index: 0, Block: ir.TextBlock{Text: "ok"}})
	// A terminal event submitted while a block is still open is a grammar
	// rejection; it must roll the loss ordinal back as well (spec/20 §2.2).
	if _, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokens: 1, OutputTokens: 1}}); err == nil {
		t.Fatal("stream encode accepted a terminal event with an open block")
	}
	apply(ir.ContentBlockStop{Index: 0})
	if _, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokens: max, OutputTokens: 1}}); err == nil {
		t.Fatal("stream encode accepted an overflowing total")
	}
	if _, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopOther, Usage: ir.Usage{InputTokens: 1, OutputTokens: 1}}); err == nil {
		t.Fatal("stream encode accepted an unsupported stop reason")
	}
	negative := int64(-1)
	if _, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{
		InputTokens: 1, OutputTokens: 1,
		InputTokensDetails: &ir.InputTokensDetails{CachedTokens: &negative},
	}}); err == nil {
		t.Fatal("stream encode accepted a negative detail count")
	}
	// A rejected event must not advance the loss ordinal: the next signature
	// loss still anchors at this event's ordinal (spec/20 §2.2).
	sigChunks, sigLosses, err := enc.Apply(ir.ContentBlockStart{Index: 1, Block: ir.TextBlock{Text: "more", Signature: "sig"}})
	if err != nil || len(sigLosses) != 1 || sigLosses[0].Path != "events[3].block" {
		t.Fatalf("signature loss after rejected terminal = %+v err=%v, want events[3].block", sigLosses, err)
	}
	for _, chunk := range sigChunks {
		if _, err := dec.Feed(chunk); err != nil {
			t.Fatalf("downstream decode %s: %v", chunk.Type, err)
		}
	}
	stopChunks, _, err := enc.Apply(ir.ContentBlockStop{Index: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range stopChunks {
		if _, err := dec.Feed(chunk); err != nil {
			t.Fatalf("downstream decode %s: %v", chunk.Type, err)
		}
	}
	// The rejected event leaves the active message item open, so a retry
	// closes it instead of dropping response.output_item.done (spec/20 s2.2).
	events, _, err := enc.Apply(ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{InputTokens: 1, OutputTokens: 1}})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(events) < 2 || events[0].Type != EventTypeResponseOutputItemDone || events[1].Type != EventTypeResponseCompleted {
		t.Fatalf("retry events = %+v, want output_item.done then response.completed", events)
	}
	for _, chunk := range events {
		if _, err := dec.Feed(chunk); err != nil {
			t.Fatalf("downstream decode %s: %v", chunk.Type, err)
		}
	}
	if _, err := dec.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

// A literal member name that spells a nested path is not at that position: it
// stays unmapped-field (spec/02 §4.1 rule 1).
func TestLiteralPathKeyIsNotAStandardMember(t *testing.T) {
	raw := []byte(`{"id":"r","object":"response","status":"completed","model":"m","service_tier":"default","usage.input_tokens_details.cache_write_tokens":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`)
	_, losses, err := DecodeResponseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]ir.LossReason{}
	for _, l := range losses {
		byPath[l.Path] = l.Reason
	}
	if byPath["service_tier"] != ir.LossUnmappedStandardField {
		t.Errorf("service_tier reason = %q", byPath["service_tier"])
	}
	if byPath["usage.input_tokens_details.cache_write_tokens"] != ir.LossUnmappedField {
		t.Errorf("literal key reason = %q, want unmapped-field (losses %+v)", byPath["usage.input_tokens_details.cache_write_tokens"], losses)
	}
}

// The earlier usage-detail spelling follows the same structural rules as the
// protocol spelling (spec/11 §4).
func TestUsageDetailLegacySpellingRules(t *testing.T) {
	body := func(usage string) []byte {
		return []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,` + usage + `}}`)
	}
	if _, _, err := DecodeResponseJSON(body(`"input_token_details":"bad"`)); err == nil {
		t.Error("legacy non-object accepted")
	}
	resp, losses, err := DecodeResponseJSON(body(`"input_token_details":null`))
	if err != nil || len(losses) != 0 || resp.Usage.InputTokensDetails != nil {
		t.Errorf("legacy null: err=%v losses=%+v details=%#v", err, losses, resp.Usage.InputTokensDetails)
	}
	if _, _, err := DecodeResponseJSON(body(`"input_tokens_details":{"cached_tokens":1},"input_token_details":{"cached_tokens":2}`)); err == nil {
		t.Error("two spellings accepted")
	}
	resp, _, err = DecodeResponseJSON(body(`"input_tokens_details":null,"input_token_details":{"cached_tokens":2}`))
	if err != nil || resp.Usage.InputTokensDetails == nil || *resp.Usage.InputTokensDetails.CachedTokens != 2 {
		t.Errorf("null protocol spelling should defer to the legacy value: err=%v details=%#v", err, resp.Usage.InputTokensDetails)
	}
}

// A detail count must be an integer under either spelling (spec/11 §4).
func TestUsageDetailCountsMustBeIntegers(t *testing.T) {
	for _, name := range []string{"input_tokens_details", "input_token_details"} {
		for _, bad := range []string{"null", "1.5", `"3"`, "true"} {
			body := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,"` + name + `":{"cached_tokens":` + bad + `}}}`)
			if _, _, err := DecodeResponseJSON(body); err == nil {
				t.Errorf("%s cached_tokens=%s accepted", name, bad)
			}
		}
	}
}

// A present detail object requires its count; a missing count is not a zero
// (spec/01 §4.2, spec/11 §4).
func TestUsageDetailMissingCountIsStructural(t *testing.T) {
	for _, name := range []string{"input_tokens_details", "input_token_details"} {
		body := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,"` + name + `":{}}}`)
		if _, _, err := DecodeResponseJSON(body); err == nil {
			t.Errorf("%s without cached_tokens accepted", name)
		}
	}
	for _, name := range []string{"output_tokens_details", "output_token_details"} {
		body := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,"` + name + `":{}}}`)
		if _, _, err := DecodeResponseJSON(body); err == nil {
			t.Errorf("%s without reasoning_tokens accepted", name)
		}
	}
}

func TestStreamUsageDetailValidationPrecedesCommit(t *testing.T) {
	created := `{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`
	completed := func(usage string) []byte {
		return []byte(`{"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":` + usage + `}}`)
	}
	// Raw JSON entrypoint: a missing or negative count is rejected.
	for _, usage := range []string{
		`{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{}}`,
		`{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":-1}}`,
	} {
		d := NewStreamDecoder()
		if _, err := d.FeedJSON([]byte(created)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.FeedJSON(completed(usage)); err == nil {
			t.Fatalf("accepted %s", usage)
		}
		if _, err := d.FeedJSON(completed(`{"input_tokens":10,"output_tokens":2,"total_tokens":12}`)); err != nil {
			t.Fatalf("retry after rejection: %v", err)
		}
		if _, err := d.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}
	}

	// Typed entrypoint: the same validation applies and precedes the commit.
	d := NewStreamDecoder()
	if _, err := d.Feed(&StreamEvent{Type: EventTypeResponseCreated, Response: &Response{ID: "r", Object: "response", Status: "in_progress", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	negative := &StreamEvent{Type: EventTypeResponseCompleted, Response: &Response{
		ID: "r", Object: "response", Status: "completed", Model: "m",
		Usage: &UsageWire{InputTokenDetails: &InputTokenDetailsWire{CachedTokens: -1}},
	}}
	if _, err := d.Feed(negative); err == nil {
		t.Fatal("typed negative count accepted")
	}
	if _, err := d.Feed(&StreamEvent{Type: EventTypeResponseCompleted, Response: &Response{ID: "r", Object: "response", Status: "completed", Model: "m"}}); err != nil {
		t.Fatalf("typed retry: %v", err)
	}
}

func TestUsageTotalsMustBeNonNegative(t *testing.T) {
	for _, totals := range []string{
		`"input_tokens":-1,"output_tokens":0,"total_tokens":-1`,
		`"input_tokens":0,"output_tokens":-1,"total_tokens":-1`,
		`"input_tokens":null,"output_tokens":0`,
		`"input_tokens":0,"output_tokens":null`,
	} {
		body := []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{` + totals + `}}`)
		if _, _, err := DecodeResponseJSON(body); err == nil {
			t.Fatalf("usage %s accepted", totals)
		}
	}
	// A non-object usage member is a structural error on the raw entrypoint.
	if _, _, err := DecodeResponseJSON([]byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":[]}`)); err == nil {
		t.Fatal("non-object usage accepted")
	}

	// The stream entrypoint validates totals before committing the terminal
	// state, so the event can be retried.
	d := NewStreamDecoder()
	if _, err := d.FeedJSON([]byte(`{"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":-1,"output_tokens":0,"total_tokens":-1}}}`)); err == nil {
		t.Fatal("stream negative total accepted")
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":null,"output_tokens":0}}}`)); err == nil {
		t.Fatal("stream null total accepted")
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := d.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

// A JSON null encrypted_content on a reasoning item is absent; any other
// non-string is a structural error on a reasoning item and an unmapped-field
// loss on a non-reasoning item (spec/11 N-R-13).
func TestReasoningCiphertextTypeRules(t *testing.T) {
	resp := func(cipher string) []byte {
		return []byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","summary":[],"encrypted_content":` + cipher + `},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Answer."}]}]}`)
	}
	if _, losses, err := DecodeResponseJSON(resp("null")); err != nil {
		t.Fatalf("null: %v", err)
	} else if len(losses) != 1 || losses[0].Path != "output[0]" || losses[0].Reason != ir.LossUnsupportedSemantic {
		t.Fatalf("null losses = %+v, want empty-summary loss", losses)
	}
	if _, _, err := DecodeResponseJSON(resp("5")); err == nil {
		t.Fatal("reasoning number accepted")
	}
	if _, losses, err := DecodeResponseJSON([]byte(`{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a"}],"encrypted_content":5}]}`)); err != nil {
		t.Fatal(err)
	} else if len(losses) != 1 || losses[0].Path != "output[0].encrypted_content" || losses[0].Reason != ir.LossUnmappedField {
		t.Fatalf("message cipher losses = %+v, want unmapped-field", losses)
	}
	// The request entrypoint rejects a non-string reasoning ciphertext too.
	req := []byte(`{"model":"m","input":[{"type":"message","role":"user","content":"go"},{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"t"}],"encrypted_content":5}]}`)
	if _, _, err := DecodeRequestJSON(req); err == nil {
		t.Fatal("request reasoning number accepted")
	}
	// The stream snapshot entrypoint rejects it as well.
	d := NewStreamDecoder()
	for _, raw := range []string{
		`{"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}}`,
	} {
		if _, err := d.FeedJSON([]byte(raw)); err != nil {
			t.Fatalf("stream feed: %v", err)
		}
	}
	if _, err := d.FeedJSON([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[],"encrypted_content":5}}`)); err == nil {
		t.Fatal("stream reasoning number accepted")
	}
}
