package chatcompletions

import (
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// options carries per-converter configuration. The package-level conversion
// functions accept variadic Options; with none supplied the model table
// defaults to the identity (no table installed is exactly an empty table,
// spec/03 s2).
type options struct {
	signatures ir.SignatureOptions
	models     modelmap.Table
	// geminiCompatOutput enables rendering ToolUseBlock signatures as the
	// Gemini extension extra_content.google.thought_signature on encode
	// (spec/10 N-CC-18). Decode always recognizes the extension. Default off:
	// a ToolUseBlock signature is omitted with an unmapped-field loss so
	// standard Chat Completions targets never receive the non-standard field.
	geminiCompatOutput bool
	// hostSchemaValidation enables the host check of spec/24 N-SC-18.
	hostSchemaValidation bool
	// schemaFallbackName names an anonymous response format. Only the
	// strict-schema entry point reads it (spec/24 N-SC-17).
	schemaFallbackName string
	// terminalFacts enables the non-document terminal companion on streaming
	// encoding.
	terminalFacts bool
}

// Option configures a converter.
type Option func(*options)

// WithTerminalFacts enables the non-document terminal companion on streaming
// encoding. It adds no serialized field and is off by default.
func WithTerminalFacts() Option {
	return func(o *options) { o.terminalFacts = true }
}

// WithModelMap installs a caller-supplied model-name table (spec/03 s2).
// Lookup is exact-match with identity fallback; the table applies on both
// conversion directions.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) {
		o.models = t
	}
}

// WithGeminiCompatOutput opts encode into writing a ToolUseBlock signature as
// extra_content.google.thought_signature. Call this only when the output
// targets a Gemini-compatible Chat Completions backend (spec/10 N-CC-18).
func WithGeminiCompatOutput() Option {
	return func(o *options) {
		o.geminiCompatOutput = true
	}
}

// WithSchemaFallbackName supplies the name a strict-schema encode writes an
// anonymous json_schema response format under (spec/24 N-SC-16). The default
// encoders ignore it.
func WithSchemaFallbackName(name string) Option {
	return func(o *options) {
		o.schemaFallbackName = name
	}
}

// WithHostSchemaValidation enables the host keyword-subset check of
// spec/24 N-SC-18 on the strict-schema encoder. It checks a site only
// where its own strict flag is true and is off by default.
func WithHostSchemaValidation() Option {
	return func(o *options) { o.hostSchemaValidation = true }
}

func newOptions(opts ...Option) *options {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}
	return o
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
// On explicit decode it identifies the caller-controlled compatibility channel.
func WithExpectedSignatureOrigin(origin ir.SignatureOrigin) Option {
	return func(o *options) { o.signatures.Expected = &origin }
}
