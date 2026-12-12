package interactions

import "github.com/elkpi/oxa-protocol/go/v4/modelmap"

// Option configures an Interactions converter. Options cover the
// caller-supplied model-name table (spec/03 §2) and the streaming terminal
// companion (spec/22 N-IX-13 extension).
type Option func(*options)

type options struct {
	models modelmap.Table
	// terminalFacts enables the non-document terminal companion on streaming
	// entries (spec/22 N-IX-13 extension).
	terminalFacts bool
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
