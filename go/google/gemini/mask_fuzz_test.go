package gemini

import (
	"bytes"
	"encoding/json"
	"testing"
)

// FuzzMaskExtraCandidatesMatchesLegacy pins the fast candidate masker to the
// json.Decoder based implementation it replaced. For valid JSON the masked
// bytes must match exactly. For invalid JSON the caller only observes the
// final error after Response.UnmarshalJSON, which must match the legacy path.
func FuzzMaskExtraCandidatesMatchesLegacy(f *testing.F) {
	for _, seed := range []string{
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"totalTokenCount":1}}`,
		`{"candidates":[{"index":0,"content":{"parts":[{"text":"a"}]}},{"index":1,"content":{"parts":[{"text":"b"}]}}],"modelVersion":"m"}`,
		`{"candid\u0061tes":[{"index":0},{"index":1},{"index":2}],"modelVersion":"m"}`,
		`{"candidates":[ { "index" : 0 } , { "index" : 1 } ] , "modelVersion":"m"}`,
		`{"candidates":[]}`, `{"candidates":null}`, `{"modelVersion":"m"}`, `[]`, `null`,
		`{"candidates":[`, `{"candidates":[{}]}`, `{"":0000}`, `{"x":01}`, `{"x":1.}`, `{"x":+1}`,
		`{"candidates":[{"a":"\\"},{"b":"\""}]}`, `{"candidates":""}`, `{"candidates":1}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, gotErr := maskExtraCandidates(raw)
		want, wantErr := maskExtraCandidatesLegacy(raw)
		if json.Valid(raw) {
			if (gotErr == nil) != (wantErr == nil) || (gotErr != nil && gotErr.Error() != wantErr.Error()) {
				t.Fatalf("valid JSON %q: mask err = %v, legacy err = %v", raw, gotErr, wantErr)
			}
			if gotErr == nil && !bytes.Equal(got, want) {
				t.Fatalf("valid JSON %q: mask = %q, legacy = %q", raw, got, want)
			}
			return
		}
		// Invalid JSON: compare the error the public decoder reports after
		// unmarshalling, so a skipped legacy error must surface identically.
		var curErr, legacyErr error
		if gotErr != nil {
			curErr = gotErr
		} else {
			var resp Response
			curErr = resp.UnmarshalJSON(got)
		}
		if wantErr != nil {
			legacyErr = wantErr
		} else {
			var resp Response
			legacyErr = resp.UnmarshalJSON(want)
		}
		if (curErr == nil) != (legacyErr == nil) || (curErr != nil && curErr.Error() != legacyErr.Error()) {
			t.Fatalf("invalid JSON %q: decode error = %v, legacy = %v", raw, curErr, legacyErr)
		}
	})
}
