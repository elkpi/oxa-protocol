package gemini_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/google/gemini"
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/openai/responses"
)

type fixtureCitation struct {
	BlockIndex int    `json:"block_index"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	StartIndex int    `json:"start_index"`
	EndIndex   int    `json:"end_index"`
}

type fixtureLoss struct {
	Path   string `json:"path"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

type fixtureNonstream struct {
	Name                  string            `json:"name"`
	GeminiResponse        json.RawMessage   `json:"gemini_response"`
	ExpectedIR            json.RawMessage   `json:"expected_ir"`
	ExpectedCitations     []fixtureCitation `json:"expected_citations"`
	ExpectedLosses        []fixtureLoss     `json:"expected_losses"`
	DefaultLosses         []fixtureLoss     `json:"default_losses"`
	ResponsesOutput       json.RawMessage   `json:"responses_output"`
	ResponsesEncodeLosses []fixtureLoss     `json:"responses_encode_losses"`
}

type fixtureStream struct {
	Name                  string            `json:"name"`
	Chunks                []json.RawMessage `json:"chunks"`
	ExpectedEvents        json.RawMessage   `json:"expected_events"`
	ExpectedCitations     []fixtureCitation `json:"expected_citations"`
	ExpectedLosses        []fixtureLoss     `json:"expected_losses"`
	DefaultLosses         []fixtureLoss     `json:"default_losses"`
	ResponsesStreamLosses []fixtureLoss     `json:"responses_stream_losses"`
}

type fixtureFile struct {
	Nonstream []fixtureNonstream `json:"nonstream_cases"`
	Stream    []fixtureStream    `json:"stream_cases"`
}

func citationJSON(citations []ir.WebCitation) []fixtureCitation {
	out := make([]fixtureCitation, len(citations))
	for i, c := range citations {
		out[i] = fixtureCitation{c.BlockIndex, c.URL, c.Title, c.StartIndex, c.EndIndex}
	}
	return out
}

func lossJSON(losses []ir.Loss) []fixtureLoss {
	out := make([]fixtureLoss, len(losses))
	for i, l := range losses {
		out[i] = fixtureLoss{l.Path, l.Field, string(l.Reason), l.Detail}
	}
	return out
}

func canonicalLosses(losses []fixtureLoss) []fixtureLoss {
	out := append([]fixtureLoss(nil), losses...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Reason != b.Reason {
			return a.Reason < b.Reason
		}
		return a.Detail < b.Detail
	})
	return out
}

func assertLosses(t *testing.T, label string, got, want []fixtureLoss) {
	t.Helper()
	if g, w := canonicalLosses(got), canonicalLosses(want); !reflect.DeepEqual(g, w) {
		t.Fatalf("%s losses:\n got  %+v\n want %+v", label, g, w)
	}
}

func assertJSONEqual(t *testing.T, label string, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%s: decode got: %v", label, err)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("%s: decode want: %v", label, err)
	}
	if !reflect.DeepEqual(g, w) {
		gotText, _ := json.Marshal(g)
		wantText, _ := json.Marshal(w)
		t.Fatalf("%s JSON mismatch:\n got  %s\n want %s", label, gotText, wantText)
	}
}

func eventJSON(events []ir.Event) []byte {
	items := make([]json.RawMessage, len(events))
	for i, event := range events {
		encoded, err := ir.MarshalEvent(event)
		if err != nil {
			panic(err)
		}
		items[i] = encoded
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		panic(err)
	}
	return encoded
}

