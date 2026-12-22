package vectest

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// Vector tags that route a request vector through the strict-schema entry
// points (spec/24). A tag prefixed with TagSchemaFallbackName carries the
// caller-supplied fallback name of an anonymous response format, and
// TagHostSchemaValidation enables the host keyword-subset check of §5a on
// the gated sites.
const (
	TagStrictSchema         = "strict-schema"
	TagSchemaFallbackName   = "schema-fallback-name:"
	TagHostSchemaValidation = "host-schema-validation"
)

// StrictSchemaOptions carries the caller-supplied options of one
// strict-schema request encode (spec/24 N-SC-15).
type StrictSchemaOptions struct {
	SchemaFallbackName string
	// HostSchemaValidation enables the host check of spec/24 N-SC-18;
	// the target face fixes the profile.
	HostSchemaValidation bool
}

// StrictRequestEncoder is an optional test-adapter capability: the face's
// strict-schema request encoder (spec/24 N-SC-2). A refusal returns no output
// with omitted == true; err is reserved for structural errors.
type StrictRequestEncoder interface {
	EncodeRequestIRStrictSchema(req *ir.Request, opts StrictSchemaOptions) (out json.RawMessage, losses []ir.Loss, omitted bool, err error)
}

// strictSchemaEncoder returns target's strict-schema capability. An adapter
// without it cannot execute a strict vector; the harness must not fall back
// to the default encoder.
func strictSchemaEncoder(target Converter) (StrictRequestEncoder, error) {
	encoder, ok := target.(StrictRequestEncoder)
	if !ok {
		return nil, fmt.Errorf("face %q adapter has no strict-schema encoder", target.Face())
	}
	return encoder, nil
}

// strictSchemaOptions reads the strict-schema options a vector's tags carry.
func strictSchemaOptions(tags []string) StrictSchemaOptions {
	var opts StrictSchemaOptions
	for _, tag := range tags {
		if strings.HasPrefix(tag, TagSchemaFallbackName) {
			opts.SchemaFallbackName = strings.TrimPrefix(tag, TagSchemaFallbackName)
		}
		if tag == TagHostSchemaValidation {
			opts.HostSchemaValidation = true
		}
	}
	return opts
}

// verifyStrictOutcome checks one strict-schema encode result against the
// vector: an expected_omitted vector wants a refusal, any other vector wants
// the document its expected_output names.
func verifyStrictOutcome(v Vector, out json.RawMessage, omitted bool) error {
	switch {
	case v.ExpectedOmitted && !omitted:
		return fmt.Errorf("expected no output document, got %s", out)
	case v.ExpectedOmitted:
		return nil
	case omitted:
		return fmt.Errorf("unexpected refusal: the conversion returned no output document")
	case len(out) == 0:
		return fmt.Errorf("the encoder returned neither an output document nor a refusal")
	}
	return CompareJSON(v.ExpectedOut, out)
}
