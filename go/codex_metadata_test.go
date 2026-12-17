package oxa_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/codex"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

func TestCodexInspectionIsIndependentOfConversion(t *testing.T) {
	const args = `{ "n" : 1.00, "city":"\u0041BC" }`
	const request = `{"model":"m","input":[
		{"role":"user","content":"Weather?"},
		{"type":"function_call","call_id":"c","name":"weather","arguments":"{ \"n\" : 1.00, \"city\":\"\\u0041BC\" }"},
		{"type":"function_call_output","call_id":"c","output":"ok"}],
		"metadata":{"visible":"yes"},
		"client_metadata":{"session_id":"PRIVATE","x-codex-turn-metadata":"{\"ui_locale\":\"PRIVATE\",\"ui_locale\":\"PRIVATE\"}"}}`
	raw := []byte(request)
	report := codex.InspectRequest(raw, codex.Options{IncludeUILocale: true})
	if report.Code != "duplicate_key" || string(raw) != request {
		t.Fatal("检查器应报告嵌套重复键，不得改写原文")
	}
	req, losses, err := responses.DecodeRequestJSON(raw)
	if err != nil || len(losses) != 1 || losses[0].Path != "client_metadata" || req.Metadata["visible"] != "yes" {
		t.Fatalf("标准转换发生变化：%v %v", losses, err)
	}
	same, _, err := responses.EncodeRequest(req)
	if err != nil || len(same.Input.Items) != 3 || same.Input.Items[1].Arguments != args {
		t.Fatalf("同面工具参数变化：%v", err)
	}
	cross, _, err := chatcompletions.EncodeRequest(req)
	if err != nil || len(cross.Messages) != 3 || len(cross.Messages[1].ToolCalls) != 1 || cross.Messages[1].ToolCalls[0].Function.Arguments != args {
		t.Fatalf("跨面工具参数变化：%v", err)
	}
	for _, v := range []any{report, req, losses, same, cross} {
		encoded, err := json.Marshal(v)
		if err != nil || bytes.Contains(encoded, []byte("PRIVATE")) {
			t.Fatalf("%T 泄露客户端原值或编码失败：%v", v, err)
		}
	}
}

// 通用向量比较器按无序集合核对 Loss；这里直接锁定 client_metadata 向量的源顺序
// （spec/02 §3：原始 JSON 的报损按遭遇顺序产生）。
func TestCodexVectorsKeepLossOrder(t *testing.T) {
	for _, name := range []string{"desktop", "turn", "unknown"} {
		raw, err := os.ReadFile("../vectors/responses/nonstream/codex-" + name + "-request-to-ir.json")
		if err != nil {
			t.Fatal(err)
		}
		var vector struct {
			Input          json.RawMessage `json:"input"`
			ExpectedLosses []struct {
				Path string `json:"path"`
			} `json:"expected_losses"`
		}
		if err := json.Unmarshal(raw, &vector); err != nil || len(vector.Input) == 0 || len(vector.ExpectedLosses) != 2 {
			t.Fatalf("%s: 读取向量：%v", name, err)
		}
		var want []string
		for _, loss := range vector.ExpectedLosses {
			want = append(want, loss.Path)
		}
		_, losses, err := responses.DecodeRequestJSON(vector.Input)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []string
		for _, loss := range losses {
			got = append(got, loss.Path)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: 报损顺序 %v，期望 %v", name, got, want)
		}
	}
}
