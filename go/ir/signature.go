package ir

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
)

// SignatureOrigin identifies a replay protocol, independent of model and vendor.
type SignatureOrigin string

const (
	SignatureOriginAnthropic       SignatureOrigin = "anthropic"
	SignatureOriginGenerateContent SignatureOrigin = "generate_content"
	SignatureOriginInteractions    SignatureOrigin = "interactions"
)

func (o SignatureOrigin) Valid() bool {
	switch o {
	case SignatureOriginAnthropic, SignatureOriginGenerateContent, SignatureOriginInteractions:
		return true
	}
	return false
}

// SignatureRef locates an original IR block before any target normalization.
type SignatureRef struct{ MessageIndex, BlockIndex int }

func ResponseSignatureRef(blockIndex int) SignatureRef { return SignatureRef{-1, blockIndex} }
func RequestSignatureRef(messageIndex, blockIndex int) SignatureRef {
	return SignatureRef{messageIndex, blockIndex}
}

// BlockPath is the original IR path used by per-block loss reports.
func (r SignatureRef) BlockPath() string {
	if r.MessageIndex == -1 {
		return fmt.Sprintf("content[%d]", r.BlockIndex)
	}
	return fmt.Sprintf("messages[%d].content[%d]", r.MessageIndex, r.BlockIndex)
}

// SignatureBinding is caller-held companion data (spec/01 §3.10). Its
// fingerprints detect edits within a trusted context, not authenticity.
type SignatureBinding struct {
	Origin               SignatureOrigin
	Ref                  SignatureRef
	BlockType            string
	CallID               string
	CallFingerprint      string
	SignatureFingerprint string
}

// At moves a copy of this binding without refreshing any fingerprints.
func (b SignatureBinding) At(ref SignatureRef) SignatureBinding {
	b.Ref = ref
	return b
}

// SignatureFingerprint hashes the exact UTF-8 bytes of an opaque token.
func SignatureFingerprint(signature string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(signature))
	return fmt.Sprintf("%016x", h.Sum64())
}

// CallFingerprint takes the unwrapped input text, including all whitespace.
func CallFingerprint(name, input string) string {
	return SignatureFingerprint(name + "\x00" + input)
}

func blockSignature(block Block) string {
	switch b := block.(type) {
	case TextBlock:
		return b.Signature
	case ThinkingBlock:
		return b.Signature
	case ToolUseBlock:
		return b.Signature
	}
	return ""
}

// signatureBlock also captures unsigned starts that may receive a later delta.
func signatureBlock(origin SignatureOrigin, ref SignatureRef, block Block) SignatureBinding {
	binding := SignatureBinding{Origin: origin, Ref: ref}
	switch b := block.(type) {
	case TextBlock:
		binding.BlockType = BlockTypeText
	case ThinkingBlock:
		binding.BlockType = BlockTypeThinking
	case ToolUseBlock:
		// Unwrap only the IR string token. The argument text stays opaque.
		var input *string
		if b.ID == "" || b.Name == "" || json.Unmarshal(b.Input, &input) != nil || input == nil {
			return SignatureBinding{}
		}
		binding.BlockType = BlockTypeToolUse
		binding.CallID = b.ID
		binding.CallFingerprint = CallFingerprint(b.Name, *input)
	default:
		return SignatureBinding{}
	}
	if sig := blockSignature(block); sig != "" {
		binding.SignatureFingerprint = SignatureFingerprint(sig)
	}
	return binding
}

// BindSignature records the protocol asserted by the caller for a signed block.
func BindSignature(origin SignatureOrigin, ref SignatureRef, block Block) (SignatureBinding, bool) {
	if !origin.Valid() || ref.MessageIndex < -1 || ref.BlockIndex < 0 || blockSignature(block) == "" {
		return SignatureBinding{}, false
	}
	b := signatureBlock(origin, ref, block)
	return b, b.SignatureFingerprint != ""
}

