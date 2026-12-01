package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const BlockTypeAudio = "audio"

// AudioBlock represents audio in a request, either inline or as a provider reference.
type AudioBlock struct {
	Source AudioSource        `json:"source"`
	Native []NativeAnnotation `json:"native,omitempty"`
}

// AudioSource identifies the source without resolving a provider file reference.
type AudioSource struct {
	Type          string `json:"type"`
	MediaType     string `json:"media_type,omitempty"`
	Data          string `json:"data,omitempty"`
	Provider      string `json:"provider,omitempty"`
	ReferenceType string `json:"reference_type,omitempty"`
	Value         string `json:"value,omitempty"`
}

func (AudioBlock) isBlock() {}

func isOpenAIFileReference(s AudioSource) bool {
	return s.Provider == "openai" && s.ReferenceType == "file_id"
}

func isGeminiFileReference(s AudioSource) bool {
	return s.Provider == "google" && s.ReferenceType == "file_uri" && s.MediaType != ""
}

func audioMIME(v string) bool {
	return len(v) > len("audio/") && strings.EqualFold(v[:len("audio/")], "audio/")
}

func (s AudioSource) Validate() error {
	switch s.Type {
	case "inline":
		if !audioMIME(s.MediaType) || s.Data == "" || s.Provider != "" || s.ReferenceType != "" || s.Value != "" {
			return fmt.Errorf("ir: invalid inline audio source")
		}
	case "reference":
		if s.Value == "" || s.Data != "" || (s.MediaType != "" && !audioMIME(s.MediaType)) {
			return fmt.Errorf("ir: invalid audio reference")
		}
		if !isOpenAIFileReference(s) && !isGeminiFileReference(s) {
			return fmt.Errorf("ir: invalid audio reference provider or type")
		}
	default:
		return fmt.Errorf("ir: invalid audio source type")
	}
	return nil
}

// UnmarshalJSON validates the raw source shape, so explicit null or empty
// members cannot collapse into zero values and pass Validate.
func (a *AudioBlock) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key := range fields {
		if key != "type" && key != "source" && key != "native" {
			return fmt.Errorf("ir: unexpected audio block field %q", key)
		}
	}
	raw, ok := fields["source"]
	if !ok {
		return fmt.Errorf("ir: audio block requires a source object")
	}
	if err := validateAudioSourceJSON(raw); err != nil {
		return err
	}
	var source AudioSource
	if err := json.Unmarshal(raw, &source); err != nil {
		return fmt.Errorf("ir: invalid audio source")
	}
	var native []NativeAnnotation
	if value, ok := fields["native"]; ok {
		if err := json.Unmarshal(value, &native); err != nil {
			return err
		}
	}
	*a = AudioBlock{Source: source, Native: native}
	return nil
}

func validateAudioSourceJSON(raw json.RawMessage) error {
	var source map[string]json.RawMessage
	if err := json.Unmarshal(raw, &source); err != nil {
		return fmt.Errorf("ir: invalid audio source")
	}
	text := func(key string) (string, bool) {
		value, ok := source[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return "", false
		}
		var s string
		if json.Unmarshal(value, &s) != nil {
			return "", false
		}
		return s, true
	}
	kind, ok := text("type")
	if !ok {
		return fmt.Errorf("ir: invalid audio source type")
	}
	allowed := map[string]bool{"type": true}
	switch kind {
	case "inline":
		for _, key := range []string{"media_type", "data"} {
			allowed[key] = true
		}
	case "reference":
		for _, key := range []string{"provider", "reference_type", "value", "media_type"} {
			allowed[key] = true
		}
	default:
		return fmt.Errorf("ir: invalid audio source type")
	}
	for key := range source {
		if !allowed[key] {
			return fmt.Errorf("ir: invalid audio source")
		}
	}
	switch kind {
	case "inline":
		media, okMedia := text("media_type")
		payload, okData := text("data")
		if !okMedia || !audioMIME(media) || !okData || payload == "" {
			return fmt.Errorf("ir: invalid inline audio source")
		}
	case "reference":
		provider, okProvider := text("provider")
		referenceType, okRef := text("reference_type")
		value, okValue := text("value")
		if !okProvider || !okRef || !okValue || value == "" {
			return fmt.Errorf("ir: invalid audio reference")
		}
		media, hasMedia := text("media_type")
		if _, present := source["media_type"]; present && (!hasMedia || !audioMIME(media)) {
			return fmt.Errorf("ir: invalid audio reference")
		}
		if (provider == "openai" && referenceType == "file_id") ||
			(provider == "google" && referenceType == "file_uri" && hasMedia) {
			return nil
		}
		return fmt.Errorf("ir: invalid audio reference provider or type")
	}
	return nil
}

func rejectAudioBlocks(blocks []Block, path string) error {
	for i, block := range blocks {
		switch b := block.(type) {
		case AudioBlock:
			return fmt.Errorf("ir: %s[%d]: audio is permitted only in user request content", path, i)
		case ToolResultBlock:
			if err := rejectAudioBlocks(b.Content, fmt.Sprintf("%s[%d].content", path, i)); err != nil {
				return err
			}
		case CustomToolResultBlock:
			if err := rejectAudioBlocks(b.Output.Content, fmt.Sprintf("%s[%d].output", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}
