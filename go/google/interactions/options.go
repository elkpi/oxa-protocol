package interactions

import "github.com/elkpi/oxa-protocol/go/v3/modelmap"

// Option configures an Interactions converter. The only option is the
// caller-supplied model-name table (spec/03 §2).
type Option func(*options)

type options struct {
	models modelmap.Table
}

// WithModelMap installs a caller-supplied model-name table (spec/03 §2). It
// applies on both conversion directions and on streaming converters.
func WithModelMap(t modelmap.Table) Option {
	return func(o *options) { o.models = t }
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
