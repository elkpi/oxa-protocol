package responses

import "github.com/elkpi/oxa-protocol/go/v3/modelmap"

// options carries per-converter configuration. The package-level conversion
// functions accept variadic Options; with none supplied the model table
// defaults to the identity (no table installed is exactly an empty table,
// spec/03 s2).
type options struct {
	models modelmap.Table
	// schemaFallbackName names an anonymous response format. Only the
	// strict-schema entry point reads it (spec/23 N-SC-17).
	schemaFallbackName string
}

// Option configures a converter.
type Option func(*options)

// WithModelMap installs a caller-supplied model-name table (spec/03 s2).
// Lookup is exact-match with identity fallback; the table applies on both
// conversion directions.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) {
		o.models = t
	}
}

// WithSchemaFallbackName supplies the name a strict-schema encode writes an
// anonymous json_schema response format under (spec/23 N-SC-16). The default
// encoders ignore it.
func WithSchemaFallbackName(name string) Option {
	return func(o *options) {
		o.schemaFallbackName = name
	}
}

func newOptions(opts ...Option) *options {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}
	return o
}
