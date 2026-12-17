package codex_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/openai/codex"
)

func TestCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/codex-metadata.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Source, Raw string
		Options           codex.Options
		Expected          any
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("corpus: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			inspect := codex.InspectRequest
			if tc.Source == "turn" {
				inspect = codex.InspectTurn
			}
			result := inspect([]byte(tc.Raw), tc.Options)
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var actual any
			if err = json.Unmarshal(encoded, &actual); err != nil || !reflect.DeepEqual(actual, tc.Expected) {
				t.Fatalf("got %s, want %v", encoded, tc.Expected)
			}
		})
	}
}

func TestInvalidUTF8(t *testing.T) {
	report := codex.InspectTurn([]byte("{\"ui_locale\":\"\xff\"}"), codex.Options{IncludeUILocale: true})
	if report.Code != "invalid_json" || report.UILocale != nil {
		t.Fatal(report)
	}
}

// 默认预算下，大字节的输入可接受；max_fields 默认 1,024，可调高到硬上限，
// 超过默认值的元数据不应被 1,024 硬截断（spec/23）。
func TestDefaultBudgetsAcceptLargeRealisticInput(t *testing.T) {
	build := func(n int) []byte {
		keys := bytes.Buffer{}
		keys.WriteByte('{')
		for i := 0; i < n; i++ {
			if i > 0 {
				keys.WriteByte(',')
			}
			fmt.Fprintf(&keys, `"k%d":0`, i)
		}
		keys.WriteByte('}')
		return keys.Bytes()
	}
	atDefault := build(1024)
	if report := codex.InspectTurn(atDefault, codex.Options{}); report.Code != "" || len(report.Fields) != 1024 {
		t.Fatalf("keys at default field limit: code=%q fields=%d", report.Code, len(report.Fields))
	}
	overDefault := build(1025)
	if report := codex.InspectTurn(overDefault, codex.Options{}); report.Code != "field_limit" || report.Status != "limit_exceeded" {
		t.Fatalf("keys beyond default field limit: %+v", report)
	}
	if report := codex.InspectTurn(overDefault, codex.Options{MaxFields: 1025}); report.Code != "" || len(report.Fields) != 1025 {
		t.Fatalf("keys with raised field limit: code=%q fields=%d", report.Code, len(report.Fields))
	}
	large := build(20000)
	if report := codex.InspectTurn(large, codex.Options{MaxFields: 20000}); report.Code != "" || len(report.Fields) != 20000 {
		t.Fatalf("20000 keys with raised field limit: code=%q fields=%d", report.Code, len(report.Fields))
	}
	if report := codex.InspectTurn(large, codex.Options{MaxFields: 2000000}); report.Code != "" || len(report.Fields) != 20000 {
		t.Fatalf("hard cap clamp: code=%q fields=%d", report.Code, len(report.Fields))
	}
	turn := []byte(`{"x":"` + strings.Repeat("a", 70000) + `"}`)
	if report := codex.InspectTurn(turn, codex.Options{}); report.Code != "" {
		t.Fatalf("turn bytes: %+v", report)
	}
	request := []byte(`{"client_metadata":{"x":"` + strings.Repeat("a", 8500000) + `"}}`)
	if report := codex.InspectRequest(request, codex.Options{}); report.Code != "" {
		t.Fatalf("request bytes: %+v", report)
	}
}
