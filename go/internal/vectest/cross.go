package vectest

import (
	"testing"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// RunCross executes every nonstream cross-protocol vector whose source and
// target endpoints match the two converters' Face() protocol names. Each
// vector composes source decode -> IR -> target encode; the target wire
// output compares structurally and the reported losses are the decode
// losses followed by the encode losses, compared as an unordered set. A
// matched pair with no vectors fails the test.
func RunCross(t *testing.T, source, target Converter) {
	t.Helper()
	root := FindRepoRoot(".")
	if root == "" {
		t.Skip("repo root not found; vector tests skipped (dependency mode)")
	}
	vectors, err := LoadVectors(root, "cross", "nonstream")
	if err != nil {
		t.Fatalf("load cross vectors: %v", err)
	}
	matched := crossVectorsFor(source, target, vectors)
	if len(matched) == 0 {
		t.Fatalf("no cross vectors found for pair %s -> %s", source.Face(), target.Face())
	}
	for _, v := range matched {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			// Both adapters see the vector's tags and each acts on the tags
			// it knows: a chatcompletions target honors "gemini-compat-encode"
			// (N-CC-18), a target with the capability honors "strict-schema"
			// (spec/23).
			setVectorTags(source, v.Tags)
			defer setVectorTags(source, nil)
			setVectorTags(target, v.Tags)
			defer setVectorTags(target, nil)
			runCrossVector(t, source, target, v)
		})
	}
	t.Logf("vectest: executed %d cross vectors for %s -> %s", len(matched), source.Face(), target.Face())
}

// setVectorTags forwards tags to a converter that reads per-vector options.
func setVectorTags(conv Converter, tags []string) {
	if setter, ok := conv.(vectorTagSetter); ok {
		setter.SetVectorTags(tags)
	}
}

// crossVectorsFor selects the vectors whose endpoints match the pair.
func crossVectorsFor(source, target Converter, vectors []Vector) []Vector {
	var out []Vector
	for _, v := range vectors {
		if v.Source.Protocol == source.Face() && v.Target.Protocol == target.Face() {
			out = append(out, v)
		}
	}
	return out
}

// crossStreamVectorsFor selects the stream vectors whose endpoints match the
// pair of stream converters.
func hasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

func crossStreamVectorsFor(source, target StreamConverter, vectors []Vector) []Vector {
	var out []Vector
	for _, v := range vectors {
		if v.Source.Protocol == source.Face() && v.Target.Protocol == target.Face() {
			out = append(out, v)
		}
	}
	return out
}

// RunCrossStream executes every cross-stream vector whose source and target
// endpoints match the two stream converters' Face() protocol names. Each
// vector composes source native events -> IR event stream -> target native
// events by reusing the to-ir and from-ir stream runners; the target native
// event envelope compares structurally and the reported losses are the decode
// losses followed by the encode losses, compared as an unordered set. A
// matched pair with no vectors fails the test.
func RunCrossStream(t *testing.T, source, target StreamConverter) {
	t.Helper()
	root := FindRepoRoot(".")
	if root == "" {
		t.Skip("repo root not found; vector tests skipped (dependency mode)")
	}
	vectors, err := LoadVectors(root, "cross", "stream")
	if err != nil {
		t.Fatalf("load cross stream vectors: %v", err)
	}
	matched := crossStreamVectorsFor(source, target, vectors)
	if len(matched) == 0 {
		t.Fatalf("no cross stream vectors found for pair %s -> %s", source.Face(), target.Face())
	}
	for _, v := range matched {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			// Cross vectors whose target is chatcompletions run the target
			// encoder with Gemini-compatible output when the vector opts in via
			// the "gemini-compat-encode" tag (N-CC-18).
			if setter, ok := target.(vectorTagSetter); ok && v.Target.Protocol == "chatcompletions" && hasTag(v.Tags, "gemini-compat-encode") {
				setter.SetVectorTags([]string{"gemini-compat-encode"})
				defer setter.SetVectorTags(nil)
			} else if setter, ok := source.(vectorTagSetter); ok {
				setter.SetVectorTags(v.Tags)
			}
			if resetter, ok := source.(streamVectorResetter); ok {
				resetter.ResetStreamVector()
			}
			if resetter, ok := target.(streamVectorResetter); ok {
				resetter.ResetStreamVector()
			}
			runCrossStreamVector(t, source, target, v)
		})
	}
	t.Logf("vectest: executed %d cross stream vectors for %s -> %s", len(matched), source.Face(), target.Face())
}

func runCrossStreamVector(t *testing.T, source, target StreamConverter, v Vector) {
	t.Helper()
	if v.Conversion != "protocol-to-protocol" {
		t.Fatalf("cross stream vector %s has conversion %q, want protocol-to-protocol", v.Name, v.Conversion)
	}
	irStream, decodeLosses, err := runStreamToIR(source, v.Input)
	if err != nil {
		t.Fatalf("cross stream decode failed: %v", err)
	}
	out, encodeLosses, err := runStreamFromIR(target, irStream)
	if err != nil {
		t.Fatalf("cross stream encode failed: %v", err)
	}
	if err := CompareJSON(v.ExpectedOut, out); err != nil {
		t.Errorf("expected_output mismatch: %v\nexpected: %s\nactual:   %s", err, v.ExpectedOut, out)
	}
	losses := append(append([]ir.Loss{}, decodeLosses...), encodeLosses...)
	compareLosses(t, v, losses)
}

func runCrossVector(t *testing.T, source, target Converter, v Vector) {
	t.Helper()
	if v.Conversion != "protocol-to-protocol" {
		t.Fatalf("cross vector %s has conversion %q, want protocol-to-protocol", v.Name, v.Conversion)
	}
	var out []byte
	var decodeLosses, encodeLosses []ir.Loss
	var err error
	if v.isRequest() {
		var req *ir.Request
		req, decodeLosses, err = source.DecodeRequestWire(v.Input)
		if err == nil && hasTag(v.Tags, TagStrictSchema) {
			encoder, capErr := strictSchemaEncoder(target)
			if capErr != nil {
				t.Fatalf("vector %s: %v", v.Name, capErr)
			}
			var omitted bool
			out, encodeLosses, omitted, err = encoder.EncodeRequestIRStrictSchema(req, strictSchemaOptions(v.Tags))
			if err != nil {
				t.Fatalf("strict cross encode failed: %v", err)
			}
			if outcomeErr := verifyStrictOutcome(v, out, omitted); outcomeErr != nil {
				t.Errorf("strict outcome mismatch: %v", outcomeErr)
			}
			compareLosses(t, v, append(append([]ir.Loss{}, decodeLosses...), encodeLosses...))
			return
		}
		if err == nil {
			if v.ExpectedOmitted {
				t.Fatalf("vector %s: expected_omitted needs the %q tag", v.Name, TagStrictSchema)
			}
			out, encodeLosses, err = target.EncodeRequestIR(req)
		}
	} else {
		var resp *ir.Response
		resp, decodeLosses, err = source.DecodeResponseWire(v.Input)
		if err == nil {
			out, encodeLosses, err = target.EncodeResponseIR(resp)
		}
	}
	if err != nil {
		t.Fatalf("cross conversion failed: %v", err)
	}
	if err := CompareJSON(v.ExpectedOut, out); err != nil {
		t.Errorf("expected_output mismatch: %v\nexpected: %s\nactual:   %s", err, v.ExpectedOut, out)
	}
	losses := append(append([]ir.Loss{}, decodeLosses...), encodeLosses...)
	compareLosses(t, v, losses)
}
