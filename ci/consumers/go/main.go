package main

import (
	"fmt"
	"os"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/google/interactions"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/codex"
)

func stringPtr(value string) *string { return &value }

func main() {
	req := &chatcompletions.Request{
		Model: "gpt-4o-mini",
		Messages: []chatcompletions.Message{
			{Role: chatcompletions.RoleUser, Content: "hello"},
		},
	}
	decoded, _, err := chatcompletions.DecodeRequest(req)
	if err != nil || len(decoded.Messages) != 1 {
		fmt.Fprintf(os.Stderr, "request conversion failed: %v\n", err)
		os.Exit(1)
	}

	geminiWire, geminiLosses, err := gemini.EncodeRequestJSON(decoded)
	if err != nil || len(geminiLosses) != 0 {
		fmt.Fprintf(os.Stderr, "Gemini request conversion failed: %v, losses: %v\n", err, geminiLosses)
		os.Exit(1)
	}
	geminiDecoded, geminiLosses, err := gemini.DecodeRequestJSON(geminiWire, gemini.WithRequestModel(decoded.Model))
	if err != nil || len(geminiLosses) != 0 || len(geminiDecoded.Messages) != 1 {
		fmt.Fprintf(os.Stderr, "Gemini request round trip failed: %v, losses: %v\n", err, geminiLosses)
		os.Exit(1)
	}

	decoder := chatcompletions.NewStreamDecoder()
	var events []ir.Event
	feed := func(chunk *chatcompletions.Chunk) {
		more, err := decoder.Feed(chunk)
		if err != nil {
			fmt.Fprintf(os.Stderr, "stream conversion failed: %v\n", err)
			os.Exit(1)
		}
		events = append(events, more...)
	}

	feed(&chatcompletions.Chunk{
		ID:    "stream-1",
		Model: "gpt-4o-mini",
		Choices: []chatcompletions.ChoiceDelta{{
			Index: 0,
			Delta: chatcompletions.DeltaPayload{Role: chatcompletions.RoleAssistant},
		}},
	})
	firstID := "call-1"
	firstType := chatcompletions.ToolTypeFunction
	firstName := "lookup"
	firstArguments := "{\"q\""
	feed(&chatcompletions.Chunk{
		ID:    "stream-1",
		Model: "gpt-4o-mini",
		Choices: []chatcompletions.ChoiceDelta{{
			Index: 0,
			Delta: chatcompletions.DeltaPayload{ToolCalls: []chatcompletions.ToolCallDelta{{
				Index: 0,
				ID:    &firstID,
				Type:  &firstType,
				Function: &chatcompletions.FunctionDelta{
					Name:      &firstName,
					Arguments: &firstArguments,
				},
			}}},
		}},
	})
	secondArguments := ":1}"
	feed(&chatcompletions.Chunk{
		ID:    "stream-1",
		Model: "gpt-4o-mini",
		Choices: []chatcompletions.ChoiceDelta{{
			Index: 0,
			Delta: chatcompletions.DeltaPayload{ToolCalls: []chatcompletions.ToolCallDelta{{
				Index:    0,
				Function: &chatcompletions.FunctionDelta{Arguments: &secondArguments},
			}}},
		}},
	})
	finish := chatcompletions.FinishReasonToolCalls
	feed(&chatcompletions.Chunk{
		ID:    "stream-1",
		Model: "gpt-4o-mini",
		Choices: []chatcompletions.ChoiceDelta{{
			Index:        0,
			Delta:        chatcompletions.DeltaPayload{},
			FinishReason: &finish,
		}},
	})
	terminal, err := decoder.Flush()
	if err != nil {
		fmt.Fprintf(os.Stderr, "stream flush failed: %v\n", err)
		os.Exit(1)
	}
	events = append(events, terminal...)
	if len(events) == 0 {
		fmt.Fprintln(os.Stderr, "stream conversion returned no events")
		os.Exit(1)
	}

	nativeReq := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role:    ir.RoleUser,
			Content: []ir.Block{ir.TextBlock{Text: "hi"}},
		}},
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceAnthropic,
			Kind:   ir.NativeKindThinkingMode,
			Value:  `"adaptive"`,
		}},
	}
	if err := ir.ValidateNativeRequest(nativeReq); err != nil {
		fmt.Fprintf(os.Stderr, "validate native request failed: %v\n", err)
		os.Exit(1)
	}

	interactionsWire, interactionsLosses, err := interactions.EncodeRequestJSON(decoded)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Interactions request conversion failed: %v, losses: %v\n", err, interactionsLosses)
		os.Exit(1)
	}
	interactionsDecoded, interactionsLosses, err := interactions.DecodeRequestJSON(interactionsWire)
	if err != nil || len(interactionsDecoded.Messages) != 1 {
		fmt.Fprintf(os.Stderr, "Interactions request round trip failed: %v, losses: %v\n", err, interactionsLosses)
		os.Exit(1)
	}

	inspection := codex.InspectTurn([]byte(`{"request_kind":"turn","ui_locale":"fr"}`), codex.Options{IncludeUILocale: true})
	if inspection.Status != "parsed" || inspection.UILocale == nil || *inspection.UILocale != "fr" {
		fmt.Fprintf(os.Stderr, "codex inspection failed: %+v\n", inspection)
		os.Exit(1)
	}

	catalog := codex.Catalog()
	classification, kind, listed := codex.ClassifyTurnKey("workspaces")
	flatClassification, flatListed := codex.ClassifyFlatKey(codex.Carrier)
	if classification != "declared" || kind != "object" || !listed || len(catalog.DeclaredTurn) == 0 ||
		flatClassification != "declared" || !flatListed || codex.Carrier != "x-codex-turn-metadata" {
		fmt.Fprintf(os.Stderr, "codex catalog failed: %q, %q, %v, %q, %v\n", classification, kind, listed, flatClassification, flatListed)
		os.Exit(1)
	}

	fmt.Println("go consumer: OK")
}
