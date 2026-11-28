package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// rawReplacement identifies a value in already-encoded wire JSON and its
// original opaque token. Replacements are spliced in one ascending pass so
// preserved bytes stay verbatim without quadratic reallocation.
type rawReplacement struct {
	start int
	end   int
	raw   json.RawMessage
}

func preserveRawFields(encoded []byte, fields map[string]json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(encoded))
	dec.UseNumber()
	var replacements []rawReplacement
	var walk func(string) error
	walk = func(path string) error {
		start := int(dec.InputOffset())
		for start < len(encoded) && (encoded[start] == ':' || encoded[start] == ',' || encoded[start] == ' ' || encoded[start] == '\n' || encoded[start] == '\r' || encoded[start] == '\t') {
			start++
		}
		if original, ok := fields[path]; ok {
			if !json.Valid(original) {
				return fmt.Errorf("gemini: invalid raw JSON at %s", path)
			}
			var ignored json.RawMessage
			if err := dec.Decode(&ignored); err != nil {
				return err
			}
			replacements = append(replacements, rawReplacement{start: start, end: int(dec.InputOffset()), raw: original})
			delete(fields, path)
			return nil
		}
		token, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("gemini: invalid JSON object key")
				}
				if err := walk(path + "." + name); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for i := 0; dec.More(); i++ {
				if err := walk(fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		default:
			return fmt.Errorf("gemini: unexpected JSON delimiter %q", delim)
		}
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	if len(fields) != 0 {
		return nil, fmt.Errorf("gemini: an encoded raw JSON field was not found")
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].start < replacements[j].start })
	size := len(encoded)
	for _, r := range replacements {
		size += len(r.raw) - (r.end - r.start)
	}
	out := make([]byte, 0, size)
	pos := 0
	for _, r := range replacements {
		out = append(out, encoded[pos:r.start]...)
		out = append(out, r.raw...)
		pos = r.end
	}
	out = append(out, encoded[pos:]...)
	return out, nil
}

func requestRawFields(wire *Request) map[string]json.RawMessage {
	fields := make(map[string]json.RawMessage)
	for i, content := range wire.Contents {
		for j, part := range content.Parts {
			path := fmt.Sprintf(".contents[%d].parts[%d]", i, j)
			if part.FunctionCall != nil && len(part.FunctionCall.Args) > 0 {
				fields[path+".functionCall.args"] = part.FunctionCall.Args
			}
			if part.FunctionResponse != nil && len(part.FunctionResponse.Response) > 0 {
				fields[path+".functionResponse.response"] = part.FunctionResponse.Response
			}
		}
	}
	for i, tool := range wire.Tools {
		for key, raw := range tool.Extra {
			fields[fmt.Sprintf(".tools[%d].%s", i, key)] = raw
		}
		for j, declaration := range tool.FunctionDeclarations {
			base := fmt.Sprintf(".tools[%d].functionDeclarations[%d]", i, j)
			for name, raw := range map[string]json.RawMessage{"parameters": declaration.Parameters, "parametersJsonSchema": declaration.ParametersJSONSchema, "response": declaration.Response, "responseJsonSchema": declaration.ResponseJSONSchema} {
				if len(raw) > 0 {
					fields[base+"."+name] = raw
				}
			}
		}
	}
	if len(wire.SafetySettings) > 0 {
		fields[".safetySettings"] = wire.SafetySettings
	}
	if wire.GenerationConfig != nil {
		if len(wire.GenerationConfig.ResponseSchema) > 0 {
			fields[".generationConfig.responseSchema"] = wire.GenerationConfig.ResponseSchema
		}
		if len(wire.GenerationConfig.ResponseJSONSchema) > 0 {
			fields[".generationConfig.responseJsonSchema"] = wire.GenerationConfig.ResponseJSONSchema
		}
	}
	return fields
}

func responseRawFields(wire *Response) map[string]json.RawMessage {
	fields := make(map[string]json.RawMessage)
	for i, candidate := range wire.Candidates {
		if candidate.Content == nil {
			continue
		}
		for j, part := range candidate.Content.Parts {
			path := fmt.Sprintf(".candidates[%d].content.parts[%d]", i, j)
			if part.FunctionCall != nil && len(part.FunctionCall.Args) > 0 {
				fields[path+".functionCall.args"] = part.FunctionCall.Args
			}
		}
	}
	return fields
}
