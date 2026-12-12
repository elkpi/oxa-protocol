package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

const audioLossDetail = "audio input has no representation on the target face"

func decodeAudioPart(part ContentPart, path string) (ir.AudioBlock, *ir.Loss, error) {
	hasNested := part.inputAudioPresent || len(bytes.TrimSpace(part.InputAudio)) > 0
	hasURL := part.AudioURL != nil || part.audioURLPresent
	hasFile := part.FileID != nil || part.fileIDPresent
	count := 0
	for _, present := range []bool{hasNested, hasURL, hasFile} {
		if present {
			count++
		}
	}
	if count != 1 {
		return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s input_audio requires exactly one source", path)
	}
	if hasNested {
		return decodeNestedAudio(part, path)
	}
	if hasFile {
		if part.FileID == nil {
			return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s file_id must be a non-empty string", path)
		}
		if *part.FileID == "" {
			return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s file_id is empty", path)
		}
		return ir.AudioBlock{Source: ir.AudioSource{Type: "reference", Provider: "openai", ReferenceType: "file_id", Value: *part.FileID}}, nil, nil
	}
	if part.AudioURL == nil {
		return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s audio_url must be a string", path)
	}
	raw := *part.AudioURL
	comma := strings.IndexByte(raw, ',')
	if comma < 0 || len(raw) < len("data:") || !strings.EqualFold(raw[:len("data:")], "data:") {
		return ir.AudioBlock{}, ptrLoss(loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)), nil
	}
	header := raw[5:comma]
	marker := ";base64"
	if len(header) <= len(marker) || !strings.EqualFold(header[len(header)-len(marker):], marker) {
		return ir.AudioBlock{}, ptrLoss(loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)), nil
	}
	media, err := url.PathUnescape(header[:len(header)-len(marker)])
	if err != nil || !utf8.ValidString(media) {
		return ir.AudioBlock{}, ptrLoss(loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)), nil
	}
	s := ir.AudioSource{Type: "inline", MediaType: media, Data: raw[comma+1:]}
	if err := s.Validate(); err != nil {
		return ir.AudioBlock{}, ptrLoss(loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)), nil
	}
	return ir.AudioBlock{Source: s}, nil, nil
}

// decodeNestedAudio maps the nested {"data","format"} input-audio object.
// wav -> audio/wav and mp3 -> audio/mpeg; an unsupported format is a
// whole-block unsupported-semantic loss, matching the Chat Completions face.
func decodeNestedAudio(part ContentPart, path string) (ir.AudioBlock, *ir.Loss, error) {
	nested, present, err := part.decodeNestedAudio()
	if err != nil {
		return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s.%s", path, err)
	}
	if !present {
		return ir.AudioBlock{}, nil, fmt.Errorf("responses: %s input_audio requires exactly one source", path)
	}
	media := ""
	switch nested.Format {
	case "wav":
		media = "audio/wav"
	case "mp3":
		media = "audio/mpeg"
	}
	if media == "" {
		return ir.AudioBlock{}, ptrLoss(loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)), nil
	}
	return ir.AudioBlock{Source: ir.AudioSource{Type: "inline", MediaType: media, Data: nested.Data}}, nil, nil
}

func decodeFunctionOutputParts(value any, path string) ([]ir.Block, []ir.Loss, error) {
	var parts []ContentPart
	switch value := value.(type) {
	case []ContentPart:
		parts = value
	case []any:
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(raw, &parts); err != nil {
			return nil, nil, fmt.Errorf("responses: %s: malformed function output part: %w", path, err)
		}
	default:
		return nil, nil, fmt.Errorf("responses: %s: function output must be a string or array", path)
	}
	blocks := make([]ir.Block, 0, len(parts))
	var losses []ir.Loss
	for i, part := range parts {
		partPath := fmt.Sprintf("%s[%d]", path, i)
		switch part.Type {
		case PartTypeInputText:
			blocks = append(blocks, ir.TextBlock{Text: part.Text})
		case "input_audio":
			audio, audioLoss, err := decodeAudioPart(part, partPath)
			if err != nil {
				return nil, nil, err
			}
			if audioLoss != nil {
				losses = append(losses, *audioLoss)
			} else {
				blocks = append(blocks, audio)
			}
		default:
			losses = append(losses, loss(partPath, "type", ir.LossUnsupportedSemantic, "function tool output content is not supported"))
		}
	}
	return blocks, losses, nil
}

