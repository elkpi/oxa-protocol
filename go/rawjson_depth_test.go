package oxa_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

func TestRawRequestDepthBeforeUnknownFieldFiltering(t *testing.T) {
	// 根对象和 vendor 的嵌套容器共同计入 encoding/json 的深度上限。
	for _, tc := range []struct {
		face, prefix string
		decode       func([]byte) (int, error)
	}{
		{"chat", `{"model":"m","messages":[{"role":"user","content":"hi"}],`, func(raw []byte) (int, error) {
			_, losses, err := chatcompletions.DecodeRequestJSON(raw)
			return len(losses), err
		}},
		{"responses", `{"model":"m","input":"hi",`, func(raw []byte) (int, error) {
			_, losses, err := responses.DecodeRequestJSON(raw)
			return len(losses), err
		}},
		{"messages", `{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"hi"}],`, func(raw []byte) (int, error) {
			_, losses, err := messages.DecodeRequestJSON(raw)
			return len(losses), err
		}},
	} {
		t.Run(tc.face, func(t *testing.T) {
			for _, inner := range []string{"0", "{}", "[]"} {
				raw := []byte(tc.prefix + `"vendor":` + strings.Repeat("[", 9999) + inner + strings.Repeat("]", 9999) + "}")
				n, err := tc.decode(raw)
				if json.Valid(raw) {
					if err != nil || n != 1 {
						t.Errorf("valid depth: err=%v, losses=%d", err, n)
					}
				} else if err == nil || n != 0 {
					t.Errorf("over-depth %s must fail before audit: err=%v, losses=%d", inner, err, n)
				}
			}
		})
	}
}