// Matches checks position, block type, signature and the complete call.
func (b SignatureBinding) Matches(ref SignatureRef, block Block) bool {
	current, ok := BindSignature(b.Origin, ref, block)
	return ok && current == b
}

// ResponseSignatureBindings uses final IR positions after face-specific filtering.
func ResponseSignatureBindings(resp *Response, origin SignatureOrigin) []SignatureBinding {
	if resp == nil || !origin.Valid() {
		return nil
	}
	var bindings []SignatureBinding
	for index, block := range resp.Content {
		if b, ok := BindSignature(origin, ResponseSignatureRef(index), block); ok {
			bindings = append(bindings, b)
		}
	}
	return bindings
}

// SignatureOptions is shared by face converters. Collect also distinguishes an
// explicitly empty binding list from a legacy request with no origin checks.
type SignatureOptions struct {
	Collect  bool
	Bindings []SignatureBinding
	Expected *SignatureOrigin
}

// RequestGate enables checked replay only for explicit options.
func (o SignatureOptions) RequestGate(req *Request, target SignatureOrigin, name string) (*SignatureGate, error) {
	if !o.Collect && o.Expected == nil && o.Bindings == nil {
		return nil, nil
	}
	if req == nil {
		return nil, fmt.Errorf("ir: nil request for signature replay")
	}
	if err := validateToolPairs(req); err != nil {
		return nil, err
	}
	return NewSignatureGate(target, name, o.Bindings, o.Expected)
}

// SignatureGate resolves only exact request positions. A nil gate preserves
// default conversion. Each face invokes it only on supported signature hosts.
type SignatureGate struct {
	target   SignatureOrigin
	name     string
	bindings map[SignatureRef]SignatureBinding
	declared bool
	expected SignatureOrigin
}

// NewSignatureGate validates the target and indexes bindings by request position.
func NewSignatureGate(target SignatureOrigin, targetName string, bindings []SignatureBinding, declaration *SignatureOrigin) (*SignatureGate, error) {
	var required SignatureOrigin
	switch targetName {
	case "gemini", "chatcompletions":
		required = SignatureOriginGenerateContent
	case "anthropic":
		required = SignatureOriginAnthropic
	case "interactions":
		required = SignatureOriginInteractions
	}
	if required == "" || target != required {
		return nil, fmt.Errorf("ir: invalid signature target")
	}
	g := &SignatureGate{target: target, name: targetName, bindings: make(map[SignatureRef]SignatureBinding, len(bindings))}
	if declaration != nil {
		g.declared, g.expected = true, *declaration
	}
	for _, b := range bindings {
		if b.Ref.MessageIndex < 0 || b.Ref.BlockIndex < 0 {
			return nil, fmt.Errorf("ir: invalid request signature position")
		}
		if _, exists := g.bindings[b.Ref]; exists {
			return nil, fmt.Errorf("ir: duplicate signature binding at messages[%d].content[%d]", b.Ref.MessageIndex, b.Ref.BlockIndex)
		}
		g.bindings[b.Ref] = b
	}
	return g, nil
}

// Resolve returns either the original signature or a single safe omission loss.
func (g *SignatureGate) Resolve(ref SignatureRef, block Block, blockPath string) (string, *Loss) {
	sig := blockSignature(block)
	if g == nil || sig == "" {
		return sig, nil
	}
	binding, bound := g.bindings[ref]
	origin := g.expected
	if bound {
		origin = binding.Origin
	}
	var detail string
	switch {
	case !bound && !g.declared:
		detail = fmt.Sprintf("signature origin is not verified for target %q", g.name)
	case origin != g.target:
		if !origin.Valid() {
			origin = "unknown"
		}
		detail = fmt.Sprintf("signature origin %q is not accepted by target %q", origin, g.name)
	case bound && !binding.Matches(ref, block):
		detail = "signature binding does not match this block"
	default:
		return sig, nil
	}
	return "", &Loss{Path: blockPath + ".signature", Field: "signature", Reason: LossUnmappedField, Detail: detail}
}
