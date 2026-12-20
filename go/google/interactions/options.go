package interactions

import (
	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// Option configures an Interactions converter. Options cover the
// caller-supplied model-name table (spec/03 §2) and the streaming terminal
// companion (spec/22 N-IX-13 extension).
type Option func(*options)

type options struct {
	signatures ir.SignatureOptions
	models     modelmap.Table
	// terminalFacts enables the non-document terminal companion on streaming
	// entries (spec/22 N-IX-13 extension).
	terminalFacts bool
	// inputAudio opts request conversion into Interactions input audio
	// (spec/19 N-AUD-5). Off by default.
	inputAudio bool
}

// WithModelMap installs a caller-supplied model-name table (spec/03 §2). It
// applies on both conversion directions and on streaming converters.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) { o.models = t }
}

// WithTerminalFacts enables the non-document terminal companion on the
// streaming decoder and encoder (spec/22 N-IX-13 extension). It adds no
// serialized field and is off by default.
func WithTerminalFacts() Option {
	return func(o *options) { o.terminalFacts = true }
}

// WithInputAudio opts Interactions request decoding and encoding into
// spec/19 N-AUD-5 input audio. It is off by default.
func WithInputAudio() Option {
	return func(o *options) { o.inputAudio = true }
}

// mapModel applies the configured table, tolerating a nil receiver so a
// zero-value StreamDecoder or StreamEncoder behaves like an unconfigured one.
func (o *options) mapModel(model string) string {
	if o == nil {
		return model
	}
	return o.models.Map(model)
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
