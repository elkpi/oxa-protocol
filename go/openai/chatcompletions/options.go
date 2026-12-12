package chatcompletions

import "github.com/elkpi/oxa-protocol/go/v4/modelmap"

// options carries per-converter configuration. The package-level conversion
// functions accept variadic Options; with none supplied the model table
// defaults to the identity (no table installed is exactly an empty table,
// spec/03 s2).
type options struct {
	models modelmap.Table
	// geminiCompatOutput enables rendering ToolUseBlock signatures as the
	// Gemini extension extra_content.google.thought_signature on encode
	// (spec/10 N-CC-18). Decode always recognizes the extension. Default off:
	// a ToolUseBlock signature is omitted with an unmapped-field loss so
	// standard Chat Completions targets never receive the non-standard field.
	geminiCompatOutput bool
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

// WithGeminiCompatOutput opts encode into writing a ToolUseBlock signature as
// extra_content.google.thought_signature. Call this only when the output
// targets a Gemini-compatible Chat Completions backend (spec/10 N-CC-18).
func WithGeminiCompatOutput() Option {
	return func(o *options) {
		o.geminiCompatOutput = true
	}
}

func newOptions(opts ...Option) *options {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}
	return o
}