func escapeAudioMIMEToken(value, extra string) string {
	const hex = "0123456789ABCDEF"
	var encoded strings.Builder
	encoded.Grow(len(value))
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
			strings.IndexByte("-_.!~*'()", b) >= 0 || strings.IndexByte(extra, b) >= 0 {
			encoded.WriteByte(b)
		} else {
			encoded.WriteByte('%')
			encoded.WriteByte(hex[b>>4])
			encoded.WriteByte(hex[b&15])
		}
	}
	return encoded.String()
}

// splitAudioMIMEParameters splits on semicolons outside quoted strings, so a
// semicolon inside a parameter value stays part of that value.
func splitAudioMIMEParameters(mime string) []string {
	var segments []string
	start := 0
	inQuotes, escaped := false, false
	for i := 0; i < len(mime); i++ {
		c := mime[i]
		if inQuotes {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inQuotes = false
			}
			continue
		}
		if c == '"' {
			inQuotes = true
			continue
		}
		if c == ';' {
			segments = append(segments, mime[start:i])
			start = i + 1
		}
	}
	return append(segments, mime[start:])
}

// trimAudioMIMESpace removes ASCII whitespace used as padding around MIME
// separators; it is not part of the token (spec/19).
func trimAudioMIMESpace(value string) string {
	return strings.Trim(value, " \t\r\n")
}

func escapeAudioMIME(mime string) string {
	segments := splitAudioMIMEParameters(mime)
	var encoded strings.Builder
	encoded.WriteString(escapeAudioMIMEToken(trimAudioMIMESpace(segments[0]), "/"))
	for _, segment := range segments[1:] {
		encoded.WriteByte(';')
		name, value, hasValue := strings.Cut(trimAudioMIMESpace(segment), "=")
		encoded.WriteString(escapeAudioMIMEToken(trimAudioMIMESpace(name), ""))
		if hasValue {
			encoded.WriteByte('=')
			encoded.WriteString(escapeAudioMIMEToken(trimAudioMIMESpace(value), "/="))
		}
	}
	return encoded.String()
}

// inlineAudioNestedFormat returns the official nested format token ("wav" or
// "mp3") when mediaType is a plain wav/mp3 MIME with no parameters. MIME with
// parameters or other audio/* types stay on the data-URL extension so their
// full MIME is preserved.
func inlineAudioNestedFormat(mediaType string) (string, bool) {
	switch strings.ToLower(mediaType) {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "wav", true
	case "audio/mpeg", "audio/mp3":
		return "mp3", true
	}
	return "", false
}

func encodeAudioPart(block ir.AudioBlock, path string, o *options) (ContentPart, []ir.Loss) {
	if block.Source.Type == "inline" {
		if o.officialAudioOutput {
			if format, ok := inlineAudioNestedFormat(block.Source.MediaType); ok {
				nested, err := json.Marshal(AudioInputWire{Data: block.Source.Data, Format: format})
				if err != nil {
					return ContentPart{}, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)}
				}
				return ContentPart{Type: "input_audio", InputAudio: nested}, nil
			}
		}
		audioURL := "data:" + escapeAudioMIME(block.Source.MediaType) + ";base64," + block.Source.Data
		return ContentPart{Type: "input_audio", AudioURL: &audioURL}, nil
	}
	if block.Source.Type == "reference" && block.Source.Provider == "openai" && block.Source.ReferenceType == "file_id" {
		id := block.Source.Value
		var losses []ir.Loss
		if block.Source.MediaType != "" {
			losses = append(losses, loss(path, "media_type", ir.LossUnmappedField,
				"OpenAI audio file references carry no media_type"))
		}
		return ContentPart{Type: "input_audio", FileID: &id}, losses
	}
	return ContentPart{}, []ir.Loss{loss(path, "type", ir.LossUnsupportedSemantic, audioLossDetail)}
}
