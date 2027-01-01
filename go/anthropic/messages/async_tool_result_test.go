package messages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
	"github.com/elkpi/oxa-protocol/go/v4/systemone/jev"
)

// runningRequest builds an Anthropic wire request whose call toolu_1 is
// answered with a running result and (optionally) closed by a later final.
func runningRequest(withFinal bool) []byte {
	s := `{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Started job 12.","status":"running"}]},
	 {"role":"assistant","content":[{"type":"text","text":"waiting"}]}`
	if withFinal {
		s += `,
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Job 12 done."}]}`
	}
	s += `]}`
	return []byte(s)
}

func TestAsyncStatusConflictIsStructural(t *testing.T) {
	// The API rejects status beside is_error whatever the boolean value.
	for _, isErr := range []string{`"is_error":true`, `"is_error":false`} {
		raw := []byte(`{"model":"m","max_tokens":10,"messages":[
		 {"role":"user","content":"start"},
		 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
		 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"running",` + isErr + `}]}
		]}`)
		if _, _, err := DecodeRequestJSON(raw); err == nil {
			t.Fatalf("status beside %s must be a structural error", isErr)
		}
	}
}

func TestAsyncLateResultWithoutRunningIsOrphan(t *testing.T) {
	if _, _, err := DecodeRequestJSON(runningRequest(true)); err != nil {
		t.Fatalf("a running result plus a later final must decode (INV-3a): %v", err)
	}
	// A second final result after the call closed must reject.
	closedTwice := `{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"first","status":"running"}]},
	 {"role":"assistant","content":[{"type":"text","text":"waiting"}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"second"}]},
	 {"role":"assistant","content":[{"type":"text","text":"done"}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"third"}]}
	]}`
	if _, _, err := DecodeRequestJSON([]byte(closedTwice)); err == nil {
		t.Fatal("a result for a call that already closed must be a structural error")
	}
}

func TestAsyncFailedDerivesIsError(t *testing.T) {
	raw := []byte(`{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Job 12 failed.","status":"failed"}]}
	]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("unexpected losses: %v", losses)
	}
	b := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if !b.IsError || b.Status != ir.ToolResultStatusFailed {
		t.Fatalf("failed must derive IsError; got %+v", b)
	}
	w, _, err := EncodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(w.Messages[2].Content.([]BlockWire)[0])
	if !strings.Contains(string(out), `"status":"failed"`) || strings.Contains(string(out), `"is_error"`) {
		t.Fatalf("failed must render status verbatim without is_error: %s", out)
	}
}

func TestAsyncRunningRefusedOnOtherFaces(t *testing.T) {
	req, _, err := DecodeRequestJSON(runningRequest(false))
	if err != nil {
		t.Fatal(err)
	}
	for name, encode := range map[string]func(*ir.Request) error{
		"chatcompletions": func(r *ir.Request) error { _, _, err := chatcompletions.EncodeRequest(r); return err },
		"responses":       func(r *ir.Request) error { _, _, err := responses.EncodeRequest(r); return err },
		"gemini":          func(r *ir.Request) error { _, _, err := gemini.EncodeRequest(r); return err },
		"interactions":    func(r *ir.Request) error { _, _, err := interactions.EncodeRequestJSON(r); return err },
		"jev":             func(r *ir.Request) error { _, _, err := jev.EncodeRequest(r); return err },
	} {
		if err := encode(req); err == nil {
			t.Fatalf("%s: encoding a request with a running result must be a structural error", name)
		}
	}
}

func TestAsyncUnknownStatusIsLoss(t *testing.T) {
	raw := []byte(`{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"queued"}]}
	]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Reason != ir.LossUnmappedValue || losses[0].Field != "status" {
		t.Fatalf("unknown status must report one unmapped-value loss: %v", losses)
	}
	b := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if b.Status != "" || b.IsError {
		t.Fatalf("unknown status decodes as a final result with no IR status; got %+v", b)
	}
}

func TestAsyncNullStatusReadsAsAbsent(t *testing.T) {
	raw := []byte(`{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":null}]}
	]}`)
	req, losses, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(losses) != 0 {
		t.Fatalf("null status must be absent, got losses %v", losses)
	}
	b := req.Messages[2].Content[0].(ir.ToolResultBlock)
	if b.Status != "" {
		t.Fatalf("null status must not enter the IR; got %q", b.Status)
	}
}

func TestAsyncCompletedConvertsWithoutLoss(t *testing.T) {
	raw := []byte(`{"model":"m","max_tokens":10,"messages":[
	 {"role":"user","content":"start"},
	 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
	 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"done","status":"completed"}]}
	]}`)
	req, _, err := DecodeRequestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := chatcompletions.EncodeRequest(req); err != nil {
		t.Fatalf("completed must convert as the default: %v", err)
	}
}
