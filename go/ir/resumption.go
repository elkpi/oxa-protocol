package ir

import "fmt"

// Resumption carries the opaque Anthropic Messages resumption token
// (spec/01 §4.1, spec/12 N-AN-25, since 4.6.0). Token presence is preserved:
// a non-nil Token may point to the empty string and is still present.
type Resumption struct {
	Type  string  `json:"type"`
	Token *string `json:"token,omitempty"`
}

// ValidateResumption checks the optional IR resumption object.
func ValidateResumption(r *Resumption) error {
	if r == nil {
		return nil
	}
	if r.Type == "" {
		return fmt.Errorf("ir: resumption type cannot be empty")
	}
	return nil
}

// CloneResumption returns a deep copy of the optional resumption object.
func CloneResumption(r *Resumption) *Resumption {
	if r == nil {
		return nil
	}
	out := &Resumption{Type: r.Type}
	if r.Token != nil {
		token := *r.Token
		out.Token = &token
	}
	return out
}