func TestGroundingCitationsFixture(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "grounding-citations", "cases.json"))
	if err != nil {
		t.Skipf("fixture not found: %v", err)
	}
	var fixture fixtureFile
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}

	for _, tc := range fixture.Nonstream {
		t.Run("nonstream/"+tc.Name, func(t *testing.T) {
			resp, citations, losses, err := gemini.DecodeResponseJSONWithCitations(tc.GeminiResponse)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			encoded, err := ir.MarshalResponse(resp)
			if err != nil {
				t.Fatal(err)
			}
			assertJSONEqual(t, "ir", encoded, tc.ExpectedIR)
			if got := citationJSON(citations); !reflect.DeepEqual(got, tc.ExpectedCitations) {
				t.Fatalf("citations = %+v, want %+v", got, tc.ExpectedCitations)
			}
			assertLosses(t, "explicit decode", lossJSON(losses), tc.ExpectedLosses)

			var wire gemini.Response
			if err := json.Unmarshal(tc.GeminiResponse, &wire); err != nil {
				t.Fatal(err)
			}
			typedResp, typedCitations, typedLosses, err := gemini.DecodeResponseWithCitations(&wire)
			if err != nil {
				t.Fatalf("typed decode: %v", err)
			}
			if !reflect.DeepEqual(typedResp, resp) || !reflect.DeepEqual(typedCitations, citations) {
				t.Fatalf("typed decode differs from JSON decode")
			}
			assertLosses(t, "typed decode", lossJSON(typedLosses), tc.ExpectedLosses)

			defaultResp, defaultLosses, err := gemini.DecodeResponseJSON(tc.GeminiResponse)
			if err != nil {
				t.Fatalf("default decode: %v", err)
			}
			defaultEncoded, err := ir.MarshalResponse(defaultResp)
			if err != nil {
				t.Fatal(err)
			}
			assertJSONEqual(t, "default ir", defaultEncoded, tc.ExpectedIR)
			assertLosses(t, "default decode", lossJSON(defaultLosses), tc.DefaultLosses)

			out, outLosses, err := responses.EncodeResponseWithCitations(resp, citations)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			assertLosses(t, "responses encode", lossJSON(outLosses), tc.ResponsesEncodeLosses)
			encodedOut, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			assertJSONEqual(t, "responses output", encodedOut, tc.ResponsesOutput)

			// Default Responses encode reads no companion and emits no
			// url_citation annotations; its losses are exactly the encode
			// losses above (the companion adds none).
			plain, plainLosses, err := responses.EncodeResponse(resp)
			if err != nil {
				t.Fatalf("default encode: %v", err)
			}
			assertLosses(t, "default encode", lossJSON(plainLosses), tc.ResponsesEncodeLosses)
			plainText, _ := json.Marshal(plain)
			if strings.Contains(string(plainText), "url_citation") {
				t.Fatalf("default encode emitted citation annotations: %s", plainText)
			}
		})
	}

	for _, tc := range fixture.Stream {
		t.Run("stream/"+tc.Name, func(t *testing.T) {
			chunks := make([]*gemini.Response, len(tc.Chunks))
			for i, chunkRaw := range tc.Chunks {
				var chunk gemini.Response
				if err := json.Unmarshal(chunkRaw, &chunk); err != nil {
					t.Fatalf("chunk %d: %v", i, err)
				}
				chunks[i] = &chunk
			}
			decode := func(options ...gemini.Option) ([]ir.Event, []fixtureCitation, []fixtureLoss) {
				decoder := gemini.NewStreamDecoder(options...)
				var events []ir.Event
				for _, chunk := range chunks {
					emitted, err := decoder.Feed(chunk)
					if err != nil {
						t.Fatalf("feed: %v", err)
					}
					events = append(events, emitted...)
				}
				var citations []fixtureCitation
				for _, event := range events {
					if delta, ok := event.(ir.MessageDelta); ok && len(delta.Citations) > 0 {
						citations = citationJSON(delta.Citations)
					}
				}
				return events, citations, lossJSON(decoder.Losses())
			}

			events, citations, losses := decode(gemini.WithCitations())
			assertJSONEqual(t, "events", eventJSON(events), tc.ExpectedEvents)
			if (len(citations) == 0 && len(tc.ExpectedCitations) == 0) || reflect.DeepEqual(citations, tc.ExpectedCitations) {
				// Equal; keep the zero/zero case fast.
			} else {
				t.Fatalf("citations = %+v, want %+v", citations, tc.ExpectedCitations)
			}
			assertLosses(t, "stream decode", losses, tc.ExpectedLosses)

			defaultEvents, _, defaultLosses := decode()
			assertJSONEqual(t, "default events", eventJSON(defaultEvents), tc.ExpectedEvents)
			assertLosses(t, "default stream decode", defaultLosses, tc.DefaultLosses)

			encoder := responses.NewStreamEncoder(responses.WithCitations())
			var encodedLosses []fixtureLoss
			for _, event := range events {
				_, emittedLosses, err := encoder.Apply(event)
				if err != nil {
					t.Fatalf("responses stream encode: %v", err)
				}
				encodedLosses = append(encodedLosses, lossJSON(emittedLosses)...)
			}
			assertLosses(t, "responses stream encode", encodedLosses, tc.ResponsesStreamLosses)
		})
	}
}

