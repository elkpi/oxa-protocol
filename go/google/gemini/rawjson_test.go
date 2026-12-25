package gemini

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCaptureExtraMatchesJSONMap(t *testing.T) {
	cases := []struct {
		raw   string
		known []string
	}{
		{`{}`, nil},
		{`{"a":1}`, []string{"a"}},
		{`{"a":1,"b":{"c":[1,2]},"d":"e"}`, []string{"a"}},
		{`{"a":null,"B":true}`, []string{"a"}},
		{`{"tex\u0074":"x","extra":"a\"b"}`, []string{"text"}},
		{`{"":"empty","num":-1.5e2}`, nil},
		{`{"sys\u0049nstruction":1,"x":2}`, []string{"systemInstruction"}},
		{`{"extra":  { "a" : 1 }  , "known":2}`, []string{"known"}},
		{`null`, nil},
		{`[]`, nil},
		{`"x"`, nil},
		{`{`, nil},
	}
	for _, tc := range cases {
		var got map[string]json.RawMessage
		gotErr := captureExtra([]byte(tc.raw), &got, tc.known...)
		var raw map[string]json.RawMessage
		refErr := json.Unmarshal([]byte(tc.raw), &raw)
		var want map[string]json.RawMessage
		if refErr == nil && raw != nil {
			known := make(map[string]bool, len(tc.known))
			for _, key := range tc.known {
				known[key] = true
			}
			for key, value := range raw {
				if known[key] {
					continue
				}
				if want == nil {
					want = make(map[string]json.RawMessage)
				}
				want[key] = value
			}
		}
		if (gotErr == nil) != (refErr == nil && raw != nil) {
			t.Fatalf("captureExtra(%s) error = %v, want reference error", tc.raw, gotErr)
		}
		if gotErr != nil {
			if !strings.Contains(gotErr.Error(), "value must be a JSON object") {
				t.Fatalf("captureExtra(%s) error = %v", tc.raw, gotErr)
			}
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("captureExtra(%s) = %#v, want %#v", tc.raw, got, want)
		}
	}
}

func TestDiscardedCandidateStillRequiresValidJSON(t *testing.T) {
	const prefix = `{"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"},`
	for _, discarded := range []string{`01`, `{"index":}`, `{"nested":[1,]}`, `"\q"`, `{"k":1,"\u006b":2}`} {
		raw := []byte(prefix + discarded + `]}`)
		if resp, losses, err := DecodeResponseJSON(raw); err == nil || resp != nil || len(losses) != 0 {
			t.Errorf("response accepted invalid candidate %s: err=%v losses=%v", discarded, err, losses)
		}
		d := NewStreamDecoder()
		if events, err := d.FeedJSON(raw); err == nil || len(events) != 0 || len(d.Losses()) != 0 {
			t.Errorf("stream accepted invalid candidate %s: err=%v events=%d losses=%v", discarded, err, len(events), d.Losses())
			continue
		}
		// 有效 JSON 中，被丢弃的候选无需满足 Candidate 的字段类型约束。
		events, err := d.FeedJSON([]byte(prefix + `{"index":"ignored"}]}`))
		if err != nil || len(events) == 0 || len(d.Losses()) != 1 || d.Losses()[0].Path != "candidates[1]" {
			t.Fatalf("retry failed: err=%v events=%d losses=%v", err, len(events), d.Losses())
		}
	}
}

func TestMaskExtraCandidatesMatchesLegacy(t *testing.T) {
	cases := []string{
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"totalTokenCount":1}}`,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"a"}]}},{"index":1,"content":{"parts":[{"text":"b"}]}}],"modelVersion":"m"}`,
		`{"candid\u0061tes":[{"index":0},{"index":1},{"index":2}],"modelVersion":"m"}`,
		`{"candidates":[ { "index" : 0 } , { "index" : 1 } ] , "modelVersion":"m"}`,
		`{"candidates":[]}`,
		`{"candidates":null}`,
		`{"modelVersion":"m"}`,
		`[]`,
		`null`,
		`"x"`,
		`{"candidates":[`,
	}
	for _, raw := range cases {
		got, gotErr := maskExtraCandidates([]byte(raw))
		want, wantErr := maskExtraCandidatesLegacy([]byte(raw))
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("maskExtraCandidates(%s) error = %v, want %v", raw, gotErr, wantErr)
		}
		if gotErr != nil {
			continue
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("maskExtraCandidates(%s) = %s, want %s", raw, got, want)
		}
	}
}
