package vectest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	chat "github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
)

func signatureFixture(t *testing.T, name string, dst any) {
	t.Helper()
	root := FindRepoRoot(".")
	if root == "" {
		t.Skip("repo root not found (dependency mode)")
	}
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "signature-origin", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatal(err)
	}
}

func TestSignatureOriginRequests(t *testing.T) {
	var cases map[string]struct {
		Origin *ir.SignatureOrigin `json:"origin"`
		Output json.RawMessage     `json:"expected_output"`
		Losses []ir.Loss           `json:"expected_losses"`
	}
	signatureFixture(t, "request-cases.json", &cases)
	if len(cases) != 6 {
		t.Fatal("incomplete signature origin corpus")
	}
	for _, face := range []string{"gemini", "chatcompletions", "anthropic", "interactions"} {
		vectors, err := LoadVectors(FindRepoRoot("."), face, "nonstream")
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vectors {
			if !slices.Contains(v.Tags, "signature-origin") {
				continue
			}
			c, ok := cases[v.Name]
			if !ok || (face != "gemini" && c.Origin == nil) {
				t.Fatalf("missing checked counterpart or origin for %s", v.Name)
			}
			delete(cases, v.Name)
			t.Run(v.Name, func(t *testing.T) {
				req, err := ir.UnmarshalRequest(v.Input)
				if err != nil {
					t.Fatal(err)
				}
				var raw []byte
				var losses []ir.Loss
				switch face {
				case "gemini":
					opt := gemini.WithSignatureBindings()
					if c.Origin != nil {
						opt = gemini.WithExpectedSignatureOrigin(*c.Origin)
					}
					raw, losses, err = gemini.EncodeRequestJSON(req, opt)
				case "chatcompletions":
					if !slices.Contains(v.Tags, "gemini-compat-encode") {
						t.Fatal("missing compatibility option")
					}
					var wire *chat.Request
					wire, losses, err = chat.EncodeRequest(req, chat.WithGeminiCompatOutput(), chat.WithExpectedSignatureOrigin(*c.Origin))
					if err == nil {
						raw, err = json.Marshal(wire)
					}
				case "anthropic":
					raw, losses, err = messages.EncodeRequestJSON(req, messages.WithExpectedSignatureOrigin(*c.Origin))
				case "interactions":
					raw, losses, err = interactions.EncodeRequestJSON(req, interactions.WithExpectedSignatureOrigin(*c.Origin))
				}
				if err != nil {
					t.Fatal(err)
				}
				if CompareJSON(c.Output, raw) != nil {
					t.Error("checked request differs from golden output")
				}
				if !slices.Equal(losses, c.Losses) {
					t.Error("ordered losses differ from golden losses")
				}
			})
		}
	}
	if len(cases) != 0 {
		t.Error("unexecuted checked request case")
	}
}

