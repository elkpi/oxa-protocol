package responses

import "github.com/elkpi/oxa-protocol/go/v4/modelmap"

// options carries per-converter configuration. The package-level conversion
// functions accept variadic Options; with none supplied the model table
// defaults to the identity (no table installed is exactly an empty table,
// spec/03 s2).
type options struct {
	models modelmap.Table
	// hostSchemaValidation enables the host check of spec/24 N-SC-18.
	hostSchemaValidation bool
	// schemaFallbackName names an anonymous response format. Only the
	// strict-schema entry point reads it (spec/24 N-SC-17).
	schemaFallbackName string
	// officialAudioOutput opts request encoding into rendering plain wav/mp3
	// inline audio as the nested input_audio object (spec/19 N-AUD-2).
	officialAudioOutput bool
	// terminalFacts enables the non-document terminal companion on streaming
	// entries (spec/11 N-R-11 extension).
	terminalFacts bool
	// citations enables the streaming citation companion gap handling
	// (spec/11 N-R-25). Off by default.
	citations bool
}

// Option configures a converter.
type Option func(*options)

// WithTerminalFacts enables the non-document terminal companion on the
// streaming decoder and encoder (spec/11 N-R-11 extension). It adds no
// serialized field and is off by default.
func WithTerminalFacts() Option {
	return func(o *options) { o.terminalFacts = true }
}

// WithCitations enables reading the non-document WebCitation companion on
// streaming MessageDelta input and reporting the target encoding gap
// (spec/11 N-R-25). It adds no serialized field and is off by default.
func WithCitations() Option {
	return func(o *options) { o.citations = true }
}

// WithModelMap installs a caller-supplied model-name table (spec/03 s2).
// Lookup is exact-match with identity fallback; the table applies on both
// conversion directions.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) {
		o.models = t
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

// WithOfficialAudioOutput opts request encoding into writing a plain wav/mp3
// inline audio block as the nested {"data","format"} input_audio object
// (spec/19 N-AUD-2). Without it inline audio is encoded as an audio_url data
// URL, which is the only inline shape the Codex content model defines. It
// applies to user messages and to ordinary and custom tool results.
func WithOfficialAudioOutput() Option {
	return func(o *options) {
		o.officialAudioOutput = true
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
