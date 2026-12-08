package vectest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// strictFakeTarget is a programmable target adapter with the strict-schema
// capability (spec/23). Its default encoder deliberately returns a different
// document, so a harness that ignored the "strict-schema" tag cannot satisfy
// a strict vector.
type strictFakeTarget struct {
	fakeCrossConverter
	strictCalls   int
	strictOpts    StrictSchemaOptions
	strictOut     json.RawMessage
	strictLosses  []ir.Loss
	strictOmitted bool
}

func (f *strictFakeTarget) EncodeRequestIRStrictSchema(_ *ir.Request, opts StrictSchemaOptions) (json.RawMessage, []ir.Loss, bool, error) {
	f.strictCalls++
	f.strictOpts = opts
	return f.strictOut, f.strictLosses, f.strictOmitted, nil
}

var strictRefusal = ir.Loss{
	Path:   "tools[0].input_schema/properties/due/propertyOrdering",
	Field:  "propertyOrdering",
	Reason: ir.LossUnsupportedSemantic,
}

func strictCrossVector(name string, extraTags ...string) Vector {
	v := crossTestVector(name, "alpha", "beta", true)
	v.Tags = append(v.Tags, extraTags...)
	v.ExpectedOut = nil
	v.ExpectedOmitted = true
	v.ExpectedLosses = []Loss{{Path: strictRefusal.Path, Field: strictRefusal.Field, Reason: string(strictRefusal.Reason)}}
	return v
}

func TestRunCrossStrictSchemaRefusedVector(t *testing.T) {
	root := setupStreamVectorRepo(t)
	alpha := &fakeCrossConverter{face: "alpha", decodedReq: &ir.Request{Model: "m"}}
	beta := &strictFakeTarget{
		fakeCrossConverter: fakeCrossConverter{face: "beta", encodedReq: []byte(`{"kind":"default"}`)},
		strictLosses:       []ir.Loss{strictRefusal},
		strictOmitted:      true,
	}
	writeCrossVector(t, root, "alpha-to-beta-request.json",
		strictCrossVector("alpha-to-beta-request", "strict-schema", "schema-fallback-name:weather"))

	RunCross(t, alpha, beta)

	if beta.strictCalls != 1 {
		t.Fatalf("strict encode calls = %d, want 1", beta.strictCalls)
	}
	if beta.strictOpts.SchemaFallbackName != "weather" {
		t.Fatalf("strict options = %+v, want fallback name \"weather\"", beta.strictOpts)
	}
}

func TestRunCrossStrictSchemaEncodedVectorThenDefaultVector(t *testing.T) {
	root := setupStreamVectorRepo(t)
	encodeLoss := ir.Loss{Path: "params", Field: "g", Reason: ir.LossUnmappedField}
	alpha := &fakeCrossConverter{face: "alpha", decodedReq: &ir.Request{Model: "m"}}
	beta := &strictFakeTarget{
		fakeCrossConverter: fakeCrossConverter{
			face:         "beta",
			encodedReq:   []byte(`{"kind":"default"}`),
			encodeLosses: []ir.Loss{encodeLoss},
		},
		strictOut: json.RawMessage(`{"kind":"strict"}`),
	}
	strict := strictCrossVector("alpha-to-beta-request", "strict-schema")
	strict.ExpectedOut = json.RawMessage(`{"kind":"strict"}`)
	strict.ExpectedOmitted = false
	strict.ExpectedLosses = nil
	writeCrossVector(t, root, "alpha-to-beta-request.json", strict)
	plain := crossTestVector("alpha-to-beta-plain", "alpha", "beta", true)
	plain.ExpectedOut = json.RawMessage(`{"kind":"default"}`)
	plain.ExpectedLosses = []Loss{{Path: "params", Field: "g", Reason: "unmapped-field"}}
	writeCrossVector(t, root, "alpha-to-beta-plain.json", plain)

	RunCross(t, alpha, beta)

	if beta.strictCalls != 1 {
		t.Fatalf("strict encode calls = %d, want 1 (only the tagged vector)", beta.strictCalls)
	}
	if beta.strictOpts.SchemaFallbackName != "" {
		t.Fatalf("strict options = %+v, want no fallback name", beta.strictOpts)
	}
}