func TestGroundingCitationsMalformedCompanionIsStructuralError(t *testing.T) {
	raw := []byte(`{"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]}`)
	resp, _, _, err := gemini.DecodeResponseJSONWithCitations(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	cases := []ir.WebCitation{
		{BlockIndex: 0, URL: "", Title: "", StartIndex: 0, EndIndex: 1},
		{BlockIndex: 0, URL: "https://example.test/u", Title: "", StartIndex: 0, EndIndex: 6},
		{BlockIndex: 0, URL: "https://example.test/u", Title: "", StartIndex: 2, EndIndex: 1},
		{BlockIndex: 3, URL: "https://example.test/u", Title: "", StartIndex: 0, EndIndex: 1},
		{BlockIndex: -1, URL: "https://example.test/u", Title: "", StartIndex: 0, EndIndex: 1},
	}
	for i, citation := range cases {
		if _, _, err := responses.EncodeResponseWithCitations(resp, []ir.WebCitation{citation}); err == nil {
			t.Fatalf("case %d: malformed companion accepted", i)
		}
	}
	tool := &ir.Response{ID: "r", Model: "m", StopReason: ir.StopEndTurn, Content: []ir.Block{
		ir.ToolUseBlock{ID: "t", Name: "f", Input: json.RawMessage(`{}`)},
	}}
	if _, _, err := responses.EncodeResponseWithCitations(tool, []ir.WebCitation{{BlockIndex: 0, URL: "https://example.test/u", StartIndex: 0, EndIndex: 1}}); err == nil {
		t.Fatalf("non-text block citation accepted")
	}
}

func TestGroundingCitationsStreamEncoderRetry(t *testing.T) {
	decoder := gemini.NewStreamDecoder(gemini.WithCitations())
	chunks := []string{
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"Hi"}]}}]}`,
		`{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":" there"}]},"finishReason":"STOP","groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.test/a"}},{"web":{"uri":"https://example.test/b"}}],"groundingSupports":[{"segment":{"startIndex":0,"endIndex":2},"groundingChunkIndices":[0,1]}]}}]}`,
	}
	var events []ir.Event
	for _, chunk := range chunks {
		var wire gemini.Response
		if err := json.Unmarshal([]byte(chunk), &wire); err != nil {
			t.Fatal(err)
		}
		emitted, err := decoder.Feed(&wire)
		if err != nil {
			t.Fatalf("feed: %v", err)
		}
		events = append(events, emitted...)
	}
	encoder := responses.NewStreamEncoder(responses.WithCitations())
	for _, event := range events[:len(events)-2] {
		if _, _, err := encoder.Apply(event); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}
	invalid := ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{},
		Citations: []ir.WebCitation{{BlockIndex: 0, URL: "", StartIndex: 0, EndIndex: 1}}}
	if _, _, err := encoder.Apply(invalid); err == nil {
		t.Fatalf("invalid streaming companion accepted")
	}
	valid := ir.MessageDelta{StopReason: ir.StopEndTurn, Usage: ir.Usage{},
		Citations: []ir.WebCitation{
			{BlockIndex: 0, URL: "https://example.test/a", StartIndex: 0, EndIndex: 1},
			{BlockIndex: 0, URL: "https://example.test/b", StartIndex: 0, EndIndex: 1},
		}}
	out, losses, err := encoder.Apply(valid)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(out) == 0 {
		t.Fatalf("retry emitted no terminal events")
	}
	want := []fixtureLoss{
		{Path: "events[5].delta.citations[0]", Field: "citations", Reason: "unsupported-semantic",
			Detail: "Responses streaming cannot attach citations after the text block closed"},
		{Path: "events[5].delta.citations[1]", Field: "citations", Reason: "unsupported-semantic",
			Detail: "Responses streaming cannot attach citations after the text block closed"},
	}
	if got := lossJSON(losses); !reflect.DeepEqual(canonicalLosses(got), canonicalLosses(want)) {
		t.Fatalf("retry losses = %+v, want %+v", got, want)
	}
}

func TestGroundingCitationMetadataCoalescedSignedText(t *testing.T) {
	raw := []byte(`{
		"responseId": "resp_c",
		"modelVersion": "gemini-3-pro",
		"candidates": [{
			"index": 0,
			"content": {"role": "model", "parts": [
				{"text": "Hello"},
				{"text": "", "thoughtSignature": "sig_c"}
			]},
			"finishReason": "STOP",
			"citationMetadata": {
				"citationSources": [{"uri": "https://example.test/c", "startIndex": 0, "endIndex": 5}]
			}
		}],
		"usageMetadata": {"promptTokenCount": 4, "candidatesTokenCount": 1}
	}`)
	resp, citations, losses, err := gemini.DecodeResponseJSONWithCitations(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(losses) != 0 {
		t.Fatalf("losses = %+v", losses)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("content = %+v", resp.Content)
	}
	want := []fixtureCitation{{0, "https://example.test/c", "", 0, 5}}
	if got := citationJSON(citations); !reflect.DeepEqual(got, want) {
		t.Fatalf("citations = %+v, want %+v", got, want)
	}
}
