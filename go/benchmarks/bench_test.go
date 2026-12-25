package benchmarks

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/anthropic/messages"
	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

var (
	sinkChatIR              *ir.Request
	sinkChatWire            *chatcompletions.Request
	sinkResponsesWire       *responses.Request
	sinkAnthropicWire       *messages.Request
	sinkEvents              []ir.Event
	sinkChatChunks          []*chatcompletions.Chunk
	sinkResponsesWireEvents []*responses.StreamEvent
	sinkGeminiWire          []*gemini.Response
)

func workloadDir(b *testing.B) string {
	b.Helper()
	dir := os.Getenv("OXA_BENCH_WORKLOADS")
	if dir == "" {
		b.Fatal("OXA_BENCH_WORKLOADS is not set")
	}
	return dir
}

func readWorkload(b *testing.B, name string) []byte {
	b.Helper()
	data, err := os.ReadFile(filepath.Join(workloadDir(b), name))
	if err != nil {
		b.Fatalf("read workload %s: %v", name, err)
	}
	return data
}

func readWorkloadLines(b *testing.B, name string) [][]byte {
	b.Helper()
	data := readWorkload(b, name)
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func mustDecodeChat(b *testing.B, raw []byte) *ir.Request {
	b.Helper()
	req, losses, err := chatcompletions.DecodeRequestJSON(raw)
	if err != nil || len(losses) != 0 {
		b.Fatalf("chat decode: err=%v losses=%d", err, len(losses))
	}
	return req
}

func mustDecodeResponses(b *testing.B, raw []byte) *ir.Request {
	b.Helper()
	req, losses, err := responses.DecodeRequestJSON(raw)
	if err != nil || len(losses) != 0 {
		b.Fatalf("responses decode: err=%v losses=%d", err, len(losses))
	}
	return req
}

func mustDecodeAnthropic(b *testing.B, raw []byte) *ir.Request {
	b.Helper()
	req, losses, err := messages.DecodeRequestJSON(raw)
	if err != nil || len(losses) != 0 {
		b.Fatalf("anthropic decode: err=%v losses=%d", err, len(losses))
	}
	return req
}

func decodeChatStream(b *testing.B, lines [][]byte) []ir.Event {
	b.Helper()
	d := chatcompletions.NewStreamDecoder()
	var events []ir.Event
	for _, line := range lines {
		produced, err := d.FeedJSON(line)
		if err != nil {
			b.Fatalf("chat stream decode: %v", err)
		}
		events = append(events, produced...)
	}
	tail, err := d.Flush()
	if err != nil {
		b.Fatalf("chat stream flush: %v", err)
	}
	events = append(events, tail...)
	if len(d.Losses()) != 0 {
		b.Fatalf("chat stream losses: %d", len(d.Losses()))
	}
	return events
}

func decodeResponsesStream(b *testing.B, lines [][]byte) []ir.Event {
	b.Helper()
	d := responses.NewStreamDecoder()
	var events []ir.Event
	for _, line := range lines {
		produced, err := d.FeedJSON(line)
		if err != nil {
			b.Fatalf("responses stream decode: %v", err)
		}
		events = append(events, produced...)
	}
	tail, err := d.Flush()
	if err != nil {
		b.Fatalf("responses stream flush: %v", err)
	}
	events = append(events, tail...)
	if len(d.Losses()) != 0 {
		b.Fatalf("responses stream losses: %d", len(d.Losses()))
	}
	return events
}

func decodeGeminiStream(b *testing.B, lines [][]byte) []ir.Event {
	b.Helper()
	d := gemini.NewStreamDecoder()
	var events []ir.Event
	for _, line := range lines {
		produced, err := d.FeedJSON(line)
		if err != nil {
			b.Fatalf("gemini stream decode: %v", err)
		}
		events = append(events, produced...)
	}
	tail, err := d.Flush()
	if err != nil {
		b.Fatalf("gemini stream flush: %v", err)
	}
	events = append(events, tail...)
	if len(d.Losses()) != 0 {
		b.Fatalf("gemini stream losses: %d", len(d.Losses()))
	}
	return events
}

func encodeChatStream(b *testing.B, events []ir.Event) {
	b.Helper()
	e := chatcompletions.NewStreamEncoder()
	for _, ev := range events {
		chunks, losses, err := e.Apply(ev)
		if err != nil {
			b.Fatalf("chat stream encode: %v", err)
		}
		if len(losses) != 0 {
			b.Fatalf("chat stream encode losses: %d", len(losses))
		}
		sinkChatChunks = chunks
	}
}

func encodeResponsesStream(b *testing.B, events []ir.Event) {
	b.Helper()
	e := responses.NewStreamEncoder()
	for _, ev := range events {
		produced, losses, err := e.Apply(ev)
		if err != nil {
			b.Fatalf("responses stream encode: %v", err)
		}
		if len(losses) != 0 {
			b.Fatalf("responses stream encode losses: %d", len(losses))
		}
		sinkResponsesWireEvents = produced
	}
}

func encodeGeminiStream(b *testing.B, events []ir.Event) {
	b.Helper()
	e := gemini.NewStreamEncoder()
	for _, ev := range events {
		produced, losses, err := e.Apply(ev)
		if err != nil {
			b.Fatalf("gemini stream encode: %v", err)
		}
		if len(losses) != 0 {
			b.Fatalf("gemini stream encode losses: %d", len(losses))
		}
		sinkGeminiWire = produced
	}
}

func BenchmarkWorkloads(b *testing.B) {
	b.Run("chat_text/decode_request_json", func(b *testing.B) {
		raw := readWorkload(b, "chat_text.json")
		req := mustDecodeChat(b, raw)
		if len(req.Messages) != 512 {
			b.Fatalf("chat_text messages = %d, want 512", len(req.Messages))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, _, err := chatcompletions.DecodeRequestJSON(raw)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatIR = r
		}
	})
	b.Run("chat_text/encode_request", func(b *testing.B) {
		req := mustDecodeChat(b, readWorkload(b, "chat_text.json"))
		if len(req.Messages) != 512 {
			b.Fatalf("chat_text messages = %d, want 512", len(req.Messages))
		}
		out, losses, err := chatcompletions.EncodeRequest(req)
		if err != nil || len(losses) != 0 || out == nil || len(out.Messages) != 512 {
			b.Fatalf("chat_text encode setup: err=%v losses=%d", err, len(losses))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encoded, _, err := chatcompletions.EncodeRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatWire = encoded
		}
	})
	b.Run("chat_tools/decode_request_json", func(b *testing.B) {
		raw := readWorkload(b, "chat_tools.json")
		req := mustDecodeChat(b, raw)
		if len(req.Tools) != 128 {
			b.Fatalf("chat_tools tools = %d, want 128", len(req.Tools))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, _, err := chatcompletions.DecodeRequestJSON(raw)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatIR = r
		}
	})
	b.Run("chat_tools/encode_request", func(b *testing.B) {
		req := mustDecodeChat(b, readWorkload(b, "chat_tools.json"))
		if len(req.Tools) != 128 {
			b.Fatalf("chat_tools tools = %d, want 128", len(req.Tools))
		}
		out, losses, err := chatcompletions.EncodeRequest(req)
		if err != nil || len(losses) != 0 || out == nil || len(out.Tools) != 128 {
			b.Fatalf("chat_tools encode setup: err=%v losses=%d", err, len(losses))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encoded, _, err := chatcompletions.EncodeRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatWire = encoded
		}
	})
	b.Run("responses_containers/decode_request_json", func(b *testing.B) {
		raw := readWorkload(b, "responses_containers.json")
		req := mustDecodeResponses(b, raw)
		if len(req.Tools) != 64 {
			b.Fatalf("responses_containers tools = %d, want 64", len(req.Tools))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, _, err := responses.DecodeRequestJSON(raw)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatIR = r
		}
	})
	b.Run("responses_containers/encode_request", func(b *testing.B) {
		req := mustDecodeResponses(b, readWorkload(b, "responses_containers.json"))
		if len(req.Tools) != 64 {
			b.Fatalf("responses_containers tools = %d, want 64", len(req.Tools))
		}
		out, losses, err := responses.EncodeRequest(req)
		if err != nil || len(losses) != 0 || out == nil || len(out.Tools) != 1 {
			b.Fatalf("responses_containers encode setup: err=%v losses=%d", err, len(losses))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encoded, _, err := responses.EncodeRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			sinkResponsesWire = encoded
		}
	})
	b.Run("anthropic_nested_tool_result/decode_request_json", func(b *testing.B) {
		raw := readWorkload(b, "anthropic_nested_tool_result.json")
		req := mustDecodeAnthropic(b, raw)
		if len(req.Messages) != 12 {
			b.Fatalf("anthropic_nested messages = %d, want 12", len(req.Messages))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, _, err := messages.DecodeRequestJSON(raw)
			if err != nil {
				b.Fatal(err)
			}
			sinkChatIR = r
		}
	})
	b.Run("anthropic_nested_tool_result/encode_request", func(b *testing.B) {
		req := mustDecodeAnthropic(b, readWorkload(b, "anthropic_nested_tool_result.json"))
		if len(req.Messages) != 12 {
			b.Fatalf("anthropic_nested messages = %d, want 12", len(req.Messages))
		}
		out, losses, err := messages.EncodeRequest(req)
		if err != nil || len(losses) != 0 || out == nil || len(out.Messages) != 12 {
			b.Fatalf("anthropic_nested encode setup: err=%v losses=%d", err, len(losses))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encoded, _, err := messages.EncodeRequest(req)
			if err != nil {
				b.Fatal(err)
			}
			sinkAnthropicWire = encoded
		}
	})
	b.Run("anthropic_schema_no_ref/encode_request_strict_schema", func(b *testing.B) {
		req := mustDecodeAnthropic(b, readWorkload(b, "anthropic_schema_no_ref.json"))
		if len(req.Tools) != 1 {
			b.Fatalf("anthropic_schema tools = %d, want 1", len(req.Tools))
		}
		hostCheck := messages.WithHostSchemaValidation()
		out, losses, err := messages.EncodeRequestStrictSchema(req, hostCheck)
		if err != nil || len(losses) != 0 || out == nil {
			b.Fatalf("anthropic_schema strict setup: err=%v losses=%d", err, len(losses))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encoded, _, err := messages.EncodeRequestStrictSchema(req, hostCheck)
			if err != nil || encoded == nil {
				b.Fatalf("anthropic_schema strict: err=%v", err)
			}
			sinkAnthropicWire = encoded
		}
	})
	b.Run("chat_stream_text/stream_decode", func(b *testing.B) {
		lines := readWorkloadLines(b, "chat_stream_text.jsonl")
		events := decodeChatStream(b, lines)
		if len(events) != 2053 {
			b.Fatalf("chat_stream_text events = %d, want 2053", len(events))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sinkEvents = decodeChatStream(b, lines)
		}
	})
	b.Run("chat_stream_text/stream_encode", func(b *testing.B) {
		events := decodeChatStream(b, readWorkloadLines(b, "chat_stream_text.jsonl"))
		if len(events) != 2053 {
			b.Fatalf("chat_stream_text events = %d, want 2053", len(events))
		}
		encodeChatStream(b, events)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encodeChatStream(b, events)
		}
	})
	b.Run("chat_stream_tools/stream_decode", func(b *testing.B) {
		lines := readWorkloadLines(b, "chat_stream_tools.jsonl")
		events := decodeChatStream(b, lines)
		if len(events) != 483 {
			b.Fatalf("chat_stream_tools events = %d, want 483", len(events))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sinkEvents = decodeChatStream(b, lines)
		}
	})
	b.Run("chat_stream_tools/stream_encode", func(b *testing.B) {
		events := decodeChatStream(b, readWorkloadLines(b, "chat_stream_tools.jsonl"))
		if len(events) != 483 {
			b.Fatalf("chat_stream_tools events = %d, want 483", len(events))
		}
		encodeChatStream(b, events)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encodeChatStream(b, events)
		}
	})
	b.Run("responses_stream_text/stream_decode", func(b *testing.B) {
		lines := readWorkloadLines(b, "responses_stream_text.jsonl")
		events := decodeResponsesStream(b, lines)
		if len(events) != 1029 {
			b.Fatalf("responses_stream_text events = %d, want 1029", len(events))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sinkEvents = decodeResponsesStream(b, lines)
		}
	})
	b.Run("responses_stream_text/stream_encode", func(b *testing.B) {
		events := decodeResponsesStream(b, readWorkloadLines(b, "responses_stream_text.jsonl"))
		if len(events) != 1029 {
			b.Fatalf("responses_stream_text events = %d, want 1029", len(events))
		}
		encodeResponsesStream(b, events)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encodeResponsesStream(b, events)
		}
	})
	b.Run("gemini_stream_text/stream_decode", func(b *testing.B) {
		lines := readWorkloadLines(b, "gemini_stream_text.jsonl")
		events := decodeGeminiStream(b, lines)
		if len(events) != 1030 {
			b.Fatalf("gemini_stream_text events = %d, want 1030", len(events))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sinkEvents = decodeGeminiStream(b, lines)
		}
	})
	b.Run("gemini_stream_text/stream_encode", func(b *testing.B) {
		events := decodeGeminiStream(b, readWorkloadLines(b, "gemini_stream_text.jsonl"))
		if len(events) != 1030 {
			b.Fatalf("gemini_stream_text events = %d, want 1030", len(events))
		}
		encodeGeminiStream(b, events)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			encodeGeminiStream(b, events)
		}
	})
}
