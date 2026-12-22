package messages

import (
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// options carries per-converter configuration. The package-level conversion
// functions accept variadic Options; with none supplied the model table
// defaults to the identity (no table installed is exactly an empty table,
// spec/03 s2).
type options struct {
	signatures           ir.SignatureOptions
	models               modelmap.Table
	terminalFacts        bool
	hostSchemaValidation bool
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

// WithHostSchemaValidation enables the host keyword-subset check of
// spec/24 N-SC-18 on the strict-schema encoders: the response-format site
// is checked unconditionally and a tool only under strict: true. It is
// off by default.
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
func WithExpectedSignatureOrigin(origin ir.SignatureOrigin) Option {
	return func(o *options) { o.signatures.Expected = &origin }
}
