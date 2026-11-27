package ir

import (
	"strings"
	"testing"
)

const (
	googleDefinition  = `{"googleSearch":{}}`
	advisorDefinition = `{"type":"advisor_20260301","name":"advisor"}`
)

func googleTool(name, definition string) Tool {
	return Tool{Type: ToolTypeNative, Name: name, Source: "google", Definition: definition}
}

func TestGoogleNativeToolIdentity(t *testing.T) {
	cases := []struct {
		name       string
		tool       Tool
		wantError  string
		wantStored string
	}{
		{"G1", googleTool("googleSearch", googleDefinition), "", googleDefinition},
		{"G2", googleTool("googleSearch", `{"googleSearch" : {"timeRangeFilter":"PAST_HOUR"}}`), "", `{"googleSearch" : {"timeRangeFilter":"PAST_HOUR"}}`},
		{"G3", googleTool("googleSearch", `{"googleSearch":null}`), "", `{"googleSearch":null}`},
		{"G4", googleTool("googleSearch", `{}`), "exactly one member key", ""},
		{"G5", googleTool("googleSearch", `{"googleSearch":{},"codeExecution":{}}`), "exactly one member key", ""},
		{"G6", googleTool("function", `{"function":{}}`), "exactly one member key", ""},
		{"G7", googleTool("custom", `{"custom":{}}`), "exactly one member key", ""},
		{"G8", googleTool("namespace", `{"namespace":{}}`), "exactly one member key", ""},
		{"G9", googleTool("toolbox", `{"toolbox":{}}`), "exactly one member key", ""},
		{"G10", googleTool("googleSearch", `{"type":"googleSearch"}`), "exactly one member key", ""},
		{"G11", googleTool("search", googleDefinition), "key must match the tool name", ""},
		{"A1", Tool{Type: ToolTypeNative, Name: "advisor", Source: "anthropic", Definition: advisorDefinition}, "", advisorDefinition},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNativeTool(tc.tool)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("ValidateNativeTool() error = %v, want nil", err)
				}
				req := Request{Model: "m", Tools: []Tool{tc.tool}}
				if err := ValidateNativeTools(&req); err != nil {
					t.Fatalf("ValidateNativeTools() error = %v, want nil", err)
				}
				if got := req.Tools[0].Definition; got != tc.wantStored {
					t.Fatalf("stored definition = %q, want %q", got, tc.wantStored)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateNativeTool() error = nil, want %q", tc.wantError)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("ValidateNativeTool() error = %q, want substring %q", err, tc.wantError)
			}
		})
	}
}