func TestGeminiChatGeminiSignedToolLoop(t *testing.T) {
	var f struct {
		Response  json.RawMessage `json:"gemini_response"`
		Fragments []string        `json:"fragments"`
		User      json.RawMessage `json:"user_block"`
		Result    json.RawMessage `json:"tool_result"`
		Expected  json.RawMessage `json:"expected_gemini_request"`
	}
	signatureFixture(t, "gemini-chat-tool-loop.json", &f)
	resp, saved, losses, err := gemini.DecodeResponseJSONWithSignatureBindings(f.Response)
	if err != nil || len(losses) != 0 || len(saved) != 1 || saved[0].Origin != ir.SignatureOriginGenerateContent {
		t.Fatal("native signature was not bound", err)
	}
	legacy, _, err := gemini.DecodeResponseJSON(f.Response)
	if err != nil {
		t.Fatal(err)
	}
	wantIR, err := ir.MarshalResponse(legacy)
	if err != nil {
		t.Fatal(err)
	}
	gotIR, err := ir.MarshalResponse(resp)
	if err != nil || !bytes.Equal(gotIR, wantIR) {
		t.Fatal("signature bindings changed canonical IR JSON", err)
	}
	user, err := ir.UnmarshalBlock(f.User)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ir.UnmarshalBlock(f.Result)
	if err != nil {
		t.Fatal(err)
	}
	tool := resp.Content[0].(ir.ToolUseBlock)
	var args string
	if json.Unmarshal(tool.Input, &args) != nil || args != strings.Join(f.Fragments, "") || tool.Signature != " SIG_TOOL+/= " || !saved[0].Matches(ir.ResponseSignatureRef(0), tool) {
		t.Fatal("native tool call changed")
	}
	events := []ir.Event{ir.MessageStart{ID: resp.ID, Model: resp.Model}, ir.ContentBlockStart{Index: 0, Block: tool}}
	for _, part := range f.Fragments {
		token, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, ir.ContentBlockDelta{Index: 0, Delta: ir.InputJSONDelta{PartialJSON: token}})
	}
	events = append(events, ir.ContentBlockStop{Index: 0}, ir.MessageDelta{StopReason: resp.StopReason, Usage: resp.Usage}, ir.MessageDone{})
	enc := chat.NewStreamEncoder(chat.WithGeminiCompatOutput())
	var chunks [][]byte
	for _, ev := range events {
		batch, ls, err := enc.Apply(ev)
		if err != nil || len(ls) != 0 {
			t.Fatal("compatibility stream encode failed", err)
		}
		for _, chunk := range batch {
			raw, err := json.Marshal(chunk)
			if err != nil {
				t.Fatal(err)
			}
			chunks = append(chunks, raw)
		}
	}
	if bytes.Count(bytes.Join(chunks, nil), []byte(`"thought_signature"`)) != 1 {
		t.Fatal("expected one Chat signature")
	}
	for _, mode := range []string{"declared", "saved", "unverified", "foreign", "stale", "changed-token", "changed-id", "wrong-result", "duplicate-call"} {
		t.Run(mode, func(t *testing.T) {
			opts := []chat.Option{chat.WithSignatureBindings()}
			if mode == "declared" {
				opts = append(opts, chat.WithExpectedSignatureOrigin(ir.SignatureOriginGenerateContent))
			}
			if mode == "foreign" {
				opts = append(opts, chat.WithExpectedSignatureOrigin(ir.SignatureOriginInteractions))
			}
			d := chat.NewStreamDecoder(opts...)
			for _, raw := range chunks {
				if _, err := d.FeedJSON(raw); err != nil {
					t.Fatal(err)
				}
				if len(d.SignatureBindings()) != 0 {
					t.Fatal("published before tool block stop")
				}
			}
			batch, err := d.Flush()
			if err != nil || len(d.Losses()) != 0 {
				t.Fatal("compatibility stream decode failed", err)
			}
			var call ir.ToolUseBlock
			var parts []string
			for _, event := range batch {
				switch e := event.(type) {
				case ir.ContentBlockStart:
					call = e.Block.(ir.ToolUseBlock)
				case ir.ContentBlockDelta:
					var part string
					if err := json.Unmarshal(e.Delta.(ir.InputJSONDelta).PartialJSON, &part); err != nil {
						t.Fatal(err)
					}
					parts = append(parts, part)
				}
			}
			if !slices.Equal(parts, f.Fragments) || call.Signature != tool.Signature || !saved[0].Matches(ir.ResponseSignatureRef(0), call) {
				t.Fatal("tool call changed in transit")
			}
			bindings := d.SignatureBindings()
			if mode == "declared" || mode == "foreign" {
				if len(bindings) != 1 || !bindings[0].Matches(ir.ResponseSignatureRef(0), call) {
					t.Fatal("missing declared binding")
				}
			} else {
				if len(bindings) != 0 {
					t.Fatal("inferred undeclared Chat origin")
				}
				if mode != "unverified" {
					bindings = slices.Clone(saved)
				}
			}
			if len(bindings) > 0 {
				bindings[0] = bindings[0].At(ir.RequestSignatureRef(1, 0))
			}
			answer := result.(ir.ToolResultBlock)
			switch mode {
			case "stale":
				call.Input = json.RawMessage(`"{}"`)
			case "changed-token":
				call.Signature += "!"
			case "changed-id":
				call.ID, answer.ToolUseID = "other", "other"
			case "wrong-result":
				answer.ToolUseID = "other"
			}
			req := &ir.Request{Model: resp.Model, Messages: []ir.Message{
				{Role: ir.RoleUser, Content: []ir.Block{user}},
				{Role: ir.RoleAssistant, Content: []ir.Block{call}},
				{Role: ir.RoleUser, Content: []ir.Block{answer}},
			}}
			if mode == "duplicate-call" {
				req.Messages[1].Content = append(req.Messages[1].Content, call)
				req.Messages[2].Content = append(req.Messages[2].Content, answer)
			}
			raw, ls, err := gemini.EncodeRequestJSON(req, gemini.WithSignatureBindings(bindings...))
			if mode == "wrong-result" || mode == "duplicate-call" {
				if err == nil || raw != nil {
					t.Fatal("invalid tool pairing emitted a request")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "saved" || mode == "declared" {
				if len(ls) != 0 || CompareJSON(f.Expected, raw) != nil || !bytes.Contains(raw, []byte(args)) {
					t.Fatal("signed tool replay differs from fixture")
				}
			} else if len(ls) != 1 || ls[0].Path != "messages[1].content[0].signature" || ls[0].Reason != ir.LossUnmappedField || bytes.Contains(raw, []byte("thoughtSignature")) || !bytes.Contains(raw, []byte("functionResponse")) {
				t.Fatal("invalid credential was sent or loss was not reported")
			}
		})
	}
}
