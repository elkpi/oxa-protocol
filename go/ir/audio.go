package ir

import (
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

func (s AudioSource) Validate() error {
	audioMIME := func(v string) bool { return len(v) > len("audio/") && strings.EqualFold(v[:len("audio/")], "audio/") }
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