// A target without the strict-schema capability cannot execute a strict
// vector; the harness must refuse instead of silently using the default one.
func TestStrictSchemaEncoderRequiresCapability(t *testing.T) {
	if _, err := strictSchemaEncoder(&fakeCrossConverter{face: "beta"}); err == nil {
		t.Fatal("strictSchemaEncoder(plain converter) error = nil, want a missing-capability error")
	}
	strict := &strictFakeTarget{fakeCrossConverter: fakeCrossConverter{face: "beta"}}
	if _, err := strictSchemaEncoder(strict); err != nil {
		t.Fatalf("strictSchemaEncoder(strict converter) error = %v", err)
	}
}

func TestStrictSchemaOptionsFromTags(t *testing.T) {
	opts := strictSchemaOptions([]string{"cross", "request", "schema-fallback-name:weather_result", "strict-schema"})
	if opts.SchemaFallbackName != "weather_result" {
		t.Fatalf("SchemaFallbackName = %q, want \"weather_result\"", opts.SchemaFallbackName)
	}
	if got := strictSchemaOptions([]string{"strict-schema", "schema-fallback-name-x"}).SchemaFallbackName; got != "" {
		t.Fatalf("a look-alike tag set SchemaFallbackName = %q, want empty", got)
	}
}

func TestVerifyStrictOutcome(t *testing.T) {
	refused := Vector{ExpectedOmitted: true}
	encoded := Vector{ExpectedOut: json.RawMessage(`{"kind":"strict"}`)}
	cases := []struct {
		name    string
		vector  Vector
		out     string
		omitted bool
		wantErr bool
	}{
		{name: "refused as expected", vector: refused, omitted: true},
		{name: "refused vector got output", vector: refused, out: `{"kind":"strict"}`, wantErr: true},
		{name: "encoded as expected", vector: encoded, out: `{"kind":"strict"}`},
		{name: "encoded vector got refusal", vector: encoded, omitted: true, wantErr: true},
		{name: "encoded vector got another document", vector: encoded, out: `{"kind":"default"}`, wantErr: true},
		{name: "encoded vector got no output", vector: encoded, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyStrictOutcome(tc.vector, json.RawMessage(tc.out), tc.omitted)
			if (err != nil) != tc.wantErr {
				t.Fatalf("verifyStrictOutcome() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// A face-local from-ir request vector tagged strict-schema runs through the
// same capability.
func TestRunStrictSchemaFromIRVector(t *testing.T) {
	root := setupStreamVectorRepo(t)
	beta := &strictFakeTarget{
		fakeCrossConverter: fakeCrossConverter{face: "beta", encodedReq: []byte(`{"kind":"default"}`)},
		strictLosses:       []ir.Loss{strictRefusal},
		strictOmitted:      true,
	}
	v := Vector{
		Name:            "beta.nonstream.strict-from-ir",
		Description:     "strict-schema harness coverage",
		Mode:            "nonstream",
		Conversion:      "from-ir",
		Source:          Endpoint{Protocol: "beta"},
		Target:          Endpoint{Protocol: "beta"},
		Input:           json.RawMessage(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`),
		ExpectedLosses:  []Loss{{Path: strictRefusal.Path, Field: strictRefusal.Field, Reason: string(strictRefusal.Reason)}},
		ExpectedOmitted: true,
		Tags:            []string{"request", "strict-schema"},
	}
	writeNonstreamVector(t, root, "beta", "strict-from-ir.json", v)

	Run(t, beta)

	if beta.strictCalls != 1 {
		t.Fatalf("strict encode calls = %d, want 1", beta.strictCalls)
	}
}

func writeNonstreamVector(t *testing.T, root, face, fileName string, v Vector) {
	t.Helper()
	dir := filepath.Join(root, "vectors", face, "nonstream")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("make vector directory: %v", err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal vector: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileName), raw, 0o644); err != nil {
		t.Fatalf("write vector: %v", err)
	}
}
