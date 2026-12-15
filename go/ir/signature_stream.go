package ir

import "slices"

// SignatureCollector observes successful decoder batches. The IR grammar
// permits one open block, so only one pending fingerprint is needed.
type SignatureCollector struct {
	origin  SignatureOrigin
	pending SignatureBinding
	closed  []SignatureBinding
}

// Collector uses the native protocol when known. Compatibility channels
// pass an empty native origin and rely on an explicit declaration.
func (o SignatureOptions) Collector(native SignatureOrigin) *SignatureCollector {
	if native == "" && o.Expected != nil {
		native = *o.Expected
	}
	if !o.Collect || !native.Valid() {
		return nil
	}
	return &SignatureCollector{origin: native}
}

// Observe records bindings in emitted IR order. Buffered calls already carry
// their complete input on the start, including when emitted by Flush.
func (c *SignatureCollector) Observe(events []Event) {
	if c == nil {
		return
	}
	for _, event := range events {
		switch e := event.(type) {
		case ContentBlockStart:
			c.pending = signatureBlock(c.origin, ResponseSignatureRef(e.Index), e.Block)
		case ContentBlockDelta:
			if delta, ok := e.Delta.(SignatureDelta); ok && delta.Signature != "" && c.pending.Ref == ResponseSignatureRef(e.Index) && c.pending.SignatureFingerprint == "" {
				c.pending.SignatureFingerprint = SignatureFingerprint(delta.Signature)
			}
		case ContentBlockStop:
			if c.pending.Ref == ResponseSignatureRef(e.Index) && c.pending.SignatureFingerprint != "" {
				c.closed = append(c.closed, c.pending)
			}
			c.pending = SignatureBinding{}
		}
	}
}

// Bindings returns a caller-owned snapshot of closed blocks only.
func (c *SignatureCollector) Bindings() []SignatureBinding {
	if c == nil {
		return nil
	}
	return slices.Clone(c.closed)
}
