package gemini

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// ToolUseIDContext identifies the position of a synthesized tool-call ID.
type ToolUseIDContext struct {
	ContentIndex int
	PartIndex    int
	Name         string
	Input        string
}

// ToolUseIDGenerator supplies the suffix of a synthesized tool-call ID. The
// prefix invariant is owned by the caller-supplied prefix, not by the result.
type ToolUseIDGenerator func(ToolUseIDContext) string

const defaultToolIDPrefix = "gemini_call_"

type options struct {
	signatureGate *ir.SignatureGate
	signatures    ir.SignatureOptions
	models        modelmap.Table
	requestModel  string
	toolIDPrefix  string
	toolIDGen     ToolUseIDGenerator
	terminalFacts bool
	citations     bool
}

// Option configures a converter.
type Option func(*options)

// WithTerminalFacts enables the non-document terminal companion on streaming
// encoding. It adds no serialized field and is off by default.
func WithTerminalFacts() Option {
	return func(o *options) { o.terminalFacts = true }
}

// WithCitations opts the streaming decoder into collecting the non-document
// WebCitation companion (spec/18 N-GM-66). It adds no serialized field and is
// off by default.
func WithCitations() Option {
	return func(o *options) { o.citations = true }
}

// WithModelMap installs a caller-supplied model-name table (spec/03 §2). It
// applies on both conversion directions.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) { o.models = t }
}

// WithRequestModel supplies the IR request model when the Gemini request body
// carries no model field (spec/18 N-GM-5).
func WithRequestModel(model string) Option {
	return func(o *options) { o.requestModel = model }
}

// WithToolUseIDGenerator replaces the default synthetic tool-call ID rule.
// The emitted ID is always prefix + gen(ctx); an empty prefix falls back to
// the default.
func WithToolUseIDGenerator(prefix string, gen ToolUseIDGenerator) Option {
	return func(o *options) {
		o.toolIDPrefix = prefix
		o.toolIDGen = gen
	}
}

func newOptions(opts ...Option) *options {
	o := &options{toolIDPrefix: defaultToolIDPrefix}
	for _, opt := range opts {
		opt(o)
	}
	if o.toolIDPrefix == "" {
		o.toolIDPrefix = defaultToolIDPrefix
	}
	return o
}

func (o *options) toolID(ctx ToolUseIDContext) string {
	if o.toolIDGen != nil {
		return o.toolIDPrefix + o.toolIDGen(ctx)
	}
	return fmt.Sprintf("%s%d_%d", o.toolIDPrefix, ctx.ContentIndex, ctx.PartIndex)
}

func (o *options) isSyntheticID(id string) bool {
	return len(id) > len(o.toolIDPrefix) && id[:len(o.toolIDPrefix)] == o.toolIDPrefix
}

// WithSignatureBindings collects closed stream bindings or selects checked
// request encoding with the supplied request positions. An empty list still
// enables checks. Repeated options accumulate bindings.
func WithSignatureBindings(bindings ...ir.SignatureBinding) Option {
	saved := append([]ir.SignatureBinding(nil), bindings...)
	return func(o *options) {
		o.signatures.Collect = true
		o.signatures.Bindings = append(o.signatures.Bindings, saved...)
	}
}

// WithExpectedSignatureOrigin declares the protocol of unbound request
// signatures. A binding at the same position always takes precedence.
func WithExpectedSignatureOrigin(origin ir.SignatureOrigin) Option {
	return func(o *options) { o.signatures.Expected = &origin }
}
