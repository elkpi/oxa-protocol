package chatcompletions

import (
	"strings"
	"testing"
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
